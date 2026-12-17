package plataforma

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

const corpoDoCadastro = `{"empresa":{"razaoSocial":"Ártico Construções Ltda","cnpj":"11.222.333/0001-81"},
	"nome":"Ana Gestora","email":"Ana@Gmail.com","senha":"senha-da-ana","versaoDosTermos":"2026-11-26"}`

type respostaDoCadastroTeste struct {
	Token           string   `json:"token"`
	Tipo            string   `json:"tipo"`
	SenhaProvisoria bool     `json:"senhaProvisoria"`
	EmpresaID       string   `json:"empresaId"`
	Usuario         string   `json:"usuario"`
	Email           string   `json:"email"`
	Modulos         []string `json:"modulos"`
	TrialAte        string   `json:"trialAte"`
}

func (a *ambiente) cadastrar(corpo string) (respostaDoCadastroTeste, *http.Cookie) {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "POST", caminho: "/cadastro", corpo: corpo})
	if rec.Code != http.StatusCreated {
		a.t.Fatalf("cadastro: %d %s", rec.Code, rec.Body.String())
	}
	var r respostaDoCadastroTeste
	lerJSON(rec, &r)
	return r, cookieDaSessao(rec)
}

func TestCadastroComSenhaEConfirmacaoDeEmail(t *testing.T) {
	a := montar(t)
	r, cookie := a.cadastrar(corpoDoCadastro)
	if r.Tipo != "Bearer" || r.SenhaProvisoria || r.Email != "ana@gmail.com" || r.Usuario != "ana.gestora" || cookie == nil ||
		strings.Join(r.Modulos, ",") != "COMPRAS,CONTRATOS,ESTOQUE,FINANCEIRO,LIA,ORCAMENTOS" || r.TrialAte != "2027-01-06" {
		t.Fatalf("resposta: %+v %v", r, cookie)
	}
	// Só as boas-vindas (com o e-mail, que é o login): a confirmação do e-mail é a pessoa que pede, pelo aviso no app.
	emails := a.emails()
	if len(emails) != 1 {
		t.Fatalf("e-mails: %d", len(emails))
	}
	boasVindas := a.emailCom(emails, "sua empresa foi criada")
	if boasVindas.Para != "ana@gmail.com" || !strings.Contains(boasVindas.CorpoHTML, "Ol&aacute;, Ana Gestora!") ||
		!strings.Contains(boasVindas.CorpoHTML, "use o e-mail <strong>ana@gmail.com") {
		t.Fatalf("boas-vindas: %+v", boasVindas)
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email/reenviar", token: r.Token}); rec.Code != 204 {
		t.Fatalf("pedir a confirmação: %d %s", rec.Code, rec.Body.String())
	}
	token := tokenDoLink(t, a.emailCom(a.emails(), "confirme o seu e-mail").CorpoHTML, "/confirmar-email/")

	me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: r.Token})
	if !strings.Contains(me.Body.String(), `"emailConfirmado":false`) || !strings.Contains(me.Body.String(), "MINHA_EMPRESA_EDITAR") {
		t.Fatalf("me: %s", me.Body.String())
	}
	// Reenviar: sai um link novo e o anterior deixa de valer.
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email/reenviar", token: r.Token}); rec.Code != 204 {
		t.Fatalf("reenviar: %d %s", rec.Code, rec.Body.String())
	}
	novo := tokenDoLink(t, a.emailCom(a.emails(), "confirme").CorpoHTML, "/confirmar-email/")
	velho := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email", corpo: `{"token":"` + token + `"}`})
	if velho.Code != 400 || codigo(t, velho) != "IDENTIDADE_ACESSO.LINK_DE_CONFIRMACAO_INVALIDO" {
		t.Fatalf("link antigo: %d %s", velho.Code, velho.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email", corpo: `{"token":"` + novo + `"}`}); rec.Code != 204 {
		t.Fatalf("confirmar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email", corpo: `{"token":"` + novo + `"}`}); rec.Code != 400 {
		t.Fatalf("link usado de novo: %d", rec.Code)
	}
	vazio := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email", corpo: `{}`})
	if vazio.Code != 400 || !strings.Contains(vazio.Body.String(), "token é obrigatório") {
		t.Fatalf("sem token: %d %s", vazio.Code, vazio.Body.String())
	}
	tok, _ := a.entrar("ana@gmail.com", "senha-da-ana")
	if me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tok.Token}); !strings.Contains(me.Body.String(), `"emailConfirmado":true`) {
		t.Fatalf("depois de confirmar: %s", me.Body.String())
	}
	// Já confirmado: reenviar não manda nada.
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email/reenviar", token: tok.Token}); rec.Code != 204 || len(a.emails()) != 0 {
		t.Fatalf("reenviar confirmado: %d", rec.Code)
	}
}

