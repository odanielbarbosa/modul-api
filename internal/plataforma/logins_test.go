package plataforma

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
)

func TestSugerirENormalizarLogin(t *testing.T) {
	for nome, esperado := range map[string]string{
		"João da Silva": "joao.silva", "  Ana  ": "ana", "Zé": "ze0", "": "usuario", "Maria-Luísa O'Neil": "maria.luisa.o.neil",
		"Antônio Carlos dos Santos Júnior": "antonio.junior",
	} {
		if s := SugerirLogin(nome); s != esperado {
			t.Errorf("SugerirLogin(%q) = %q, esperado %q", nome, s, esperado)
		}
	}
	if l, err := NormalizarLogin("  Joao.Silva "); err != nil || l != "joao.silva" {
		t.Fatalf("normalizar: %q %v", l, err)
	}
	for _, ruim := range []string{"jo", ".joao", "joão", "joao silva", "a@b.com", ""} {
		if _, err := NormalizarLogin(ruim); err == nil {
			t.Errorf("%q devia ser inválido", ruim)
		}
	}
}

func TestCriarUsuarioComLoginELogarPorEle(t *testing.T) {
	a, _, ana, beto := duasEmpresas(t)
	if ana.Usuario != "ana.gestora" {
		t.Fatalf("gestora: %q", ana.Usuario)
	}
	// sem usuário: gerado do nome; sem e-mail: tudo bem
	joao := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"João da Silva","senha":"senha-do-joao"}`)
	if joao.Usuario != "joao.silva" || joao.Email != "" || joao.EmailConfirmado {
		t.Fatalf("joão: %+v", joao)
	}
	// o mesmo nome em outra empresa: número no fim
	outro := a.criarUsuarioPelaAPI(beto.Token, `{"nome":"João Silva","senha":"senha-do-joao"}`)
	if outro.Usuario != "joao.silva2" {
		t.Fatalf("outro joão: %q", outro.Usuario)
	}
	// escolhido e em uso: 409; inválido: 422
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
		corpo: `{"nome":"Jo","usuario":"Joao.Silva","senha":"senha-do-jo"}`}); rec.Code != 409 || codigo(t, rec) != "IDENTIDADE_ACESSO.LOGIN_EM_USO" {
		t.Fatalf("login em uso: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
		corpo: `{"nome":"Jo","usuario":"jo ão","senha":"senha-do-jo"}`}); rec.Code != 422 || codigo(t, rec) != "IDENTIDADE_ACESSO.LOGIN_INVALIDO" {
		t.Fatalf("login inválido: %d %s", rec.Code, rec.Body.String())
	}
	escolhido := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Carla","usuario":"carla.fin","email":"carla@alfa.com","senha":"senha-da-carla"}`)
	if escolhido.Usuario != "carla.fin" || escolhido.Email != "carla@alfa.com" {
		t.Fatalf("carla: %+v", escolhido)
	}

	// entra pelo usuário (maiúsculas não importam); o login antigo, pelo e-mail, ainda vale
	tok, _ := a.entrar("Joao.Silva", "senha-do-joao")
	me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tok.Token})
	var u respostaDoUsuario
	lerJSON(me, &u)
	if u.Usuario != "joao.silva" {
		t.Fatalf("me: %s", me.Body.String())
	}
	a.entrar("carla@alfa.com", "senha-da-carla")
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/login", corpo: `{"usuario":"joao.silva","senha":"errada"}`}); rec.Code != 401 {
		t.Fatalf("senha errada: %d", rec.Code)
	}

	// o gestor troca o usuário e o e-mail: o antigo deixa de entrar
	editar := a.chamar(pedido{metodo: "PUT", caminho: "/usuarios/" + joao.ID, token: ana.Token,
		corpo: `{"nome":"João da Silva","acessos":[],"usuario":"jsilva","email":"joao@alfa.com"}`})
	lerJSON(editar, &u)
	if editar.Code != 200 || u.Usuario != "jsilva" || u.Email != "joao@alfa.com" || u.EmailConfirmado {
		t.Fatalf("editar: %d %s", editar.Code, editar.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/login", corpo: `{"usuario":"joao.silva","senha":"senha-do-joao"}`}); rec.Code != 401 {
		t.Fatalf("login antigo depois da troca: %d", rec.Code)
	}
	a.entrar("jsilva", "senha-do-joao")
	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/usuarios/" + joao.ID, token: ana.Token,
		corpo: `{"nome":"João","acessos":[],"usuario":"carla.fin"}`}); rec.Code != 409 || codigo(t, rec) != "IDENTIDADE_ACESSO.LOGIN_EM_USO" {
		t.Fatalf("trocar para usuário em uso: %d %s", rec.Code, rec.Body.String())
	}
	// o login livre de novo pode ser usado por outro
	a.criarUsuarioPelaAPI(ana.Token, `{"nome":"João da Silva","senha":"senha-do-joao"}`)
}

