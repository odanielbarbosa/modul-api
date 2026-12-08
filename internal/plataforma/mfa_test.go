package plataforma

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Vetores do RFC 6238 (SHA-1, segredo "12345678901234567890"), nos 6 últimos dígitos.
func TestCodigoTOTPDoRFC(t *testing.T) {
	segredo := base32SemPreenchimento.EncodeToString([]byte("12345678901234567890"))
	for instante, esperado := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"} {
		c, err := codigoTOTP(segredo, passoTOTP(time.Unix(instante, 0)))
		if err != nil || c != esperado {
			t.Fatalf("T=%d: %q %v, esperado %q", instante, c, err, esperado)
		}
	}
	if _, ok := conferirTOTP(segredo, "287082", time.Unix(59+30, 0)); !ok {
		t.Fatal("um passo de atraso devia passar")
	}
	if _, ok := conferirTOTP(segredo, "287082", time.Unix(59+61, 0)); ok {
		t.Fatal("dois passos de atraso não devia passar")
	}
}

func (a *ambiente) loginDoOperador() (desafio, etapa string) {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/login", corpo: `{"email":"op@modul.com.br","senha":"senha-forte-1"}`})
	if rec.Code != 401 || codigo(a.t, rec) != "IDENTIDADE_ACESSO.MFA_NECESSARIO" || cookieDaSessao(rec) != nil ||
		strings.Contains(rec.Body.String(), `"token"`) {
		a.t.Fatalf("login do operador: %d %s", rec.Code, rec.Body.String())
	}
	return lerDesafioDaResposta(rec)
}

func (a *ambiente) mandarCodigo(desafio, cod string) *httptest.ResponseRecorder {
	return a.chamar(pedido{metodo: "POST", caminho: "/auth/mfa", corpo: `{"desafio":"` + desafio + `","codigo":"` + cod + `"}`})
}

func (a *ambiente) cadastrarMFA(desafio string) respostaDoCadastroDoMFA {
	a.t.Helper()
	cad := a.chamar(pedido{metodo: "POST", caminho: "/auth/mfa/cadastro", corpo: `{"desafio":"` + desafio + `"}`})
	var c respostaDoCadastroDoMFA
	_ = json.Unmarshal(cad.Body.Bytes(), &c)
	if cad.Code != 200 {
		a.t.Fatalf("cadastro: %d %s", cad.Code, cad.Body.String())
	}
	a.segredos["op@modul.com.br"] = c.Segredo
	return c
}