func TestCadastroRecusas(t *testing.T) {
	a := montar(t)
	a.cadastrar(corpoDoCadastro)
	casos := []struct {
		corpo, codigo string
		status        int
	}{
		{strings.Replace(corpoDoCadastro, "Ana@Gmail", "outra@gmail", 1), "EMPRESA.CNPJ_JA_CADASTRADO", 422},
		{strings.Replace(corpoDoCadastro, "11.222.333/0001-81", "11.444.777/0001-61", 1), "IDENTIDADE_ACESSO.USUARIO_JA_EXISTE", 409},
		{`{"empresa":{"razaoSocial":"X","cnpj":"11444777000161"}}`, "PLATAFORMA.DADOS_INVALIDOS", 422},
		{`{"empresa":{"razaoSocial":"X","cnpj":"11444777000161"},"email":"x@y.com","senha":"12345678"}`, "PLATAFORMA.DADOS_INVALIDOS", 422},
		{`{"empresa":{"razaoSocial":"X","cnpj":"11444777000161"},"email":"x@y.com","senha":""}`, "COMUM.DADOS_INVALIDOS", 400},
		{`{"empresa":{"razaoSocial":"X","cnpj":"11444777000161"},"email":"x@y.com","versaoDosTermos":"26/11/2026"}`, "COMUM.DADOS_INVALIDOS", 400},
		{`{"email":"x@y.com"}`, "COMUM.DADOS_INVALIDOS", 400},
		{`{"empresa":{"razaoSocial":"X","cnpj":"11444777000162"},"email":"x@y.com"}`, "EMPRESA.CNPJ_INVALIDO", 422},
		{`{"empresa":{"razaoSocial":"X","cnpj":"11444777000161"},"credencialGoogle":"lixo"}`, "IDENTIDADE_ACESSO.GOOGLE_INVALIDO", 401},
	}
	for _, c := range casos {
		rec := a.chamar(pedido{metodo: "POST", caminho: "/cadastro", corpo: c.corpo})
		if rec.Code != c.status || codigo(t, rec) != c.codigo {
			t.Errorf("%s: %d %s", c.corpo, rec.Code, rec.Body.String())
		}
	}
}

var senhaNoEmail = regexp.MustCompile(`monospace;color:#101828;">([^<]+)</p>`)

