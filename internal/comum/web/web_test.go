package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/smithy-go"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

func problema(t *testing.T, rec *httptest.ResponseRecorder) erros.Problema {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q", ct)
	}
	var p erros.Problema
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func servir(h http.Handler, metodo, caminho, corpo string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	rec := httptest.NewRecorder()
	Encadear(h, RequestID, Recuperar).ServeHTTP(rec, req)
	return rec
}

func TestRoteador404E405EmProblemDetail(t *testing.T) {
	rt := NovoRoteador()
	rt.HandleFunc("GET /coisas/{id}", func(w http.ResponseWriter, r *http.Request) error {
		return JSON(w, 200, map[string]string{"id": r.PathValue("id")})
	})
	rt.HandleFunc("PUT /coisas/{id}", func(http.ResponseWriter, *http.Request) error { return nil })

	if rec := servir(rt, "GET", "/coisas/1", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"1"`) {
		t.Fatalf("rota existente: %d %s", rec.Code, rec.Body.String())
	}
	rec := servir(rt, "GET", "/nada", "")
	if p := problema(t, rec); rec.Code != 404 || p.Codigo != "COMUM.NAO_ENCONTRADO" || p.Instance != "/nada" || p.Type != "about:blank" {
		t.Fatalf("404: %d %+v", rec.Code, p)
	}
	rec = servir(rt, "DELETE", "/coisas/1", "")
	p := problema(t, rec)
	if rec.Code != 405 || p.Codigo != "COMUM.METODO_NAO_PERMITIDO" || !strings.Contains(rec.Header().Get("Allow"), "PUT") {
		t.Fatalf("405: %d %+v Allow=%q", rec.Code, p, rec.Header().Get("Allow"))
	}
}

func TestPadraoDaRotaParaOLog(t *testing.T) {
	rt := NovoRoteador()
	var visto string
	rt.HandleFunc("GET /usuarios/{id}", func(_ http.ResponseWriter, r *http.Request) error {
		visto = Padrao(r.Context())
		return nil
	})
	var medida Medida
	h := Encadear(rt, RequestID, LogDeAcesso(func(m Medida) { medida = m }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/usuarios/123", nil))
	if visto != "GET /usuarios/{id}" || medida.Rota != "GET /usuarios/{id}" || medida.Status != 200 {
		t.Fatalf("padrão %q, medida %+v", visto, medida)
	}
}

func TestRequestID(t *testing.T) {
	h := Encadear(http.NotFoundHandler(), RequestID)
	casos := map[string]bool{"abc-123_X.y": true, "com espaço": false, strings.Repeat("a", 65): false, "": false}
	for enviado, mantem := range casos {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set(HeaderRequestID, enviado)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		devolvido := rec.Header().Get(HeaderRequestID)
		if (devolvido == enviado) != mantem || devolvido == "" {
			t.Errorf("enviado %q, devolvido %q", enviado, devolvido)
		}
	}
}

func TestPanicoVira500(t *testing.T) {
	rec := servir(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }), "GET", "/x", "")
	if p := problema(t, rec); rec.Code != 500 || p.Codigo != "COMUM.ERRO_INTERNO" || strings.Contains(rec.Body.String(), "boom") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

type pedido struct {
	Nome  string `json:"nome" validate:"required,max=5"`
	Email string `json:"email" validate:"omitempty,email"`
	Itens []item `json:"itens" validate:"dive"`
}

type item struct {
	Quantidade int `json:"quantidade" validate:"gt=0"`
}

func TestLerJSONEValidar(t *testing.T) {
	h := Handler(func(w http.ResponseWriter, r *http.Request) error {
		var p pedido
		if err := LerJSON(r, &p); err != nil {
			return err
		}
		return JSON(w, 200, p)
	})
	if rec := servir(h, "POST", "/p", `{"nome":"Ana","desconhecido":1}`); rec.Code != 200 {
		t.Fatalf("campo desconhecido deveria ser ignorado: %d %s", rec.Code, rec.Body.String())
	}
	rec := servir(h, "POST", "/p", `{"nome":"","email":"x","itens":[{"quantidade":0}]}`)
	p := problema(t, rec)
	if rec.Code != 400 || p.Codigo != "COMUM.DADOS_INVALIDOS" || len(p.Campos) != 3 {
		t.Fatalf("%d %+v", rec.Code, p)
	}
	campos := map[string]string{}
	for _, c := range p.Campos {
		campos[c.Campo] = c.Mensagem
	}
	if campos["nome"] != "não deve estar em branco" || campos["itens[0].quantidade"] == "" || campos["email"] == "" {
		t.Errorf("campos: %v", campos)
	}
	rec = servir(h, "POST", "/p", `{nome`)
	if p := problema(t, rec); rec.Code != 400 || p.Codigo != "COMUM.REQUISICAO_INVALIDA" {
		t.Fatalf("JSON quebrado: %d %+v", rec.Code, p)
	}
}

func TestResponderPorTipoDeErro(t *testing.T) {
	casos := []struct {
		err    error
		status int
		codigo string
	}{
		{erros.Novo(erros.RegraDeNegocio, "X.PAGO", "Já pago."), 422, "X.PAGO"},
		{fmt.Errorf("embrulhado: %w", erros.VersaoDesatualizada), 409, "COMUM.CONFLITO_DE_VERSAO"},
		{&smithy.GenericAPIError{Code: "ThrottlingException"}, 503, "COMUM.INDISPONIVEL_TEMPORARIAMENTE"},
		{&erros.Erro{Tipo: erros.MuitasTentativas, Codigo: "COMUM.MUITAS_TENTATIVAS", TentarDeNovoEm: 30}, 429, "COMUM.MUITAS_TENTATIVAS"},
		{errors.New("segredo interno"), 500, "COMUM.ERRO_INTERNO"},
	}
	for _, c := range casos {
		rec := servir(Handler(func(http.ResponseWriter, *http.Request) error { return c.err }), "GET", "/e", "")
		p := problema(t, rec)
		if rec.Code != c.status || p.Codigo != c.codigo || strings.Contains(rec.Body.String(), "segredo interno") {
			t.Errorf("%v: %d %+v", c.err, rec.Code, p)
		}
		if c.status == 503 && (rec.Header().Get("Retry-After") != "5" || p.Motivo != "BANCO_INDISPONIVEL") {
			t.Errorf("503 sem Retry-After ou motivo: %v %+v", rec.Header(), p)
		}
		if c.status == 429 && rec.Header().Get("Retry-After") != "30" {
			t.Errorf("429 sem Retry-After")
		}
	}
}

func TestClienteQueDesisteNaoViraErroInterno(t *testing.T) {
	ctx, cancelar := context.WithCancel(context.Background())
	cancelar()
	req := httptest.NewRequest("GET", "/e", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	Responder(rec, req, fmt.Errorf("operation error DynamoDB: Query, canceled: %w", context.Canceled))
	if rec.Code != StatusCanceladoPeloCliente || problema(t, rec).Codigo != "COMUM.CANCELADO_PELO_CLIENTE" {
		t.Fatalf("cancelado pelo cliente: %d %s", rec.Code, rec.Body.String())
	}

	// Sem o contexto da requisição cancelado (ex.: um cancelamento interno), continua 500.
	rec = servir(Handler(func(http.ResponseWriter, *http.Request) error { return context.Canceled }), "GET", "/e", "")
	if rec.Code != 500 {
		t.Fatalf("cancelamento interno: %d", rec.Code)
	}
}

func TestCORS(t *testing.T) {
	h := Encadear(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }),
		CORS([]string{"http://localhost:4200"}))
	req := httptest.NewRequest("OPTIONS", "/x", nil)
	req.Header.Set("Origin", "http://localhost:4200")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 204 || rec.Header().Get("Access-Control-Allow-Origin") != "http://localhost:4200" {
		t.Fatalf("preflight: %d %v", rec.Code, rec.Header())
	}
	req = httptest.NewRequest("GET", "/x", nil)
	req.Header.Set("Origin", "https://outro.site")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("liberou origem desconhecida")
	}
}
