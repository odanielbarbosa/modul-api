package plataforma

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func (a *ambiente) gerarConvite(token string) string {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/convite", token: token})
	var r respostaDoConviteGerado
	lerJSON(rec, &r)
	if rec.Code != 201 || len(r.Token) != 43 || !r.CriadoEm.Equal(a.relogio.Agora()) {
		a.t.Fatalf("gerar convite: %d %s", rec.Code, rec.Body.String())
	}
	return r.Token
}

func TestConviteGerarAbrirEDesativar(t *testing.T) {
	a, op, ana, beto := duasEmpresas(t)
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios/convite", token: ana.Token}); rec.Code != 200 ||
		strings.TrimSpace(rec.Body.String()) != `{"ativo":false,"criadoEm":null}` {
		t.Fatalf("sem convite: %d %s", rec.Code, rec.Body.String())
	}
	primeiro := a.gerarConvite(ana.Token)
	a.relogio.Avancar(time.Minute)
	segundo := a.gerarConvite(ana.Token)
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios/convite", token: ana.Token}); rec.Code != 200 ||
		strings.TrimSpace(rec.Body.String()) != `{"ativo":true,"criadoEm":"2026-12-07T12:01:00Z"}` {
		t.Fatalf("convite ativo: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/convites/" + primeiro}); rec.Code != 404 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.CONVITE_INVALIDO" {
		t.Fatalf("link antigo: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/convites/" + segundo}); rec.Code != 200 ||
		strings.TrimSpace(rec.Body.String()) != `{"empresa":"Alfa Obras Ltda"}` {
		t.Fatalf("abrir: %d %s", rec.Code, rec.Body.String())
	}
	daBeta := a.gerarConvite(beto.Token)
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/convites/" + daBeta}); !strings.Contains(rec.Body.String(), `"Beta"`) {
		t.Fatalf("nome fantasia: %s", rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/convites/" + strings.Repeat("x", 129)}); rec.Code != 404 {
		t.Fatalf("token grande: %d", rec.Code)
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios/convite", token: op.Token}); rec.Code != 403 ||
		codigo(t, rec) != "COMUM.OPERADOR_SEM_EMPRESA" {
		t.Fatalf("operador: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 2; i++ { // idempotente
		if rec := a.chamar(pedido{metodo: "DELETE", caminho: "/usuarios/convite", token: ana.Token}); rec.Code != 204 {
			t.Fatalf("desativar: %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/convites/" + segundo}); rec.Code != 404 {
		t.Fatalf("link desativado: %d", rec.Code)
	}
	// O link da Beta continua valendo.
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/convites/" + daBeta}); rec.Code != 200 {
		t.Fatalf("link da Beta: %d", rec.Code)
	}
}

func TestPedidoDeAcessoAprovadoERecusado(t *testing.T) {
	a, _, ana, beto := duasEmpresas(t)
	token := a.gerarConvite(ana.Token)
	pedir := func(corpo string) *pedidoHTTP {
		rec := a.chamar(pedido{metodo: "POST", caminho: "/convites/" + token + "/pedidos", corpo: corpo})
		return &pedidoHTTP{rec.Code, codigo(t, rec), rec.Body.String()}
	}
	if r := pedir(`{"nome":"Dani","email":"Dani@Mail.com"}`); r.status != 202 ||
		strings.TrimSpace(r.corpo) != `{"situacao":"PENDENTE"}` {
		t.Fatalf("pedir: %+v", r)
	}
	aviso := a.emailCom(a.emails(), "pedido de acesso à Alfa Obras Ltda")
	if aviso.Para != "ana@gmail.com" || !strings.Contains(aviso.CorpoHTML, urlDoApp+"/configuracoes/usuarios") {
		t.Fatalf("aviso ao gestor: %+v", aviso)
	}
	if r := pedir(`{"nome":"Dani","email":"dani@mail.com"}`); r.status != 202 || len(a.emails()) != 0 {
		t.Fatalf("pedir de novo: %+v", r)
	}
	for corpo, esperado := range map[string]string{
		`{"email":"x@mail.com"}`:                      "IDENTIDADE_ACESSO.DADOS_INVALIDOS",
		`{"nome":"Ana","email":"ana@gmail.com"}`:      "IDENTIDADE_ACESSO.USUARIO_JA_EXISTE",
		`{"nome":"X","email":"nao-e-email"}`:          "COMUM.DADOS_INVALIDOS",
		`{"nome":"` + strings.Repeat("n", 151) + `"}`: "COMUM.DADOS_INVALIDOS",
	} {
		if r := pedir(corpo); r.codigo != esperado {
			t.Fatalf("%s: %+v", corpo, r)
		}
	}
	a.relogio.Avancar(time.Minute)
	if r := pedir(`{"credencialGoogle":"` + a.credencialGoogle("gi@gmail.com", "Gi Google") + `"}`); r.status != 202 {
		t.Fatalf("pedir pelo Google: %+v", r)
	}
	a.emails()
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/google",
		corpo: `{"credencial":"` + a.credencialGoogle("gi@gmail.com", "Gi Google") + `"}`}); rec.Code != 409 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.ACESSO_PENDENTE" {
		t.Fatalf("google com pedido pendente: %d %s", rec.Code, rec.Body.String())
	}

	lista := a.chamar(pedido{metodo: "GET", caminho: "/usuarios/pedidos", token: ana.Token})
	var pedidos []respostaDoPedido
	lerJSON(lista, &pedidos)
	if lista.Code != 200 || len(pedidos) != 2 || pedidos[0].Email != "gi@gmail.com" || !pedidos[0].ViaGoogle ||
		pedidos[1].Nome != "Dani" || pedidos[1].Situacao != "PENDENTE" || !strings.Contains(lista.Body.String(), `"decididoEm":null`) {
		t.Fatalf("pedidos: %d %s", lista.Code, lista.Body.String())
	}
	gi, dani := pedidos[0], pedidos[1]

	// Isolamento: o gestor da Beta não vê nem decide os pedidos da Alfa.
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios/pedidos", token: beto.Token}); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("pedidos da Beta: %s", rec.Body.String())
	}
	for _, acao := range []string{"aprovar", "recusar"} {
		if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/pedidos/" + dani.ID + "/" + acao, token: beto.Token}); rec.Code != 404 ||
			codigo(t, rec) != "IDENTIDADE_ACESSO.PEDIDO_NAO_ENCONTRADO" {
			t.Fatalf("%s pela Beta: %d %s", acao, rec.Code, rec.Body.String())
		}
	}

	aprovado := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/pedidos/" + dani.ID + "/aprovar", token: ana.Token})
	var p respostaDoPedido
	lerJSON(aprovado, &p)
	if aprovado.Code != 200 || p.Situacao != "APROVADO" || p.DecididoEm == nil {
		t.Fatalf("aprovar: %d %s", aprovado.Code, aprovado.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/pedidos/" + dani.ID + "/recusar", token: ana.Token}); rec.Code != 409 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.PEDIDO_JA_DECIDIDO" || !strings.Contains(rec.Body.String(), "já foi aprovado") {
		t.Fatalf("decidir de novo: %d %s", rec.Code, rec.Body.String())
	}
	bemVindo := a.emailCom(a.emails(), "foi aprovado")
	link, _ := url.QueryUnescape(tokenDoLink(t, bemVindo.CorpoHTML, "/redefinir-senha?token="))
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/redefinir-senha",
		corpo: `{"token":"` + link + `","novaSenha":"senha-da-dani"}`}); rec.Code != 204 {
		t.Fatalf("definir a senha: %d %s", rec.Code, rec.Body.String())
	}
	tok, _ := a.entrar("dani@mail.com", "senha-da-dani")
	me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tok.Token})
	if !strings.Contains(me.Body.String(), `"acessos":["COMERCIAL_VISUALIZAR","CONTRATOS_VISUALIZAR","ESTOQUE_VISUALIZAR","FINANCEIRO_VISUALIZAR","LIA_VISUALIZAR","ORCAMENTOS_VISUALIZAR"]`) ||
		!strings.Contains(me.Body.String(), `"emailConfirmado":true`) {
		t.Fatalf("usuário aprovado: %s", me.Body.String())
	}

	recusado := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/pedidos/" + gi.ID + "/recusar", token: ana.Token})
	if recusado.Code != 200 || !strings.Contains(recusado.Body.String(), `"situacao":"RECUSADO"`) {
		t.Fatalf("recusar: %d %s", recusado.Code, recusado.Body.String())
	}
	if aviso := a.emailCom(a.emails(), "pedido de acesso"); aviso.Para != "gi@gmail.com" ||
		!strings.Contains(aviso.CorpoHTML, "n&atilde;o foi aprovado") {
		t.Fatalf("aviso da recusa: %+v", aviso)
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios/pedidos", token: ana.Token}); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("pendentes depois: %s", rec.Body.String())
	}
	// Recusado, pode pedir de novo.
	if r := pedir(`{"credencialGoogle":"` + a.credencialGoogle("gi@gmail.com", "Gi Google") + `"}`); r.status != 202 {
		t.Fatalf("pedir depois da recusa: %+v", r)
	}
}