// O cadastro antigo (só o e-mail de contato): adm@<domínio> com senha provisória, e o primeiro acesso troca a senha
// e o domínio (o login migra).
func TestCadastroAntigoEPrimeiroAcesso(t *testing.T) {
	a := montar(t)
	r, _ := a.cadastrar(`{"empresa":{"razaoSocial":"Ártico Ltda","cnpj":"11222333000181"},"email":"contato@artico.com"}`)
	if r.Email != "adm@artico.com.br" || r.Usuario != "adm.artico" || !r.SenhaProvisoria {
		t.Fatalf("cadastro antigo: %+v", r)
	}
	m := a.emailCom(a.emails(), "suas credenciais de acesso")
	achados := senhaNoEmail.FindAllStringSubmatch(m.CorpoHTML, -1)
	if m.Para != "contato@artico.com" || len(achados) != 2 || achados[0][1] != "adm@artico.com.br" {
		t.Fatalf("e-mail: %+v %v", m.Para, achados)
	}
	provisoria := achados[1][1]
	tok, _ := a.entrar("adm@artico.com.br", provisoria)
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/acessos/catalogo", token: tok.Token}); rec.Code != 403 {
		t.Fatalf("senha provisória: %d", rec.Code)
	}
	ruim := a.chamar(pedido{metodo: "POST", caminho: "/primeiro-acesso", token: tok.Token,
		corpo: `{"senhaAtual":"` + provisoria + `","novaSenha":"nova-senha-1","dominio":"nao é dominio"}`})
	if ruim.Code != 422 || codigo(t, ruim) != "EMPRESA.DOMINIO_INVALIDO" {
		t.Fatalf("domínio ruim: %d %s", ruim.Code, ruim.Body.String())
	}
	errada := a.chamar(pedido{metodo: "POST", caminho: "/primeiro-acesso", token: tok.Token,
		corpo: `{"senhaAtual":"errada","novaSenha":"nova-senha-1"}`})
	if errada.Code != 401 || codigo(t, errada) != "IDENTIDADE_ACESSO.CREDENCIAIS_INVALIDAS" {
		t.Fatalf("senha errada: %d", errada.Code)
	}
	rec := a.chamar(pedido{metodo: "POST", caminho: "/primeiro-acesso", token: tok.Token,
		corpo: `{"senhaAtual":"` + provisoria + `","novaSenha":"nova-senha-1","dominio":" Artico-Construcoes.com.br "}`})
	if rec.Code != 200 || cookieDaSessao(rec) == nil ||
		!strings.Contains(rec.Body.String(), `"email":"adm@artico-construcoes.com.br","dominio":"artico-construcoes.com.br"`) ||
		!strings.Contains(rec.Body.String(), `"senhaProvisoria":false`) {
		t.Fatalf("primeiro acesso: %d %s", rec.Code, rec.Body.String())
	}
	novo, _ := a.entrar("adm@artico-construcoes.com.br", "nova-senha-1")
	me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: novo.Token})
	if !strings.Contains(me.Body.String(), `"primeiroAcessoPendente":false`) {
		t.Fatalf("me: %s", me.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/login", corpo: `{"email":"adm@artico.com.br","senha":"nova-senha-1"}`}); rec.Code != 401 {
		t.Fatalf("login antigo: %d", rec.Code)
	}
	// O domínio antigo ficou livre.
	if usado, _ := a.m.empresas.existe(t.Context(), "DOMINIO#artico.com.br"); usado {
		t.Fatal("domínio antigo ainda ocupado")
	}
}

