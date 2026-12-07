package limite_test

import (
	"context"
	"testing"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/limite"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

func TestLimitePorJanela(t *testing.T) {
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 10, 0, time.UTC))
	ctx := context.Background()
	// duas cópias da API contam juntas
	a, b := limite.Novos(c, r), limite.Novos(c, r)

	for i := range 5 {
		l := a
		if i%2 == 1 {
			l = b
		}
		if err := l.Consumir(ctx, "login:ana@x.com", 5, time.Minute); err != nil {
			t.Fatalf("tentativa %d recusada: %v", i+1, err)
		}
	}
	err := a.Consumir(ctx, "login:ana@x.com", 5, time.Minute)
	e, ok := erros.Como(err)
	if !ok || e.Codigo != limite.CodigoMuitasTentativas || e.Tipo != erros.MuitasTentativas || e.TentarDeNovoEm != 51 {
		t.Fatalf("sexta tentativa: %+v", err)
	}
	if err := a.Consumir(ctx, "login:outro@x.com", 5, time.Minute); err != nil {
		t.Fatal("chave diferente não deveria contar junto")
	}
	r.Avancar(time.Minute)
	if err := a.Consumir(ctx, "login:ana@x.com", 5, time.Minute); err != nil {
		t.Fatal("janela nova deveria zerar")
	}
}
