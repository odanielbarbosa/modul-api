package plataforma

import (
	"context"
	"encoding/json"
	"testing"
)

const loginDoComercialNoTeste = "/auth/login/comercial"

// O Comercial entra só com a senha, e essa sessão não vale para o resto, nem depois de renovar.
func TestLoginDoComercialSemMFAESoParaEle(t *testing.T) {
	a := montar(t)
	a.setup()
	rec := a.chamar(pedido{metodo: "POST", caminho: loginDoComercialNoTeste, corpo: `{"email":"op@modul.com.br","senha":"senha-forte-1"}`})
	var tok tokenResposta
	_ = json.Unmarshal(rec.Body.Bytes(), &tok)
	cookie := cookieDaSessao(rec)
	if rec.Code != 200 || tok.Token == "" || cookie == nil {
		t.Fatalf("login do comercial: %d %s", rec.Code, rec.Body.String())
	}

	conferir := func(quando, token string) {
		t.Helper()
		if me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: token}); me.Code != 200 {
			t.Fatalf("%s, /auth/me: %d", quando, me.Code)
		}
		for _, p := range []pedido{
			{metodo: "GET", caminho: "/empresas"},
			{metodo: "GET", caminho: "/usuarios"},
			{metodo: "GET", caminho: "/acessos/catalogo"},
			{metodo: "POST", caminho: "/auth/trocar-senha", corpo: `{"senhaAtual":"senha-forte-1","novaSenha":"senha-forte-2"}`},
		} {
			p.token = token
			if r := a.chamar(p); r.Code != 403 || codigo(t, r) != "COMUM.SESSAO_RESTRITA" {
				t.Fatalf("%s, %s %s: %d %s", quando, p.metodo, p.caminho, r.Code, r.Body.String())
			}
		}
	}
	conferir("no login", tok.Token)

	// Duas renovações: o escopo segue na sessão. E a aba concorrente (mesmo cookie) também sai restrita.
	for range 2 {
		usado := cookie.Value
		r := a.renovar(usado)
		_ = json.Unmarshal(r.Body.Bytes(), &tok)
		if cookie = cookieDaSessao(r); r.Code != 200 || cookie == nil {
			t.Fatalf("renovar: %d %s", r.Code, r.Body.String())
		}
		conferir("renovada", tok.Token)
		aba := a.renovar(usado)
		_ = json.Unmarshal(aba.Body.Bytes(), &tok)
		conferir("aba concorrente", tok.Token)
	}

	// O login de sempre continua pedindo o código.
	if _, etapa := a.loginDoOperador(); etapa == "" {
		t.Fatal("o /auth/login do operador devia pedir o MFA")
	}
	inteiro, _ := a.entrar("op@modul.com.br", "senha-forte-1")
	if r := a.chamar(pedido{metodo: "GET", caminho: "/empresas", token: inteiro.Token}); r.Code != 200 {
		t.Fatalf("a sessão com MFA abre a gestão: %d", r.Code)
	}
}

func TestLoginDoComercialRecusas(t *testing.T) {
	a := montar(t)
	a.setup()
	errada := a.chamar(pedido{metodo: "POST", caminho: loginDoComercialNoTeste, corpo: `{"email":"op@modul.com.br","senha":"outra"}`})
	if errada.Code != 401 || codigo(t, errada) != "IDENTIDADE_ACESSO.CREDENCIAIS_INVALIDAS" || cookieDaSessao(errada) != nil {
		t.Fatalf("senha errada: %d %s", errada.Code, errada.Body.String())
	}

	ctx := context.Background()
	op, _, err := a.m.usuarios.buscarPorIdentificacao(ctx, "op@modul.com.br")
	if err != nil {
		t.Fatal(err)
	}
	provisoria := op
	provisoria.SenhaProvisoria = true
	if _, err := a.m.salvarUsuario(ctx, op, provisoria); err != nil {
		t.Fatal(err)
	}
	r := a.chamar(pedido{metodo: "POST", caminho: loginDoComercialNoTeste, corpo: `{"email":"op@modul.com.br","senha":"senha-forte-1"}`})
	if r.Code != 403 || codigo(t, r) != "IDENTIDADE_ACESSO.SENHA_PROVISORIA" || cookieDaSessao(r) != nil {
		t.Fatalf("senha provisória: %d %s", r.Code, r.Body.String())
	}
}