func TestEsqueciERedefinirSenha(t *testing.T) {
	a := montar(t)
	a.cadastrar(corpoDoCadastro)
	a.emails()
	tokAntes, cookie := a.entrar("ana.gestora", "senha-da-ana")

	if rec := a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{"usuario":"ninguem"}`}); rec.Code != 204 || len(a.emails()) != 0 {
		t.Fatalf("usuário desconhecido: %d", rec.Code)
	}
	if vazio := a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{}`}); vazio.Code != 400 {
		t.Fatalf("sem usuário: %d %s", vazio.Code, vazio.Body.String())
	}
	// E-mail ainda não confirmado: não manda o link (quem resolve é o gestor).
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{"usuario":"ana.gestora"}`}); rec.Code != 204 || len(a.emails()) != 0 {
		t.Fatalf("sem e-mail confirmado: %d", rec.Code)
	}
	a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email/reenviar", token: tokAntes.Token})
	confirmar := tokenDoLink(t, a.emailCom(a.emails(), "confirme").CorpoHTML, "/confirmar-email/")
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email", corpo: `{"token":"` + confirmar + `"}`}); rec.Code != 204 {
		t.Fatalf("confirmar: %d", rec.Code)
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{"usuario":"Ana.Gestora"}`}); rec.Code != 204 {
		t.Fatalf("esqueci: %d", rec.Code)
	}
	m := a.emailCom(a.emails(), "redefinição de senha")
	token := tokenDoLink(t, m.CorpoHTML, "/redefinir-senha?token=")

	ruim := a.chamar(pedido{metodo: "POST", caminho: "/redefinir-senha", corpo: `{"token":"outro","novaSenha":"senha-nova-1"}`})
	if ruim.Code != 400 || codigo(t, ruim) != "IDENTIDADE_ACESSO.TOKEN_INVALIDO" {
		t.Fatalf("token ruim: %d %s", ruim.Code, ruim.Body.String())
	}
	curta := a.chamar(pedido{metodo: "POST", caminho: "/redefinir-senha", corpo: `{"token":"` + token + `","novaSenha":"curta"}`})
	if curta.Code != 400 || !strings.Contains(curta.Body.String(), "novaSenha deve ter de 8 a 72 caracteres") {
		t.Fatalf("senha curta: %d %s", curta.Code, curta.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/redefinir-senha", corpo: `{"token":"` + token + `","novaSenha":"senha-nova-1"}`}); rec.Code != 204 {
		t.Fatalf("redefinir: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/redefinir-senha", corpo: `{"token":"` + token + `","novaSenha":"senha-nova-2"}`}); rec.Code != 400 {
		t.Fatalf("link usado de novo: %d", rec.Code)
	}
	// As sessões antigas caíram; a senha nova vale e o e-mail ficou confirmado.
	if rec := a.renovar(cookie.Value); rec.Code != 401 {
		t.Fatalf("sessão antiga: %d", rec.Code)
	}
	tok, _ := a.entrar("ana@gmail.com", "senha-nova-1")
	if me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tok.Token}); !strings.Contains(me.Body.String(), `"emailConfirmado":true`) {
		t.Fatalf("me: %s", me.Body.String())
	}

	// Link vencido (30 min).
	a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{"email":"ana@gmail.com"}`})
	vencido := tokenDoLink(t, a.emailCom(a.emails(), "redefinição").CorpoHTML, "/redefinir-senha?token=")
	a.relogio.Avancar(31 * time.Minute)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/redefinir-senha", corpo: `{"token":"` + vencido + `","novaSenha":"senha-nova-3"}`}); rec.Code != 400 {
		t.Fatalf("link vencido: %d", rec.Code)
	}
	// No máximo 3 pedidos por hora para o mesmo e-mail: o quarto responde igual e não manda nada.
	a.relogio.Avancar(time.Hour)
	for i := 0; i < 4; i++ {
		a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{"email":"ana@gmail.com"}`})
	}
	if n := len(a.emails()); n != 3 {
		t.Fatalf("e-mails no limite: %d", n)
	}
}

