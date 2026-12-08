package web

import (
	"net/http"
	"strings"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
)

// Roteador é o http.ServeMux com duas diferenças: guarda o padrão da rota atendida (para o log e as métricas) e
// responde 404 e 405 no formato ProblemDetail, como o Java.
type Roteador struct {
	mux *http.ServeMux
}

// NovoRoteador cria o roteador.
func NovoRoteador() *Roteador { return &Roteador{mux: http.NewServeMux()} }

// Handle registra uma rota no padrão do ServeMux (ex.: "GET /usuarios/{id}").
func (rt *Roteador) Handle(padrao string, h http.Handler) { rt.mux.Handle(padrao, h) }

// HandleFunc registra uma rota que pode devolver erro.
func (rt *Roteador) HandleFunc(padrao string, h Handler) { rt.mux.Handle(padrao, h) }

func (rt *Roteador) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h, padrao := rt.mux.Handler(r)
	if padrao == "" {
		rt.semRota(h, w, r)
		return
	}
	if i := info(r.Context()); i != nil {
		i.mu.Lock()
		i.padrao = padrao
		i.mu.Unlock()
	}
	if modulo := catalogo.ModuloDoCaminho(r.URL.Path); modulo != "" {
		logs.Adicionar(r.Context(), logs.Modulo, modulo)
	}
	rt.mux.ServeHTTP(w, r)
}

// semRota descobre se é 404 ou 405 (com o Allow certo) e responde em ProblemDetail.
func (rt *Roteador) semRota(h http.Handler, w http.ResponseWriter, r *http.Request) {
	sonda := &sondaDeStatus{cabecalho: http.Header{}}
	h.ServeHTTP(sonda, r)
	status := sonda.status
	if status == 0 {
		status = http.StatusNotFound
	}
	if permitidos := sonda.cabecalho.Get("Allow"); permitidos != "" {
		w.Header().Set("Allow", permitidos)
	}
	detalhe := "Recurso não encontrado."
	if status == http.StatusMethodNotAllowed {
		detalhe = "Método " + r.Method + " não permitido. Use: " + strings.ReplaceAll(w.Header().Get("Allow"), ",", ", ") + "."
	}
	Problema(w, erros.PorStatus(status, "", detalhe, r.URL.Path))
}

// sondaDeStatus é um ResponseWriter que só anota o status e os headers do handler interno do ServeMux.
type sondaDeStatus struct {
	cabecalho http.Header
	status    int
}

func (s *sondaDeStatus) Header() http.Header         { return s.cabecalho }
func (s *sondaDeStatus) Write(b []byte) (int, error) { return len(b), nil }
func (s *sondaDeStatus) WriteHeader(status int) {
	if s.status == 0 {
		s.status = status
	}
}
