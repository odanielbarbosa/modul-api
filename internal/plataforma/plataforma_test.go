package plataforma

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

const tokenDeSetup = "token-de-setup-do-teste"

type ambiente struct {
	t       *testing.T
	h       http.Handler
	m       *Modulo
	relogio *relogio.Fixo
	fila    *fila.Fila
	caixa   *caixaDeEmails
	// criadas: as empresas da mensagem EmpresaCriada que a fila já entregou (empresasCriadas esvazia)
	criadas *empresasAvisadas
	// segredos do MFA dos operadores (por e-mail minúsculo), cadastrados pelo entrar
	segredos map[string]string
}

func montar(t *testing.T) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), 15*time.Minute, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	d := app.NovasDeps(c, r, emissor)
	m := Novo(Deps{Dynamo: c, Relogio: r, Emissor: emissor, Limites: d.Limites, Fila: d.Fila},
		Config{TokenDeSetup: tokenDeSetup, CookieSeguro: true, URLDoApp: urlDoApp})
	m.senhas.custo = 4 // BCrypt rápido nos testes
	h := app.Handler(d, app.Opcoes{Conferencia: m, RotaComSenhaProvisoria: m.RotaComSenhaProvisoria}, m)
	a := &ambiente{t: t, h: h, m: m, relogio: r, fila: d.Fila, segredos: map[string]string{}}
	a.prepararEmails()
	return a
}

type pedido struct {
	metodo, caminho, corpo, token, cookie string
	remoto                                string // endereço de origem (vazio = 203.0.113.7)
	cabecalhos                            map[string]string
}

func (a *ambiente) chamar(p pedido) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(p.metodo, p.caminho, strings.NewReader(p.corpo))
	req.RemoteAddr = "203.0.113.7:5000"
	if p.remoto != "" {
		req.RemoteAddr = p.remoto + ":5000"
	}
	if p.corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.token != "" {
		req.Header.Set("Authorization", "Bearer "+p.token)
	}
	if p.cookie != "" {
		req.AddCookie(&http.Cookie{Name: NomeDoCookie, Value: p.cookie})
	}
	for k, v := range p.cabecalhos {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func codigo(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return p.Codigo
}

func cookieDaSessao(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == NomeDoCookie {
			return c
		}
	}
	return nil
}

const corpoDoSetup = `{"empresa":{"razaoSocial":"Ártico Construções Ltda","cnpj":"11.222.333/0001-81"},
	"admin":{"nome":"Operador","email":"Op@Modul.com.br","senha":"senha-forte-1"}}`

func (a *ambiente) setup() {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "POST", caminho: "/setup", corpo: corpoDoSetup,
		cabecalhos: map[string]string{"X-Setup-Token": tokenDeSetup}})
	if rec.Code != http.StatusCreated {
		a.t.Fatalf("setup: %d %s", rec.Code, rec.Body.String())
	}
}

type tokenResposta struct {
	Token           string `json:"token"`
	Tipo            string `json:"tipo"`
	SenhaProvisoria bool   `json:"senhaProvisoria"`
}

func (a *ambiente) entrar(email, senha string) (tokenResposta, *http.Cookie) {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/login",
		corpo: `{"email":"` + email + `","senha":"` + senha + `"}`})
	if rec.Code == http.StatusUnauthorized && codigo(a.t, rec) == "IDENTIDADE_ACESSO.MFA_NECESSARIO" {
		rec = a.passarMFA(email, rec)
	}
	if rec.Code != http.StatusOK {
		a.t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	var tok tokenResposta
	_ = json.Unmarshal(rec.Body.Bytes(), &tok)
	return tok, cookieDaSessao(rec)
}

func (a *ambiente) renovar(cookie string) *httptest.ResponseRecorder {
	return a.chamar(pedido{metodo: "POST", caminho: "/auth/refresh", cookie: cookie,
		cabecalhos: map[string]string{HeaderAntiCSRF: "XMLHttpRequest"}})
}