func TestEntrarComGoogle(t *testing.T) {
	a := montar(t)
	semConta := a.chamar(pedido{metodo: "POST", caminho: "/auth/google", corpo: `{"credencial":"` + a.credencialGoogle("bia@gmail.com", "Bia") + `"}`})
	if semConta.Code != 404 || codigo(t, semConta) != "IDENTIDADE_ACESSO.CONTA_NAO_ENCONTRADA" {
		t.Fatalf("sem conta: %d %s", semConta.Code, semConta.Body.String())
	}
	// Cadastro pelo Google: e-mail e nome do Google, e-mail já confirmado, sem e-mail de confirmação.
	r, _ := a.cadastrar(`{"empresa":{"razaoSocial":"Bia Ltda","cnpj":"11222333000181"},"credencialGoogle":"` +
		a.credencialGoogle("Bia@Gmail.com", "Bia Souza") + `"}`)
	if r.Email != "bia@gmail.com" || r.SenhaProvisoria {
		t.Fatalf("cadastro google: %+v", r)
	}
	if emails := a.emails(); len(emails) != 1 || !strings.Contains(emails[0].CorpoHTML, "Entrar com o Google") {
		t.Fatalf("e-mails: %+v", emails)
	}
	rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/google", corpo: `{"credencial":"` + a.credencialGoogle("bia@gmail.com", "Bia") + `"}`})
	if rec.Code != 200 || cookieDaSessao(rec) == nil || !strings.Contains(rec.Body.String(), `"tipo":"Bearer"`) {
		t.Fatalf("google: %d %s", rec.Code, rec.Body.String())
	}
	invalida := a.chamar(pedido{metodo: "POST", caminho: "/auth/google", corpo: `{"credencial":"x.y.z"}`})
	if invalida.Code != 401 || codigo(t, invalida) != "IDENTIDADE_ACESSO.GOOGLE_INVALIDO" {
		t.Fatalf("inválida: %d", invalida.Code)
	}
	vazia := a.chamar(pedido{metodo: "POST", caminho: "/auth/google", corpo: `{"credencial":" "}`})
	if vazia.Code != 400 || !strings.Contains(vazia.Body.String(), "credencial é obrigatória") {
		t.Fatalf("vazia: %d %s", vazia.Code, vazia.Body.String())
	}
	// Conta com senha e e-mail não confirmado não entra pelo Google.
	a.cadastrar(strings.Replace(corpoDoCadastro, "11.222.333/0001-81", "11.444.777/0001-61", 1))
	naoConfirmado := a.chamar(pedido{metodo: "POST", caminho: "/auth/google", corpo: `{"credencial":"` + a.credencialGoogle("ana@gmail.com", "Ana") + `"}`})
	if naoConfirmado.Code != 403 || codigo(t, naoConfirmado) != "IDENTIDADE_ACESSO.EMAIL_NAO_CONFIRMADO" {
		t.Fatalf("não confirmado: %d %s", naoConfirmado.Code, naoConfirmado.Body.String())
	}
	// Desligado (sem client id): 422.
	a.m.google.clientID = ""
	desligado := a.chamar(pedido{metodo: "POST", caminho: "/auth/google", corpo: `{"credencial":"x"}`})
	if desligado.Code != 422 || codigo(t, desligado) != "IDENTIDADE_ACESSO.GOOGLE_DESLIGADO" {
		t.Fatalf("desligado: %d", desligado.Code)
	}
}

const corpoDoTesteGratis = `{"email":"Carla@Gmail.com","nome":"Carla Dias","telefone":"(47) 98888-7777",
	"empresa":"Casa Nova Reformas","versaoDosTermos":"2026-12-01"}`

