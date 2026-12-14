package financeiro

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

func TestPortaDasObrasDoOrcamento(t *testing.T) {
	a := montar(t, nil)
	ctx := context.Background()
	e := tenant.DaRotina(a.empresaA)
	nova := api.NovaObra{ID: uuid.NewString(), Nome: "Reforma da cozinha", Referencia: "orçamento nº 3",
		Cliente: "Maria Lima", Centavos: 252_325, DataInicio: "2026-12-07"}
	obra, err := a.m.AbrirObraDoOrcamento(ctx, e, nova)
	if err != nil || obra.ID != nova.ID || obra.Nome != "Reforma da cozinha" {
		t.Fatalf("abrir: %+v %v", obra, err)
	}
	c, ok, err := a.m.centroDeCusto(ctx, e, nova.ID)
	if err != nil || !ok || c.Tipo != CentroObra || c.Situacao != EmAndamento || c.Cliente != "Maria Lima" ||
		c.ValorContratado == nil || *c.ValorContratado != 252_325 || c.DataInicio != "2026-12-07" {
		t.Fatalf("centro: %+v %v %v", c, ok, err)
	}
	// repetir com o mesmo id não abre outra
	if deNovo, err := a.m.AbrirObraDoOrcamento(ctx, e, nova); err != nil || deNovo != obra {
		t.Fatalf("repetir: %+v %v", deNovo, err)
	}
	itens, err := a.m.doTipo(ctx, e, "CENTRO#")
	if err != nil || len(itens) != 1 {
		t.Fatalf("centros: %d %v", len(itens), err)
	}
	// nome em uso por outro centro: desempata com a referência
	outra := nova
	outra.ID, outra.Referencia = uuid.NewString(), "orçamento nº 4"
	obra2, err := a.m.AbrirObraDoOrcamento(ctx, e, outra)
	if err != nil || obra2.Nome != "Reforma da cozinha (orçamento nº 4)" {
		t.Fatalf("nome em uso: %+v %v", obra2, err)
	}
	// os dois em uso: 409
	terceira := outra
	terceira.ID = uuid.NewString()
	_, err = a.m.AbrirObraDoOrcamento(ctx, e, terceira)
	if p, ok := erros.Como(err); !ok || p.Codigo != "FINANCEIRO.CENTRO_DE_CUSTO_JA_EXISTE" {
		t.Fatalf("dois em uso: %v", err)
	}
	// nome longo cabe nos 150 caracteres, com a referência
	longa := api.NovaObra{ID: uuid.NewString(), Nome: strings.Repeat("a", 200), Referencia: "orçamento nº 9"}
	if o, err := a.m.AbrirObraDoOrcamento(ctx, e, longa); err != nil || tamanho(o.Nome) != 150 {
		t.Fatalf("nome longo: %+v %v", o, err)
	}
	// a outra empresa não vê a obra
	if _, ok, _ := a.m.centroDeCusto(ctx, tenant.DaRotina(uuid.New()), nova.ID); ok {
		t.Fatal("obra vazou para outra empresa")
	}
}