func TestSetup(t *testing.T) {
	a := montar(t)
	sem := a.chamar(pedido{metodo: "POST", caminho: "/setup", corpo: corpoDoSetup})
	if sem.Code != 403 || codigo(t, sem) != "PLATAFORMA.SETUP_TOKEN_INVALIDO" {
		t.Fatalf("sem token: %d %s", sem.Code, sem.Body.String())
	}
	invalido := a.chamar(pedido{metodo: "POST", caminho: "/setup",
		corpo:      strings.Replace(corpoDoSetup, "0001-81", "0001-82", 1),
		cabecalhos: map[string]string{"X-Setup-Token": tokenDeSetup}})
	if invalido.Code != 422 || codigo(t, invalido) != "EMPRESA.CNPJ_INVALIDO" {
		t.Fatalf("cnpj inválido: %d %s", invalido.Code, invalido.Body.String())
	}
	vazio := a.chamar(pedido{metodo: "POST", caminho: "/setup", corpo: `{"empresa":{}}`,
		cabecalhos: map[string]string{"X-Setup-Token": tokenDeSetup}})
	if vazio.Code != 400 || !strings.Contains(vazio.Body.String(), "razaoSocial é obrigatória") {
		t.Fatalf("corpo vazio: %d %s", vazio.Code, vazio.Body.String())
	}

	ok := a.chamar(pedido{metodo: "POST", caminho: "/setup", corpo: corpoDoSetup,
		cabecalhos: map[string]string{"X-Setup-Token": tokenDeSetup}})
	var resposta respostaDoSetup
	_ = json.Unmarshal(ok.Body.Bytes(), &resposta)
	if ok.Code != 201 || resposta.Email != "op@modul.com.br" || resposta.Modulos[0] != "FINANCEIRO" {
		t.Fatalf("setup: %d %s", ok.Code, ok.Body.String())
	}
	deNovo := a.chamar(pedido{metodo: "POST", caminho: "/setup", corpo: corpoDoSetup,
		cabecalhos: map[string]string{"X-Setup-Token": tokenDeSetup}})
	if deNovo.Code != 409 || codigo(t, deNovo) != "PLATAFORMA.SISTEMA_JA_INICIALIZADO" {
		t.Fatalf("segundo setup: %d %s", deNovo.Code, deNovo.Body.String())
	}
	// O domínio sai da razão social, sem acento.
	empresa, errID := uuid.Parse(resposta.EmpresaID)
	usado, _ := a.m.empresas.existe(context.Background(), "DOMINIO#artico.com.br")
	if !usado || errID != nil || empresa == uuid.Nil {
		t.Fatal("domínio artico.com.br não gravado")
	}
}

func TestLoginMeECatalogo(t *testing.T) {
	a := montar(t)
	a.setup()

	errada := a.chamar(pedido{metodo: "POST", caminho: "/auth/login", corpo: `{"email":"op@modul.com.br","senha":"x"}`})
	if errada.Code != 401 || codigo(t, errada) != "IDENTIDADE_ACESSO.CREDENCIAIS_INVALIDAS" {
		t.Fatalf("senha errada: %d %s", errada.Code, errada.Body.String())
	}
	semCampos := a.chamar(pedido{metodo: "POST", caminho: "/auth/login", corpo: `{"usuario":"  ","senha":"x"}`})
	if semCampos.Code != 400 || !strings.Contains(semCampos.Body.String(), "usuário é obrigatório") {
		t.Fatalf("sem campos: %d %s", semCampos.Code, semCampos.Body.String())
	}

	tok, cookie := a.entrar("OP@modul.com.br", "senha-forte-1")
	if tok.Tipo != "Bearer" || cookie == nil || !cookie.HttpOnly || !cookie.Secure ||
		cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/api/auth" || cookie.MaxAge != 3600 {
		t.Fatalf("token ou cookie: %+v %+v", tok, cookie)
	}

	me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tok.Token})
	var u respostaDoUsuario
	_ = json.Unmarshal(me.Body.Bytes(), &u)
	if me.Code != 200 || u.Tipo != "OPERADOR" || u.EmpresaID != nil || !u.EmailConfirmado ||
		!strings.Contains(strings.Join(u.Acessos, ","), "EMPRESAS_EDITAR") || !strings.Contains(me.Body.String(), `"empresaId":null`) {
		t.Fatalf("me: %d %s", me.Code, me.Body.String())
	}

	cat := a.chamar(pedido{metodo: "GET", caminho: "/acessos/catalogo", token: tok.Token})
	var lista []recursoDoCatalogo
	_ = json.Unmarshal(cat.Body.Bytes(), &lista)
	if cat.Code != 200 || len(lista) != 12 || lista[0].Recurso != "EMPRESAS" || lista[5].Recurso != "GESTAO_DO_NEGOCIO" || lista[6].Recurso != "FINANCEIRO" ||
		lista[0].Operacoes[1].Codigo != "EMPRESAS_EDITAR" {
		t.Fatalf("catálogo: %d %s", cat.Code, cat.Body.String())
	}
	semToken := a.chamar(pedido{metodo: "GET", caminho: "/acessos/catalogo"})
	if semToken.Code != 401 {
		t.Fatalf("catálogo sem token: %d", semToken.Code)
	}

	opcoes := a.chamar(pedido{metodo: "GET", caminho: "/auth/opcoes"})
	if opcoes.Code != 200 || strings.TrimSpace(opcoes.Body.String()) != `{"googleClientId":null}` {
		t.Fatalf("opções: %d %s", opcoes.Code, opcoes.Body.String())
	}
}