// O cadastro do teste grátis (modal do site): sem senha nem CNPJ, a senha provisória vai só para o e-mail, sem sessão;
// o primeiro acesso troca a senha e confirma o e-mail.
func TestCadastroDoTesteGratis(t *testing.T) {
	a := montar(t)
	rec := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: corpoDoTesteGratis})
	if rec.Code != http.StatusCreated || cookieDaSessao(rec) != nil ||
		strings.TrimSpace(rec.Body.String()) != `{"usuario":"carla.dias","email":"carla@gmail.com","trialAte":"2027-01-06"}` {
		t.Fatalf("cadastro: %d %s", rec.Code, rec.Body.String())
	}
	emails := a.emails()
	if len(emails) != 1 {
		t.Fatalf("e-mails: %d", len(emails))
	}
	if criadas := a.empresasCriadas(); len(criadas) != 1 {
		t.Fatalf("aviso de empresa criada (as categorias do Financeiro): %v", criadas)
	}
	m := a.emailCom(emails, "teste grátis")
	achados := senhaNoEmail.FindAllStringSubmatch(m.CorpoHTML, -1)
	if m.Para != "carla@gmail.com" || len(achados) != 2 || achados[0][1] != "carla@gmail.com" ||
		!strings.Contains(m.CorpoHTML, "Ol&aacute;, Carla Dias!") || !strings.Contains(m.CorpoHTML, `href="`+urlDoApp+`/login"`) ||
		!strings.Contains(m.CorpoHTML, "30 dias") || !strings.Contains(m.CorpoHTML, "sua pr&oacute;pria senha") {
		t.Fatalf("e-mail: %s %v", m.Para, achados)
	}
	provisoria := achados[1][1]

	u, existe, err := a.m.usuarios.buscarPorEmail(t.Context(), "carla@gmail.com")
	if err != nil || !existe || !u.SenhaProvisoria || !u.PrimeiroAcessoPendente || !u.SenhaPeloEmail || u.EmailConfirmadoEm != 0 {
		t.Fatalf("usuário: %+v %v", u, err)
	}
	e, _, _ := a.m.empresas.buscar(t.Context(), u.EmpresaID)
	if e.Cnpj != "" || e.Telefone != "47988887777" || e.RazaoSocial != "Casa Nova Reformas" || e.Dominio != "casa.com.br" ||
		e.TermosVersao != "2026-12-01" || e.TermosAceitosEm == 0 {
		t.Fatalf("empresa: %+v", e)
	}

	tok, _ := a.entrar("carla@gmail.com", provisoria)
	if !tok.SenhaProvisoria {
		t.Fatalf("token: %+v", tok)
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas/" + u.EmpresaID, token: tok.Token}); rec.Code != 403 {
		t.Fatalf("senha provisória: %d", rec.Code)
	}
	rec = a.chamar(pedido{metodo: "POST", caminho: "/primeiro-acesso", token: tok.Token,
		corpo: `{"senhaAtual":"` + provisoria + `","novaSenha":"senha-da-carla"}`})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"senhaProvisoria":false`) {
		t.Fatalf("primeiro acesso: %d %s", rec.Code, rec.Body.String())
	}
	u, _, _ = a.m.usuarios.buscarPorEmail(t.Context(), "carla@gmail.com")
	if u.SenhaPeloEmail || u.EmailConfirmadoEm == 0 || u.SenhaProvisoria || u.PrimeiroAcessoPendente {
		t.Fatalf("depois do primeiro acesso: %+v", u)
	}
	novo, _ := a.entrar("carla.dias", "senha-da-carla")
	if me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: novo.Token}); !strings.Contains(me.Body.String(), `"emailConfirmado":true`) {
		t.Fatalf("me: %s", me.Body.String())
	}
	// A empresa sem CNPJ aparece com cnpj "".
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas/" + u.EmpresaID, token: novo.Token}); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"cnpj":""`) || !strings.Contains(rec.Body.String(), `"telefone":"47988887777"`) {
		t.Fatalf("empresa: %d %s", rec.Code, rec.Body.String())
	}
	// O mesmo e-mail de novo: 409. Outra empresa sem CNPJ: sem conflito de CNPJ vazio.
	repetido := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: corpoDoTesteGratis})
	if repetido.Code != 409 || codigo(t, repetido) != "IDENTIDADE_ACESSO.USUARIO_JA_EXISTE" {
		t.Fatalf("e-mail repetido: %d %s", repetido.Code, repetido.Body.String())
	}
	outra := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis",
		corpo: strings.Replace(corpoDoTesteGratis, "Carla@Gmail.com", "carla2@gmail.com", 1)})
	if outra.Code != 201 || !strings.Contains(outra.Body.String(), `"usuario":"carla.dias2"`) {
		t.Fatalf("segunda empresa sem CNPJ: %d %s", outra.Code, outra.Body.String())
	}
}

