// Package logs configura o log estruturado (slog) e carrega, pelo contexto, os campos de cada requisição
// (requestId, empresaId, usuarioId): toda linha de log de uma requisição sai com eles, sem ninguém repassar.
package logs

import (
	"context"
	"io"
	"log/slog"
	"sync"
)

// Nomes dos campos, os mesmos do backend em Java.
const (
	RequestID = "requestId"
	EmpresaID = "empresaId"
	UsuarioID = "usuarioId"
)

// Novo cria o logger: JSON em prod, texto em dev.
func Novo(saida io.Writer, dev bool, versao string) *slog.Logger {
	opcoes := &slog.HandlerOptions{Level: slog.LevelInfo}
	var base slog.Handler
	if dev {
		opcoes.Level = slog.LevelDebug
		base = slog.NewTextHandler(saida, opcoes)
	} else {
		base = slog.NewJSONHandler(saida, opcoes)
	}
	return slog.New(&comCampos{Handler: base}).With("versao", versao)
}

type chaveDosCampos struct{}

// campos é mutável de propósito: o middleware do request id cria, e o de autenticação, que roda depois, completa.
type campos struct {
	mu    sync.Mutex
	attrs []slog.Attr
}

// ComCampos prepara o contexto da requisição para receber campos de log.
func ComCampos(ctx context.Context) context.Context {
	if _, ok := ctx.Value(chaveDosCampos{}).(*campos); ok {
		return ctx
	}
	return context.WithValue(ctx, chaveDosCampos{}, &campos{})
}

// Adicionar põe um campo em todas as linhas de log seguintes desta requisição.
func Adicionar(ctx context.Context, chave, valor string) {
	c, ok := ctx.Value(chaveDosCampos{}).(*campos)
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, a := range c.attrs {
		if a.Key == chave {
			c.attrs[i] = slog.String(chave, valor)
			return
		}
	}
	c.attrs = append(c.attrs, slog.String(chave, valor))
}

// Campo devolve um campo já adicionado.
func Campo(ctx context.Context, chave string) string {
	c, ok := ctx.Value(chaveDosCampos{}).(*campos)
	if !ok {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, a := range c.attrs {
		if a.Key == chave {
			return a.Value.String()
		}
	}
	return ""
}

type comCampos struct {
	slog.Handler
}

func (h *comCampos) Handle(ctx context.Context, r slog.Record) error {
	if c, ok := ctx.Value(chaveDosCampos{}).(*campos); ok {
		c.mu.Lock()
		r.AddAttrs(c.attrs...)
		c.mu.Unlock()
	}
	return h.Handler.Handle(ctx, r)
}

func (h *comCampos) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &comCampos{Handler: h.Handler.WithAttrs(attrs)}
}

func (h *comCampos) WithGroup(nome string) slog.Handler {
	return &comCampos{Handler: h.Handler.WithGroup(nome)}
}
