package financeiro

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

func TestPortaDasMedicoes(t *testing.T) {
	a := montar(t, nil)
	ctx := context.Background()
	e := tenant.DaRotina(a.empresaA)
	centro := a.criarCentroDeCusto(a.a, "Obra Escola")
	contrato, medicao := uuid.NewString(), uuid.NewString()
	pedido := api.ContaDaMedicao{
		MedicaoID: medicao, ContratoID: contrato, Receita: true, Descricao: "Medição 1 — Reforma da escola",
		Categoria: "Medições", CentroDeCustoID: centro, ParteNome: "Prefeitura", Vencimento: "2030-01-10",
		Centavos: 95_000,
	}
	id, err := a.m.LancarContaDaMedicao(ctx, e, pedido)
	if err != nil || id != idDaContaDaMedicao(medicao) {
		t.Fatalf("lançar: %s %v", id, err)
	}
	// repetir não lança outra
	if outro, err := a.m.LancarContaDaMedicao(ctx, e, pedido); err != nil || outro != id {
		t.Fatalf("repetir: %s %v", outro, err)
	}
	resumo, err := a.m.ContasDoContrato(ctx, e, contrato)
	if err != nil || resumo.Quantidade != 1 || resumo.ValorPendente != 95_000 {
		t.Fatalf("contas do contrato: %+v %v", resumo, err)
	}
	c, _, _ := a.m.conta(ctx, e, id)
	if c.Tipo != Receita || c.Categoria != "Medições" || c.CentroDeCustoID != centro || c.ContratoID != contrato ||
		c.FornecedorOuClienteNome != "Prefeitura" || c.Descricao != "Medição 1 — Reforma da escola" {
		t.Fatalf("conta: %+v", c)
	}
	sit, err := a.m.SituacoesDasContas(ctx, e, []string{id, uuid.NewString()})
	if err != nil || len(sit) != 1 || sit[id] != Pendente {
		t.Fatalf("situações: %v %v", sit, err)
	}
	if paga, err := a.m.CancelarContaDaMedicao(ctx, e, id); err != nil || paga {
		t.Fatalf("cancelar: %v %v", paga, err)
	}
	if c, _, _ := a.m.conta(ctx, e, id); c.Situacao != Cancelado {
		t.Fatalf("cancelada: %s", c.Situacao)
	}
	// cancelar de novo não faz nada
	if paga, err := a.m.CancelarContaDaMedicao(ctx, e, id); err != nil || paga {
		t.Fatalf("cancelar de novo: %v %v", paga, err)
	}

	// a paga não se cancela
	outra := pedido
	outra.MedicaoID, outra.Receita = uuid.NewString(), false
	idPaga, err := a.m.LancarContaDaMedicao(ctx, e, outra)
	if err != nil {
		t.Fatal(err)
	}
	if c, _, _ := a.m.conta(ctx, e, idPaga); c.Tipo != Despesa {
		t.Fatalf("a pagar: %s", c.Tipo)
	}
	a.ok(200, a.a, "POST", "/contas/"+idPaga+"/pagar", "", nil)
	if paga, err := a.m.CancelarContaDaMedicao(ctx, e, idPaga); err != nil || !paga {
		t.Fatalf("paga: %v %v", paga, err)
	}
	// outra empresa não acha a conta
	if sit, _ := a.m.SituacoesDasContas(ctx, tenant.DaRotina(uuid.New()), []string{id}); len(sit) != 0 {
		t.Fatalf("outra empresa: %v", sit)
	}
}
