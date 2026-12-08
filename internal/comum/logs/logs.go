// Package logs configura o log estruturado (slog) e carrega, pelo contexto, os campos de cada requisição
// (requestId, empresaId, usuarioId): toda linha de log de uma requisição sai com eles, sem ninguém repassar.
package logs

import (
	"context"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Nomes dos campos, os mesmos do backend em Java.
const (
	RequestID = "requestId"
	EmpresaID = "empresaId"
	UsuarioID = "usuarioId"
	// Modulo é o código do módulo dono da rota (catalogo.ModuloDoCaminho).
	Modulo = "modulo"
)

// Linha é uma linha de log copiada para o Console de Operação (INFO ou acima): a mensagem, os atributos dela e os
// campos da requisição.
type Linha struct {
	Instante  time.Time
	Nivel     slog.Level
	Logger    string
	Mensagem  string
	Atributos []slog.Attr
	RequestID string
	EmpresaID string
	UsuarioID string
	Modulo    string
}

var copia atomic.Pointer[func(Linha)]

// Copiar manda cada linha de log INFO ou acima também para destino (o Console de Operação), além da saída. O destino
// roda na goroutine de quem logou: só enfileira, nunca bloqueia nem loga. nil desliga.
func Copiar(destino func(Linha)) {
	if destino == nil {
		copia.Store(nil)
		return
	}
	copia.Store(&destino)
}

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
	destino := copia.Load()
	var linha Linha
	if destino != nil && r.Level >= slog.LevelInfo {
		linha = Linha{Instante: r.Time, Nivel: r.Level, Logger: logger(r.PC), Mensagem: r.Message}
		r.Attrs(func(a slog.Attr) bool {
			linha.Atributos = append(linha.Atributos, a)
			return true
		})
	}
	if c, ok := ctx.Value(chaveDosCampos{}).(*campos); ok {
		c.mu.Lock()
		r.AddAttrs(c.attrs...)
		if destino != nil {
			for _, a := range c.attrs {
				switch a.Key {
				case RequestID:
					linha.RequestID = a.Value.String()
				case EmpresaID:
					linha.EmpresaID = a.Value.String()
				case UsuarioID:
					linha.UsuarioID = a.Value.String()
				case Modulo:
					linha.Modulo = a.Value.String()
				}
			}
		}
		c.mu.Unlock()
	}
	if destino != nil && r.Level >= slog.LevelInfo {
		(*destino)(linha)
	}
	return h.Handler.Handle(ctx, r)
}

// logger é o nome do pacote e da função que logou (o "logger" do Java), sem o caminho do módulo Go.
func logger(pc uintptr) string {
	if pc == 0 {
		return ""
	}
	frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()
	nome := frame.Function
	if i := strings.LastIndex(nome, "/"); i >= 0 {
		nome = nome[i+1:]
	}
	return nome
}

func (h *comCampos) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &comCampos{Handler: h.Handler.WithAttrs(attrs)}
}

func (h *comCampos) WithGroup(nome string) slog.Handler {
	return &comCampos{Handler: h.Handler.WithGroup(nome)}
}
