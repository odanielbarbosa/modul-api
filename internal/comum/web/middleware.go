package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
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

// infoDaRequisicao guarda o que o log de acesso precisa saber no fim: o padrão da rota (preenchido pelo roteador).
type infoDaRequisicao struct {
	padrao string
}

type chaveDaInfo struct{}

func info(ctx context.Context) *infoDaRequisicao {
	i, _ := ctx.Value(chaveDaInfo{}).(*infoDaRequisicao)
	return i
}

// Padrao devolve o padrão da rota atendida (ex.: "GET /usuarios/{id}"), sem valores.
func Padrao(ctx context.Context) string {
	if i := info(ctx); i != nil {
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

// Medida é uma requisição concluída, para métricas.
type Medida struct {
	Metodo  string
	Rota    string
	Status  int
	Duracao time.Duration
}

// LogDeAcesso escreve uma linha por requisição (método, padrão da rota, status, duração) e repassa a medida.
func LogDeAcesso(medir func(Medida)) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			inicio := time.Now()
			gravador := &Gravador{ResponseWriter: w}
			next.ServeHTTP(gravador, r)
			m := Medida{Metodo: r.Method, Rota: Padrao(r.Context()), Status: gravador.StatusFinal(), Duracao: time.Since(inicio)}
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
				slog.ErrorContext(r.Context(), "pânico na requisição", "valor", v, "pilha", string(debug.Stack()))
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

// Gravador guarda o status escrito, para o log e para a idempotência.
type Gravador struct {
	http.ResponseWriter
	status int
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