func TestMeuEmailPeloAviso(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	joao := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"João da Silva","senha":"senha-do-joao"}`)
	tok, _ := a.entrar("joao.silva", "senha-do-joao")

	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/auth/email", token: tok.Token, corpo: `{"email":"x"}`}); rec.Code != 400 {
		t.Fatalf("e-mail inválido: %d %s", rec.Code, rec.Body.String())
	}
	rec := a.chamar(pedido{metodo: "PUT", caminho: "/auth/email", token: tok.Token, corpo: `{"email":"Joao@Alfa.com"}`})
	var u respostaDoUsuario
	lerJSON(rec, &u)
	if rec.Code != 200 || u.Email != "joao@alfa.com" || u.EmailConfirmado || u.ID != joao.ID {
		t.Fatalf("meu e-mail: %d %s", rec.Code, rec.Body.String())
	}
	m := a.emailCom(a.emails(), "confirme o seu e-mail")
	if m.Para != "joao@alfa.com" {
		t.Fatalf("confirmação para %q", m.Para)
	}
	link := tokenDoLink(t, m.CorpoHTML, "/confirmar-email/")
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/confirmar-email", corpo: `{"token":"` + link + `"}`}); rec.Code != 204 {
		t.Fatalf("confirmar: %d", rec.Code)
	}
	tok, _ = a.entrar("joao.silva", "senha-do-joao")
	// o mesmo e-mail, já confirmado: nada muda nem sai e-mail
	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/auth/email", token: tok.Token, corpo: `{"email":"joao@alfa.com"}`}); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"emailConfirmado":true`) || len(a.emails()) != 0 {
		t.Fatalf("mesmo e-mail: %d %s", rec.Code, rec.Body.String())
	}
	// agora o "esqueci a senha" manda o link
	a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{"usuario":"joao.silva"}`})
	if r := a.emailCom(a.emails(), "redefinição"); r.Para != "joao@alfa.com" {
		t.Fatalf("redefinição para %q", r.Para)
	}
}

// Contas de antes do login por usuário: o "api logins" lista e grava (a parte do e-mail antes do @).
func TestLoginsDasContasAntigas(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	ctx := context.Background()
	antigo := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia"}`)
	a.relogio.Avancar(time.Minute) // a mais antiga fica com o login sem número
	outro := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia Souza","email":"bia@outra.com","senha":"senha-da-bia"}`)
	tirarLogin := func(id, login string) {
		if _, err := a.m.c.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{TableName: aws.String(a.m.tabela),
			Key: chaveDoUsuario(id), UpdateExpression: aws.String("REMOVE login")}); err != nil {
			t.Fatal(err)
		}
		if _, err := a.m.c.API.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(a.m.tabela),
			Key: chaveDoLogin(login)}); err != nil {
			t.Fatal(err)
		}
	}
	tirarLogin(antigo.ID, antigo.Usuario)
	tirarLogin(outro.ID, outro.Usuario)

	lista, err := LoginsPendentes(ctx, a.m.c)
	if err != nil {
		t.Fatal(err)
	}
	logins := map[string]string{}
	for _, l := range lista {
		logins[l.Email] = l.Login
	}
	if len(lista) != 2 || logins["bia@alfa.com"] != "bia" || logins["bia@outra.com"] != "bia2" {
		t.Fatalf("pendentes: %+v", lista)
	}
	if n, err := AplicarLogins(ctx, a.m.c, lista); err != nil || n != 2 {
		t.Fatalf("aplicar: %d %v", n, err)
	}
	a.entrar("bia", "senha-da-bia")
	a.entrar("bia2", "senha-da-bia")
	if de, err := LoginsPendentes(ctx, a.m.c); err != nil || len(de) != 0 {
		t.Fatalf("depois de aplicar: %+v %v", de, err)
	}
	// aplicar de novo não faz nada (conta que já tem login fica como está)
	if n, err := AplicarLogins(ctx, a.m.c, lista); err != nil || n != 0 {
		t.Fatalf("aplicar de novo: %d %v", n, err)
	}
}
