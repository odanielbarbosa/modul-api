package app_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// moduloDeTeste tem uma rota protegida, para conferir a cadeia inteira.
type moduloDeTeste struct{}

func (moduloDeTeste) Tabelas() []dynamo.DefinicaoDeTabela { return nil }

func (moduloDeTeste) Rotas(rt *web.Roteador) {
	rt.Handle("GET /protegida", auth.Exigir(web.Handler(func(w http.ResponseWriter, _ *http.Request) error {
		return web.JSON(w, 200, map[string]string{"ok": "sim"})
	})))
}

func montar(t *testing.T) (app.Deps, http.Handler, string) {
	t.Helper()
	c := dynamotest.Cliente(t, app.Tabelas(moduloDeTeste{})...)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	emissor, err := auth.NovoEmissor(strings.Repeat("k", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	membro, _ := emissor.Emitir(auth.DadosDoToken{UsuarioID: uuid.New(), EmpresaID: uuid.New()})
	d := app.NovasDeps(c, r, emissor)
	return d, app.Handler(d, app.Opcoes{}, moduloDeTeste{}), membro.Token
}

func TestCadeiaPublica(t *testing.T) {
	_, h, token := montar(t)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/nao-existe", nil))
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != 404 || p.Codigo != "COMUM.NAO_ENCONTRADO" || rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("404: %d %s", rec.Code, rec.Body.String())
	}

	// Sem a conferência do módulo plataforma, nenhum token vale (seguro por padrão).
	req := httptest.NewRequest("GET", "/protegida", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("token aceito sem conferência: %d", rec.Code)
	}
}

func TestGestao(t *testing.T) {
	d, h, _ := montar(t)
	// uma requisição para aparecer nas métricas
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/protegida", nil))

	g := app.HandlerDeGestao(d)
	for caminho, esperado := range map[string]string{"/saude": `"UP"`, "/saude/pronto": `"UP"`, "/metrics": "modul_http_requisicoes_segundos"} {
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, httptest.NewRequest("GET", caminho, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), esperado) {
			t.Errorf("%s: %d %.200s", caminho, rec.Code, rec.Body.String())
		}
	}
}

// As sondas do Java também na API pública, sem token (o Caddy expõe como /api/livez e /api/readyz).
func TestSondasNaApiPublica(t *testing.T) {
	_, h, _ := montar(t)
	for _, caminho := range []string{"/livez", "/readyz"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", caminho, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"UP"`) {
			t.Errorf("%s: %d %.200s", caminho, rec.Code, rec.Body.String())
		}
	}
}