func TestRefreshRotacionaEDetectaReuso(t *testing.T) {
	a := montar(t)
	a.setup()
	_, primeiro := a.entrar("op@modul.com.br", "senha-forte-1")

	semHeader := a.chamar(pedido{metodo: "POST", caminho: "/auth/refresh", cookie: primeiro.Value})
	if semHeader.Code != 403 || codigo(t, semHeader) != "IDENTIDADE_ACESSO.X_REQUESTED_WITH_AUSENTE" {
		t.Fatalf("sem header: %d %s", semHeader.Code, semHeader.Body.String())
	}

	a.relogio.Avancar(time.Minute)
	rec := a.renovar(primeiro.Value)
	segundo := cookieDaSessao(rec)
	if rec.Code != 200 || segundo == nil || segundo.Value == primeiro.Value {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body.String())
	}

	// Outra aba com o mesmo cookie logo depois: só o token, sem cookie novo.
	a.relogio.Avancar(2 * time.Second)
	aba := a.renovar(primeiro.Value)
	if aba.Code != 200 || cookieDaSessao(aba) != nil {
		t.Fatalf("aba concorrente: %d %v", aba.Code, cookieDaSessao(aba))
	}

	// Fora da tolerância: reuso → a família toda cai e o cookie é apagado.
	a.relogio.Avancar(time.Minute)
	reuso := a.renovar(primeiro.Value)
	if reuso.Code != 401 || codigo(t, reuso) != "IDENTIDADE_ACESSO.SESSAO_REUTILIZADA" ||
		cookieDaSessao(reuso) == nil || cookieDaSessao(reuso).MaxAge >= 0 {
		t.Fatalf("reuso: %d %s", reuso.Code, reuso.Body.String())
	}
	depois := a.renovar(segundo.Value)
	if depois.Code != 401 || codigo(t, depois) != "IDENTIDADE_ACESSO.SESSAO_INVALIDA" {
		t.Fatalf("família encerrada: %d %s", depois.Code, depois.Body.String())
	}
}

func TestSessaoVenceParadaOuNoTeto(t *testing.T) {
	a := montar(t)
	a.setup()
	_, parado := a.entrar("op@modul.com.br", "senha-forte-1")
	a.relogio.Avancar(61 * time.Minute)
	if rec := a.renovar(parado.Value); rec.Code != 401 {
		t.Fatalf("parada mais que 1 h: %d", rec.Code)
	}

	_, cookie := a.entrar("op@modul.com.br", "senha-forte-1")
	for i := 0; i < 16; i++ { // 16 × 30 min = 8 h de uso sem parar
		a.relogio.Avancar(30 * time.Minute)
		rec := a.renovar(cookie.Value)
		if rec.Code != 200 {
			if i < 15 {
				t.Fatalf("renovação %d recusada antes do teto: %s", i, rec.Body.String())
			}
			return
		}
		cookie = cookieDaSessao(rec)
	}
	t.Fatal("a sessão passou do teto de 8 h")
}

