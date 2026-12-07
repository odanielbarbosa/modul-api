// Package efeito marca, no contexto da requisição, que algo já foi gravado. A idempotência usa isso para decidir
// o que fazer com uma requisição que deu erro: nada gravado = a mesma chave pode rodar de novo; algo gravado =
// rodar de novo duplicaria. Quem grava é a camada do DynamoDB (dynamo.Cliente), ninguém precisa lembrar.
package efeito

import (
	"context"
	"sync/atomic"
)

type chave struct{}

// Preparar põe o marcador no contexto da requisição.
func Preparar(ctx context.Context) context.Context {
	if _, ok := ctx.Value(chave{}).(*atomic.Bool); ok {
		return ctx
	}
	return context.WithValue(ctx, chave{}, new(atomic.Bool))
}

// Registrar marca que algo foi gravado.
func Registrar(ctx context.Context) {
	if b, ok := ctx.Value(chave{}).(*atomic.Bool); ok {
		b.Store(true)
	}
}

// Houve diz se algo foi gravado nesta requisição.
func Houve(ctx context.Context) bool {
	b, ok := ctx.Value(chave{}).(*atomic.Bool)
	return ok && b.Load()
}
