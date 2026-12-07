package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

type conferenciaFixa Situacao

func (c conferenciaFixa) Conferir(context.Context, Usuario) (Situacao, error) {
	return Situacao(c), nil
}

func chamar(t *testing.T, h http.Handler, token string) (*httptest.ResponseRecorder, erros.Problema) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/coisa", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var p erros.Problema
	if rec.Code >= 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatalf("resposta de erro sem ProblemDetail: %s", rec.Body.String())
		}
	}
	return rec, p
}

func ok() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, _ := UsuarioDoContexto(r.Context())
		e, temEmpresa := tenant.DoContexto(r.Context())
		_ = web.JSON(w, http.StatusOK, map[string]any{"usuario": u.ID, "empresa": e.String(), "temEmpresa": temEmpresa})
	})
}

func TestExigirComCadaMotivo(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	membro, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), EmpresaID: uuid.New()})
	provisoria, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), EmpresaID: uuid.New(), SenhaProvisoria: true})

	casos := []struct {
		nome     string
		situacao Situacao
		token    string
		status   int
		codigo   string
		wwwAuth  bool
	}{
		{"sem token", Vigente, "", 401, "COMUM.NAO_AUTENTICADO", true},
		{"token inválido", Vigente, "x.y.z", 401, "COMUM.NAO_AUTENTICADO", true},
		{"desatualizado", Desatualizado, membro.Token, 401, "COMUM.NAO_AUTENTICADO", true},
		{"usuário inativo", UsuarioInativo, membro.Token, 401, "COMUM.USUARIO_INATIVO", true},
		{"empresa inativa", EmpresaInativa, membro.Token, 401, "COMUM.EMPRESA_INATIVA", true},
		{"senha provisória", Vigente, provisoria.Token, 403, "COMUM.TROCA_DE_SENHA_OBRIGATORIA", false},
		{"vigente", Vigente, membro.Token, 200, "", false},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			h := Autenticar(e, conferenciaFixa(c.situacao), nil)(Exigir(ok()))
			rec, p := chamar(t, h, c.token)
			if rec.Code != c.status || p.Codigo != c.codigo {
				t.Fatalf("status %d código %q; esperado %d %q", rec.Code, p.Codigo, c.status, c.codigo)
			}
			if got := rec.Header().Get("WWW-Authenticate") == "Bearer"; got != c.wwwAuth {
				t.Errorf("WWW-Authenticate = %q", rec.Header().Get("WWW-Authenticate"))
			}
		})
	}
}

func TestSenhaProvisoriaNaRotaDeTrocarSenha(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	provisoria, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), EmpresaID: uuid.New(), SenhaProvisoria: true})
	h := Autenticar(e, conferenciaFixa(Vigente), func(*http.Request) bool { return true })(Exigir(ok()))
	if rec, _ := chamar(t, h, provisoria.Token); rec.Code != 200 {
		t.Fatalf("rota de trocar a senha recusou: %d", rec.Code)
	}
}

func TestRotaPublicaSegueSemToken(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	h := Autenticar(e, RecusaTudo{}, nil)(ok())
	if rec, _ := chamar(t, h, "lixo"); rec.Code != 200 {
		t.Fatalf("rota pública recusou: %d", rec.Code)
	}
}

func TestRecusaTudoRecusaQualquerToken(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	membro, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), EmpresaID: uuid.New()})
	h := Autenticar(e, RecusaTudo{}, nil)(Exigir(ok()))
	if rec, _ := chamar(t, h, membro.Token); rec.Code != 401 {
		t.Fatalf("RecusaTudo deixou passar: %d", rec.Code)
	}
}

func TestEmpresaVaiParaOContexto(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	empresa := uuid.New()
	membro, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), EmpresaID: empresa})
	h := Autenticar(e, conferenciaFixa(Vigente), nil)(ExigirEmpresa(ok()))
	rec, _ := chamar(t, h, membro.Token)
	var corpo map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &corpo)
	if rec.Code != 200 || corpo["empresa"] != empresa.String() {
		t.Fatalf("empresa não chegou: %d %v", rec.Code, corpo)
	}
}

func TestOperadorEmRotaDeEmpresa(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	operador, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New()})
	h := Autenticar(e, conferenciaFixa(Vigente), nil)(ExigirEmpresa(ok()))
	rec, p := chamar(t, h, operador.Token)
	if rec.Code != 403 || p.Codigo != "COMUM.OPERADOR_SEM_EMPRESA" {
		t.Fatalf("status %d código %q", rec.Code, p.Codigo)
	}
}

func TestExigirAcesso(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	com, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), EmpresaID: uuid.New(), Acessos: []string{"USUARIOS_EDITAR"}})
	sem, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), EmpresaID: uuid.New()})
	h := Autenticar(e, conferenciaFixa(Vigente), nil)(ExigirAcesso("USUARIOS_EDITAR")(ok()))
	if rec, _ := chamar(t, h, com.Token); rec.Code != 200 {
		t.Errorf("com o acesso: %d", rec.Code)
	}
	if rec, p := chamar(t, h, sem.Token); rec.Code != 403 || p.Codigo != "COMUM.ACESSO_NEGADO" {
		t.Errorf("sem o acesso: %d %q", rec.Code, p.Codigo)
	}
	if rec, _ := chamar(t, h, ""); rec.Code != 401 {
		t.Errorf("sem token: %d", rec.Code)
	}
}
