package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/efeito"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
)

// HeaderRequestID devolve ao cliente o id da requisição, que ele informa ao suporte.
const HeaderRequestID = "X-Request-Id"

var idSeguro = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Middleware embrulha um handler.
type Middleware func(http.Handler) http.Handler

// Encadear aplica os middlewares na ordem dada: o primeiro é o mais de fora.
func Encadear(h http.Handler, ms ...Middleware) http.Handler {
	for i := len(ms) - 1; i >= 0; i-- {
		h = ms[i](h)
	}
	return h
}

// infoDaRequisicao guarda o que o log de acesso precisa saber no fim: o padrão da rota (preenchido pelo roteador), o
// erro inesperado (500) e as anotações dos handlers (ex.: o e-mail de um login falho, para o Console de Operação).
type infoDaRequisicao struct {
	mu        sync.Mutex
	padrao    string
	erro      *ErroInterno
	anotacoes map[string]string
}

// ErroInterno é o erro inesperado que virou 500: tipo, mensagem e a pilha onde foi tratado.
type ErroInterno struct {
	Tipo     string
	Mensagem string
	Pilha    string
}

// AnotacaoObraCriada diz que a requisição criou uma obra (centro de custo do tipo OBRA).
const AnotacaoObraCriada = "obra_criada"

// Anotar guarda um valor da requisição para quem observa o fim dela (Medida.Anotacoes). Sem efeito fora de uma
// requisição.
func Anotar(ctx context.Context, chave, valor string) {
	i := info(ctx)
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.anotacoes == nil {
		i.anotacoes = map[string]string{}
	}
	i.anotacoes[chave] = valor
}

// anotarErro guarda o erro inesperado da requisição (o primeiro).
func anotarErro(ctx context.Context, e ErroInterno) {
	if i := info(ctx); i != nil {
		i.mu.Lock()
		defer i.mu.Unlock()
		if i.erro == nil {
			i.erro = &e
		}
	}
}

type chaveDaInfo struct{}

func info(ctx context.Context) *infoDaRequisicao {
	i, _ := ctx.Value(chaveDaInfo{}).(*infoDaRequisicao)
	return i
}

// Padrao devolve o padrão da rota atendida (ex.: "GET /usuarios/{id}"), sem valores.
func Padrao(ctx context.Context) string {
	if i := info(ctx); i != nil {
		i.mu.Lock()
		defer i.mu.Unlock()
		return i.padrao
	}
	return ""
}

// RequestID usa o X-Request-Id do proxy (se for um id seguro) ou cria um, devolve no mesmo header e o põe nos logs.
// Também prepara o contexto para os outros middlewares (campos de log, efeito, padrão da rota).
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get(HeaderRequestID)
		if !idSeguro.MatchString(id) {
			id = uuid.NewString()
		}
		w.Header().Set(HeaderRequestID, id)
		ctx := logs.ComCampos(r.Context())
		logs.Adicionar(ctx, logs.RequestID, id)
		ctx = efeito.Preparar(ctx)
		ctx = context.WithValue(ctx, chaveDaInfo{}, &infoDaRequisicao{})
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// Medida é uma requisição concluída, para métricas e para o Console de Operação.
type Medida struct {
	Metodo  string
	Rota    string
	Status  int
	Duracao time.Duration
	// Caminho sem a query string, como veio.
	Caminho   string
	IP        string
	RequestID string
	EmpresaID string
	UsuarioID string
	// Codigo do ProblemDetail da resposta de erro (vazio sem erro ou sem código).
	Codigo string
	// Erro inesperado (500), nil no resto.
	Erro *ErroInterno
	// Anotacoes dos handlers (Anotar).
	Anotacoes map[string]string
}