func TestMFADoOperadorCadastroCodigoERecuperacao(t *testing.T) {
	a := montar(t)
	a.setup()

	desafio, etapa := a.loginDoOperador()
	if etapa != etapaCadastro || desafio == "" {
		t.Fatalf("primeiro login: %q %q", desafio, etapa)
	}
	c := a.cadastrarMFA(desafio)
	if len(c.Segredo) != 32 || !strings.HasPrefix(c.QRCode, "data:image/png;base64,") ||
		!strings.HasPrefix(c.URI, "otpauth://totp/ModulAI:op@modul.com.br?") || !strings.Contains(c.URI, "secret="+c.Segredo) {
		t.Fatalf("cadastro: %+v", c)
	}
	// a tela pode recarregar: o mesmo desafio devolve o mesmo segredo
	if de := a.cadastrarMFA(desafio); de.Segredo != c.Segredo {
		t.Fatal("o segredo mudou no mesmo desafio")
	}

	if rec := a.mandarCodigo(desafio, "000000"); rec.Code != 401 || codigo(t, rec) != "IDENTIDADE_ACESSO.MFA_CODIGO_INVALIDO" {
		t.Fatalf("código errado: %d %s", rec.Code, rec.Body.String())
	}
	ok := a.mandarCodigo(desafio, a.codigoAgora("op@modul.com.br"))
	var r respostaDoMFA
	_ = json.Unmarshal(ok.Body.Bytes(), &r)
	if ok.Code != 200 || r.Token == "" || cookieDaSessao(ok) == nil || len(r.CodigosDeRecuperacao) != 10 ||
		len(r.CodigosDeRecuperacao[0]) != 11 {
		t.Fatalf("cadastro confirmado: %d %s", ok.Code, ok.Body.String())
	}
	if me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: r.Token}); me.Code != 200 {
		t.Fatalf("me: %d", me.Code)
	}
	// desafio gasto
	if rec := a.mandarCodigo(desafio, a.codigoAgora("op@modul.com.br")); codigo(t, rec) != "IDENTIDADE_ACESSO.MFA_DESAFIO_INVALIDO" {
		t.Fatalf("desafio reusado: %d %s", rec.Code, rec.Body.String())
	}

	// segundo login: só o código; o código do passo já usado não vale de novo
	desafio, etapa = a.loginDoOperador()
	if etapa != etapaCodigo {
		t.Fatalf("segundo login: %q", etapa)
	}
	if rec := a.mandarCodigo(desafio, a.codigoAgora("op@modul.com.br")); codigo(t, rec) != "IDENTIDADE_ACESSO.MFA_CODIGO_INVALIDO" {
		t.Fatalf("código repetido: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/mfa/cadastro", corpo: `{"desafio":"` + desafio + `"}`}); rec.Code != 422 {
		t.Fatalf("cadastro com MFA já cadastrado: %d %s", rec.Code, rec.Body.String())
	}
	a.relogio.Avancar(passoDoTOTP)
	if rec := a.mandarCodigo(desafio, a.codigoAgora("op@modul.com.br")); rec.Code != 200 {
		t.Fatalf("código novo: %d %s", rec.Code, rec.Body.String())
	}

	// código de recuperação: vale uma vez, com ou sem hífen e maiúsculas
	rec1 := strings.ToUpper(r.CodigosDeRecuperacao[3])
	desafio, _ = a.loginDoOperador()
	if rec := a.mandarCodigo(desafio, rec1); rec.Code != 200 || strings.Contains(rec.Body.String(), "codigosDeRecuperacao") {
		t.Fatalf("recuperação: %d %s", rec.Code, rec.Body.String())
	}
	desafio, _ = a.loginDoOperador()
	if rec := a.mandarCodigo(desafio, strings.ReplaceAll(r.CodigosDeRecuperacao[3], "-", "")); codigo(t, rec) != "IDENTIDADE_ACESSO.MFA_CODIGO_INVALIDO" {
		t.Fatalf("recuperação repetida: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMFADesafioMorreNaQuintaTentativaEVence(t *testing.T) {
	a := montar(t)
	a.setup()
	a.entrar("op@modul.com.br", "senha-forte-1") // cadastra

	desafio, _ := a.loginDoOperador()
	for i := 0; i < tentativasPorDesafio; i++ {
		if rec := a.mandarCodigo(desafio, "000000"); codigo(t, rec) != "IDENTIDADE_ACESSO.MFA_CODIGO_INVALIDO" {
			t.Fatalf("tentativa %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	a.relogio.Avancar(passoDoTOTP)
	if rec := a.mandarCodigo(desafio, a.codigoAgora("op@modul.com.br")); codigo(t, rec) != "IDENTIDADE_ACESSO.MFA_DESAFIO_INVALIDO" {
		t.Fatalf("depois de 5 erros: %d %s", rec.Code, rec.Body.String())
	}

	desafio, _ = a.loginDoOperador()
	a.relogio.Avancar(validadeDoDesafio)
	if rec := a.mandarCodigo(desafio, a.codigoAgora("op@modul.com.br")); codigo(t, rec) != "IDENTIDADE_ACESSO.MFA_DESAFIO_INVALIDO" {
		t.Fatalf("desafio vencido: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.mandarCodigo("inventado", "123456"); rec.Code != 401 || codigo(t, rec) != "IDENTIDADE_ACESSO.MFA_DESAFIO_INVALIDO" {
		t.Fatalf("desafio inventado: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMFAResetadoVoltaAoCadastroEMembroNaoPassa(t *testing.T) {
	a := montar(t)
	a.setup()
	a.entrar("op@modul.com.br", "senha-forte-1")
	antigo := a.segredos["op@modul.com.br"]

	if err := ResetarMFA(context.Background(), a.m.c, "OP@modul.com.br"); err != nil {
		t.Fatal(err)
	}
	if _, etapa := a.loginDoOperador(); etapa != etapaCadastro {
		t.Fatalf("depois do reset: %q", etapa)
	}
	a.entrar("op@modul.com.br", "senha-forte-1")
	if a.segredos["op@modul.com.br"] == antigo {
		t.Fatal("o segredo devia ser novo")
	}
	// pelo Google, o operador também passa pelo MFA
	g := a.chamar(pedido{metodo: "POST", caminho: "/auth/google", corpo: `{"credencial":"` + a.credencialGoogle("op@modul.com.br", "Op") + `"}`})
	if g.Code != 401 || codigo(t, g) != "IDENTIDADE_ACESSO.MFA_NECESSARIO" || cookieDaSessao(g) != nil {
		t.Fatalf("google do operador: %d %s", g.Code, g.Body.String())
	}
	if err := ResetarMFA(context.Background(), a.m.c, "ninguem@modul.com.br"); err == nil {
		t.Fatal("reset de e-mail desconhecido devia falhar")
	}
}

// O segredo gravado é cifrado: não aparece em claro no item.
func TestMFASegredoCifrado(t *testing.T) {
	a := montar(t)
	a.setup()
	a.entrar("op@modul.com.br", "senha-forte-1")
	u, _, err := a.m.usuarios.buscarPorEmail(context.Background(), "op@modul.com.br")
	if err != nil {
		t.Fatal(err)
	}
	g, tem, err := a.m.lerMFA(context.Background(), u.ID)
	if err != nil || !tem || g.Segredo == a.segredos["op@modul.com.br"] || len(g.Codigos) != 10 {
		t.Fatalf("MFA gravado: %+v %v %v", g, tem, err)
	}
	claro, err := a.m.decifrar(g.Segredo, u.ID)
	if err != nil || claro != a.segredos["op@modul.com.br"] {
		t.Fatalf("decifrar: %v", err)
	}
	if _, err := a.m.decifrar(g.Segredo, "outro-usuario"); err == nil {
		t.Fatal("o segredo não devia abrir com outro usuário")
	}
}