func TestTrocarSenhaLogoutESairDeTodos(t *testing.T) {
	a := montar(t)
	a.setup()
	tok, cookie := a.entrar("op@modul.com.br", "senha-forte-1")
	_, outroNavegador := a.entrar("op@modul.com.br", "senha-forte-1")

	errada := a.chamar(pedido{metodo: "POST", caminho: "/auth/trocar-senha", token: tok.Token,
		corpo: `{"senhaAtual":"nao-e-essa","novaSenha":"nova-senha-1"}`})
	if errada.Code != 401 {
		t.Fatalf("senha atual errada: %d", errada.Code)
	}
	curta := a.chamar(pedido{metodo: "POST", caminho: "/auth/trocar-senha", token: tok.Token,
		corpo: `{"senhaAtual":"senha-forte-1","novaSenha":"curta"}`})
	if curta.Code != 400 || !strings.Contains(curta.Body.String(), "nova senha deve ter de 8 a 72 caracteres") {
		t.Fatalf("nova curta: %d %s", curta.Code, curta.Body.String())
	}
	trocou := a.chamar(pedido{metodo: "POST", caminho: "/auth/trocar-senha", token: tok.Token,
		corpo:      `{"senhaAtual":"senha-forte-1","novaSenha":"nova-senha-1"}`,
		cabecalhos: map[string]string{"Idempotency-Key": uuid.NewString()}})
	novo := cookieDaSessao(trocou)
	if trocou.Code != 200 || novo == nil || !strings.Contains(trocou.Body.String(), `"versao":1`) ||
		trocou.Header().Get("Idempotent-Replayed") != "" {
		t.Fatalf("trocar: %d %s", trocou.Code, trocou.Body.String())
	}
	// O token antigo ficou desatualizado; as sessões antigas não renovam; a nova sim.
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tok.Token}); rec.Code != 401 {
		t.Fatalf("token antigo: %d", rec.Code)
	}
	if rec := a.renovar(outroNavegador.Value); rec.Code != 401 {
		t.Fatalf("sessão antiga: %d", rec.Code)
	}
	rec := a.renovar(novo.Value)
	if rec.Code != 200 {
		t.Fatalf("sessão nova: %d %s", rec.Code, rec.Body.String())
	}
	var renovado tokenResposta
	_ = json.Unmarshal(rec.Body.Bytes(), &renovado)
	if me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: renovado.Token}); me.Code != 200 {
		t.Fatalf("token renovado: %d", me.Code)
	}

	// Logout: 204, cookie apagado, sessão encerrada.
	logout := a.chamar(pedido{metodo: "POST", caminho: "/auth/logout", cookie: cookieDaSessao(rec).Value,
		cabecalhos: map[string]string{HeaderAntiCSRF: "XMLHttpRequest"}})
	if logout.Code != 204 || cookieDaSessao(logout).MaxAge >= 0 {
		t.Fatalf("logout: %d", logout.Code)
	}
	if r := a.renovar(cookieDaSessao(rec).Value); r.Code != 401 {
		t.Fatalf("depois do logout: %d", r.Code)
	}

	// Sair de todos: nenhuma sessão renova mais.
	_, c1 := a.entrar("op@modul.com.br", "nova-senha-1")
	t2, c2 := a.entrar("op@modul.com.br", "nova-senha-1")
	sair := a.chamar(pedido{metodo: "POST", caminho: "/auth/sair-de-todos", token: t2.Token})
	if sair.Code != 204 {
		t.Fatalf("sair de todos: %d %s", sair.Code, sair.Body.String())
	}
	for _, c := range []*http.Cookie{c1, c2} {
		if r := a.renovar(c.Value); r.Code != 401 {
			t.Fatalf("sessão depois de sair de todos: %d", r.Code)
		}
	}
	_ = cookie
}

func TestLimiteDeSenhasErradasPorEmail(t *testing.T) {
	a := montar(t)
	a.setup()
	for i := 0; i < 5; i++ {
		if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/login",
			corpo: `{"email":"op@modul.com.br","senha":"errada"}`}); rec.Code != 401 {
			t.Fatalf("tentativa %d: %d", i, rec.Code)
		}
	}
	rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/login", corpo: `{"email":"op@modul.com.br","senha":"senha-forte-1"}`})
	if rec.Code != 429 || codigo(t, rec) != "COMUM.MUITAS_TENTATIVAS" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("sexta tentativa: %d %s", rec.Code, rec.Body.String())
	}
	// Acerto não conta: depois da janela, entra.
	a.relogio.Avancar(16 * time.Minute)
	a.entrar("op@modul.com.br", "senha-forte-1")
}