// LogDeAcesso escreve uma linha por requisição (método, padrão da rota, status, duração) e repassa a medida.
func LogDeAcesso(medir func(Medida)) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inicio := time.Now()
			gravador := &Gravador{ResponseWriter: w, capturar: true}
			next.ServeHTTP(gravador, r)
			ctx := r.Context()
			m := Medida{Metodo: r.Method, Rota: Padrao(ctx), Status: gravador.StatusFinal(), Duracao: time.Since(inicio),
				Caminho: r.URL.Path, IP: IPDoCliente(r), RequestID: logs.Campo(ctx, logs.RequestID),
				EmpresaID: logs.Campo(ctx, logs.EmpresaID), UsuarioID: logs.Campo(ctx, logs.UsuarioID),
				Codigo: gravador.codigoDoProblema()}
			if i := info(ctx); i != nil {
				i.mu.Lock()
				m.Erro = i.erro
				if len(i.anotacoes) > 0 {
					m.Anotacoes = maps.Clone(i.anotacoes)
				}
				i.mu.Unlock()
			}
			if m.Rota == "" {
				m.Rota = "(sem rota)"
			}
			slog.InfoContext(r.Context(), "acesso", "metodo", m.Metodo, "rota", m.Rota, "status", m.Status,
				"duracaoMs", m.Duracao.Milliseconds())
			if medir != nil {
				medir(m)
			}
		})
	}
}

// Recuperar transforma um pânico em 500 COMUM.ERRO_INTERNO, com a pilha no log.
func Recuperar(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(v)
				}
				pilha := string(debug.Stack())
				slog.ErrorContext(r.Context(), "pânico na requisição", "valor", v, "pilha", pilha)
				anotarErro(r.Context(), ErroInterno{Tipo: "panic", Mensagem: fmt.Sprint(v), Pilha: pilha})
				Problema(w, erros.PorStatus(http.StatusInternalServerError, "Erro interno",
					"Erro inesperado. Se persistir, informe ao suporte o código da requisição (X-Request-Id).", r.URL.Path))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// TempoLimite corta a requisição que passa do tempo: o contexto vence e o banco devolve falha temporária (503).
func TempoLimite(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx, cancelar := context.WithTimeout(r.Context(), d)
			defer cancelar()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// CORS libera as origens configuradas (vazio = sem CORS; em produção o front e a API têm a mesma origem).
func CORS(origens []string) Middleware {
	return func(next http.Handler) http.Handler {
		if len(origens) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origem := r.Header.Get("Origin")
			if origem != "" && slices.Contains(origens, origem) {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", origem)
				h.Set("Access-Control-Allow-Credentials", "true")
				h.Add("Vary", "Origin")
				h.Set("Access-Control-Expose-Headers", strings.Join([]string{HeaderRequestID, "Retry-After",
					"Location", "Idempotent-Replayed"}, ", "))
				if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
					h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
					h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Origin, X-Requested-With, Idempotency-Key, X-Request-Id")
					h.Set("Access-Control-Max-Age", "3600")
					w.WriteHeader(http.StatusNoContent)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Gravador guarda o status escrito, para o log e para a idempotência. No log de acesso, guarda também o começo do
// corpo de uma resposta de erro (ProblemDetail), para saber o código.
type Gravador struct {
	http.ResponseWriter
	status   int
	capturar bool
	problema []byte
}

// maximoDoProblema é quanto do corpo de erro o log de acesso guarda para achar o código.
const maximoDoProblema = 4096

// codigoDoProblema lê o "codigo" do ProblemDetail escrito (vazio se não houve).
func (g *Gravador) codigoDoProblema() string {
	if len(g.problema) == 0 {
		return ""
	}
	var p struct {
		Codigo string `json:"codigo"`
	}
	_ = json.Unmarshal(g.problema, &p)
	return p.Codigo
}

// WriteHeader guarda o status.
func (g *Gravador) WriteHeader(status int) {
	if g.status == 0 {
		g.status = status
	}
	g.ResponseWriter.WriteHeader(status)
}

func (g *Gravador) Write(b []byte) (int, error) {
	if g.status == 0 {
		g.status = http.StatusOK
	}
	if g.capturar && g.status >= 400 && len(g.problema) < maximoDoProblema &&
		strings.Contains(g.Header().Get("Content-Type"), "problem+json") {
		g.problema = append(g.problema, b[:min(len(b), maximoDoProblema-len(g.problema))]...)
	}
	return g.ResponseWriter.Write(b)
}

// StatusFinal devolve o status escrito (200 se ninguém escreveu nada).
func (g *Gravador) StatusFinal() int {
	if g.status == 0 {
		return http.StatusOK
	}
	return g.status
}

// Unwrap expõe o writer original (http.ResponseController).
func (g *Gravador) Unwrap() http.ResponseWriter { return g.ResponseWriter }
