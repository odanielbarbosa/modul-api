package trava_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/trava"
)

func TestUmaCopiaPorVez(t *testing.T) {
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	copiaA, copiaB := trava.Novas(c, r), trava.Novas(c, r)
	ctx := context.Background()

	if ok, err := copiaA.Pegar(ctx, "aviso", time.Minute); !ok || err != nil {
		t.Fatalf("A não pegou: %v %v", ok, err)
	}
	if ok, err := copiaB.Pegar(ctx, "aviso", time.Minute); ok || err != nil {
		t.Fatalf("B pegou a trava de A: %v %v", ok, err)
	}
	if ok, _ := copiaA.Pegar(ctx, "aviso", time.Minute); !ok {
		t.Fatal("A deveria poder renovar a própria trava")
	}
	if err := copiaB.Soltar(ctx, "aviso"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := copiaB.Pegar(ctx, "aviso", time.Minute); ok {
		t.Fatal("B soltou a trava de A")
	}
	r.Avancar(2 * time.Minute) // A caiu: o prazo venceu
	if ok, _ := copiaB.Pegar(ctx, "aviso", time.Minute); !ok {
		t.Fatal("B não pegou a trava vencida")
	}
}

func TestExecutar(t *testing.T) {
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	a, b := trava.Novas(c, r), trava.Novas(c, r)
	ctx := context.Background()
	falha := errors.New("rotina falhou")

	rodou, err := a.Executar(ctx, "limpeza", time.Minute, func(ctx context.Context) error {
		if outra, _ := b.Executar(ctx, "limpeza", time.Minute, func(context.Context) error { return nil }); outra {
			t.Error("rodou nas duas cópias ao mesmo tempo")
		}
		return falha
	})
	if !rodou || !errors.Is(err, falha) {
		t.Fatalf("rodou=%v err=%v", rodou, err)
	}
	if rodou, err := b.Executar(ctx, "limpeza", time.Minute, func(context.Context) error { return nil }); !rodou || err != nil {
		t.Fatalf("a trava não foi solta no fim: %v %v", rodou, err)
	}
}