// Ataque distribuído: cada IP erra uma vez. Passado o balde do e-mail (10), IPs sem falhas ainda tentam, até o teto
// por e-mail (30 por hora); depois, nem o dono entra até a hora virar.
func TestLoginSobAtaqueDistribuidoTemTetoPorEmail(t *testing.T) {
	a := montar(t)
	a.setup()
	errar := func(i int) *httptest.ResponseRecorder {
		return a.chamar(pedido{metodo: "POST", caminho: "/auth/login", remoto: fmt.Sprintf("198.51.100.%d", i),
			corpo: `{"email":"op@modul.com.br","senha":"errada"}`})
	}
	for i := 1; i <= 40; i++ {
		if rec := errar(i); rec.Code != 401 {
			t.Fatalf("tentativa %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	if rec := errar(41); rec.Code != 429 || codigo(t, rec) != "COMUM.MUITAS_TENTATIVAS" {
		t.Fatalf("depois do teto: %d %s", rec.Code, rec.Body.String())
	}
	a.relogio.Avancar(time.Hour)
	a.entrar("op@modul.com.br", "senha-forte-1")
}

// A conferência do token de um membro: empresa inativa, usuário inativo, versão antiga.
func TestConferenciaDoMembro(t *testing.T) {
	a := montar(t)
	ctx := context.Background()
	idDaEmpresa := uuid.New()
	empresa := tenant.DoCadastro(idDaEmpresa)
	e := Empresa{ID: idDaEmpresa.String(), RazaoSocial: "Beta Ltda", Cnpj: "11222333000181", Dominio: "beta.com.br",
		Situacao: EmpresaAtiva}
	hash, _ := a.m.senhas.codificar("senha-do-membro")
	u := Usuario{ID: uuid.NewString(), Tipo: auth.TipoMembro, EmpresaID: e.ID, Nome: "Membro", Email: "m@beta.com.br",
		SenhaHash: hash, Acessos: []string{"FINANCEIRO_VISUALIZAR"}, Situacao: UsuarioAtivo, Versao: 3}
	itens, _, _ := a.m.empresas.itensParaCriar(e, empresa)
	doUsuario, _ := a.m.usuarios.itensParaCriar(u)
	if _, err := a.m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: append(itens, doUsuario...)}); err != nil {
		t.Fatal(err)
	}
	tok, _ := a.entrar("m@beta.com.br", "senha-do-membro")
	quem, _ := a.m.emissor.Autenticar(tok.Token)
	if s, err := a.m.Conferir(ctx, quem); err != nil || s != auth.Vigente {
		t.Fatalf("vigente: %v %v", s, err)
	}
	antigo := quem
	versao := int64(2)
	antigo.Versao = &versao
	if s, _ := a.m.Conferir(ctx, antigo); s != auth.Desatualizado {
		t.Fatalf("versão antiga: %v", s)
	}
	_, _ = a.m.c.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: &a.m.tabela, Key: chaveDaEmpresa(empresa), UpdateExpression: strp("SET situacao = :s"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":s": texto(EmpresaInativa)},
	})
	if s, _ := a.m.Conferir(ctx, quem); s != auth.EmpresaInativa {
		t.Fatalf("empresa inativa: %v", s)
	}
	me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tok.Token})
	if me.Code != 401 || codigo(t, me) != "COMUM.EMPRESA_INATIVA" {
		t.Fatalf("me com empresa inativa: %d %s", me.Code, me.Body.String())
	}
	login := a.chamar(pedido{metodo: "POST", caminho: "/auth/login", corpo: `{"email":"m@beta.com.br","senha":"senha-do-membro"}`})
	if login.Code != 403 || codigo(t, login) != "IDENTIDADE_ACESSO.EMPRESA_INATIVA" {
		t.Fatalf("login com empresa inativa: %d %s", login.Code, login.Body.String())
	}
}

func strp(s string) *string { return &s }