func TestAprovarComAcessosEscolhidos(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	token := a.gerarConvite(ana.Token)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/convites/" + token + "/pedidos",
		corpo: `{"credencialGoogle":"` + a.credencialGoogle("gi@gmail.com", "Gi") + `"}`}); rec.Code != 202 {
		t.Fatalf("pedir: %d %s", rec.Code, rec.Body.String())
	}
	var pedidos []respostaDoPedido
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/usuarios/pedidos", token: ana.Token}), &pedidos)
	caminho := "/usuarios/pedidos/" + pedidos[0].ID + "/aprovar"
	if rec := a.chamar(pedido{metodo: "POST", caminho: caminho, token: ana.Token,
		corpo: `{"acessos":["EMPRESAS_VISUALIZAR"]}`}); rec.Code != 403 || codigo(t, rec) != "IDENTIDADE_ACESSO.ACESSO_NAO_CONCEDIVEL" {
		t.Fatalf("acesso não concedível: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: caminho, token: ana.Token,
		corpo: `{"acessos":["COMERCIAL_EDITAR"]}`}); rec.Code != 200 {
		t.Fatalf("aprovar: %d %s", rec.Code, rec.Body.String())
	}
	aviso := a.emailCom(a.emails(), "foi aprovado")
	if !strings.Contains(aviso.CorpoHTML, "Entrar com o Google") && !strings.Contains(aviso.CorpoHTML, "<strong>Google</strong>") {
		t.Fatalf("aviso do Google: %s", aviso.CorpoHTML)
	}
	rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/google", corpo: `{"credencial":"` + a.credencialGoogle("gi@gmail.com", "Gi") + `"}`})
	if rec.Code != 200 {
		t.Fatalf("entrar com o Google: %d %s", rec.Code, rec.Body.String())
	}
}

type pedidoHTTP struct {
	status        int
	codigo, corpo string
}