func TestCadastroDoTesteGratisRecusas(t *testing.T) {
	a := montar(t)
	casos := []struct {
		corpo, campo string
	}{
		{`{}`, "email"},
		{`{"email":"x@y.com","telefone":"47988887777","empresa":"X","versaoDosTermos":"2026-12-01"}`, "nome"},
		{`{"email":"nao-e-email","nome":"X","telefone":"47988887777","empresa":"X","versaoDosTermos":"2026-12-01"}`, "email"},
		{`{"email":"x@y.com","nome":"X","empresa":"X","versaoDosTermos":"2026-12-01"}`, "telefone"},
		{`{"email":"x@y.com","nome":"X","telefone":"1234","empresa":"X","versaoDosTermos":"2026-12-01"}`, "telefone"},
		{`{"email":"x@y.com","nome":"X","telefone":"abc","empresa":"X","versaoDosTermos":"2026-12-01"}`, "telefone"},
		{`{"email":"x@y.com","nome":"X","telefone":"47988887777","versaoDosTermos":"2026-12-01"}`, "empresa"},
		{`{"email":"x@y.com","nome":"X","telefone":"47988887777","empresa":"X"}`, "versaoDosTermos"},
		{`{"email":"x@y.com","nome":"X","telefone":"47988887777","empresa":"X","versaoDosTermos":"01/12/2026"}`, "versaoDosTermos"},
		{`{"email":"x@y.com","nome":"` + strings.Repeat("n", 151) + `","telefone":"47988887777","empresa":"X","versaoDosTermos":"2026-12-01"}`, "nome"},
	}
	for i, c := range casos {
		// Um IP por caso: o limite público é por IP e rota.
		rec := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: c.corpo, remoto: "198.51.100." + string(rune('1'+i))})
		if rec.Code != 400 || codigo(t, rec) != "COMUM.DADOS_INVALIDOS" || !strings.Contains(rec.Body.String(), `"campo":"`+c.campo+`"`) {
			t.Errorf("%s: %d %s", c.corpo, rec.Code, rec.Body.String())
		}
	}
	if len(a.emails()) != 0 {
		t.Fatal("recusa mandou e-mail")
	}
}

// O "não sou um robô" ligado (MODUL_TURNSTILE_SECRET): sem token ou recusado = 422; Cloudflare fora = 503; aceito = 201.
func TestCadastroDoTesteGratisComTurnstile(t *testing.T) {
	a := montar(t)
	var recebido url.Values
	aceitar, falhar := false, false
	a.m.turnstile.segredo = "segredo-do-teste"
	a.m.turnstile.enviar = func(_ context.Context, f url.Values) (bool, error) {
		recebido = f
		if falhar {
			return false, errors.New("sem rede")
		}
		return aceitar, nil
	}
	semToken := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: corpoDoTesteGratis})
	if semToken.Code != 422 || codigo(t, semToken) != "PLATAFORMA.VERIFICACAO_FALHOU" || recebido != nil {
		t.Fatalf("sem token: %d %s", semToken.Code, semToken.Body.String())
	}
	comToken := strings.Replace(corpoDoTesteGratis, `"empresa"`, `"verificacao":"token-do-widget","empresa"`, 1)
	recusado := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: comToken})
	if recusado.Code != 422 || codigo(t, recusado) != "PLATAFORMA.VERIFICACAO_FALHOU" ||
		recebido.Get("secret") != "segredo-do-teste" || recebido.Get("response") != "token-do-widget" ||
		recebido.Get("remoteip") != "203.0.113.7" {
		t.Fatalf("recusado: %d %s %v", recusado.Code, recusado.Body.String(), recebido)
	}
	falhar = true
	fora := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: comToken, remoto: "198.51.100.1"})
	if fora.Code != 503 || codigo(t, fora) != "PLATAFORMA.VERIFICACAO_INDISPONIVEL" {
		t.Fatalf("Cloudflare fora: %d %s", fora.Code, fora.Body.String())
	}
	falhar, aceitar = false, true
	if ok := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: comToken, remoto: "198.51.100.1"}); ok.Code != 201 {
		t.Fatalf("aceito: %d %s", ok.Code, ok.Body.String())
	}
	if _, existe, _ := a.m.usuarios.buscarPorEmail(t.Context(), "carla@gmail.com"); !existe {
		t.Fatal("usuário não criado")
	}
}
