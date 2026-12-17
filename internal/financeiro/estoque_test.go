package financeiro

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

func TestPortaDoEstoque(t *testing.T) {
	a := montar(t, nil)
	ctx := context.Background()
	e := tenant.DaRotina(a.empresaA)
	centro := a.criarCentroDeCusto(a.a, "Obra Jardim")
	entrada := uuid.NewString()
	pedido := api.ContasDaEntrada{
		EntradaID: entrada, Descricao: "Nota 123 — Casa do Construtor", Categoria: "Materiais", CentroDeCustoID: centro,
		FornecedorNome: "Casa do Construtor", FornecedorDocumento: "11222333000181",
		Parcelas: []api.Parcela{{Vencimento: "2030-01-10", Centavos: 50_000}, {Vencimento: "2030-02-10", Centavos: 50_000}},
	}
	ids, err := a.m.LancarContasDaEntrada(ctx, e, pedido)
	if err != nil || len(ids) != 2 {
		t.Fatalf("lançar: %v %v", ids, err)
	}
	// repetir com a mesma entrada não lança de novo
	outra, err := a.m.LancarContasDaEntrada(ctx, e, pedido)
	if err != nil || len(outra) != 2 || outra[0] != ids[0] {
		t.Fatalf("repetir: %v %v", outra, err)
	}
	var pagina Pagina[lanc]
	a.ok(200, a.a, "GET", "/contas?ordenar=dataVencimento,asc", "", &pagina)
	if pagina.TotalItens != 2 || pagina.Itens[0].Descricao != "Nota 123 — Casa do Construtor (1/2)" ||
		pagina.Itens[0].Tipo != Despesa || *pagina.Itens[0].FornecedorOuClienteNome != "Casa do Construtor" ||
		*pagina.Itens[0].CentroDeCustoID != centro || pagina.Itens[0].Categoria != "Materiais" {
		t.Fatalf("contas: %+v", pagina)
	}
	conta, ok, err := a.m.conta(ctx, e, ids[0])
	if err != nil || !ok || conta.EntradaEstoqueID != entrada {
		t.Fatalf("referência da entrada: %+v %v %v", conta, ok, err)
	}

	// paga a primeira; cancelar a entrada cancela só a pendente
	a.ok(200, a.a, "POST", "/contas/"+ids[0]+"/pagar", "", nil)
	n, err := a.m.CancelarContasDaEntrada(ctx, e, entrada)
	if err != nil || n != 1 {
		t.Fatalf("cancelar: %d %v", n, err)
	}
	if c, _, _ := a.m.conta(ctx, e, ids[1]); c.Situacao != Cancelado {
		t.Fatalf("segunda: %s", c.Situacao)
	}
	if c, _, _ := a.m.conta(ctx, e, ids[0]); c.Situacao != Pago {
		t.Fatalf("primeira: %s", c.Situacao)
	}
	// outra empresa não vê as contas da entrada
	if n, err := a.m.CancelarContasDaEntrada(ctx, tenant.DaRotina(uuid.New()), entrada); err != nil || n != 0 {
		t.Fatalf("outra empresa: %d %v", n, err)
	}
}

// O Estoque cancela a entrada inteira: as contas pendentes saem na transação dele, e nada muda antes dela.
func TestPrepararCancelamentoDaEntrada(t *testing.T) {
	a := montar(t, nil)
	ctx := context.Background()
	e := tenant.DaRotina(a.empresaA)
	entrada := uuid.NewString()
	ids, err := a.m.LancarContasDaEntrada(ctx, e, api.ContasDaEntrada{
		EntradaID: entrada, Descricao: "Nota 9", Categoria: "Materiais", FornecedorNome: "Casa do Construtor",
		Parcelas: []api.Parcela{{Vencimento: "2030-01-10", Centavos: 50_000}, {Vencimento: "2030-02-10", Centavos: 50_000}},
	})
	if err != nil || len(ids) != 2 {
		t.Fatalf("lançar: %v %v", ids, err)
	}
	preparar := func(pendentes, pagas int) api.CancelamentoDaEntrada {
		t.Helper()
		c, err := a.m.PrepararCancelamentoDaEntrada(ctx, e, entrada)
		if err != nil || c.Pendentes != pendentes || c.Pagas != pagas || (len(c.Itens) > 0) != (pendentes > 0) {
			t.Fatalf("preparar: %+v %v", c, err)
		}
		return c
	}
	antiga := preparar(2, 0)
	if c, _, _ := a.m.conta(ctx, e, ids[0]); c.Situacao != Pendente {
		t.Fatalf("preparar não grava: %s", c.Situacao)
	}

	// uma conta paga no meio recusa a gravação montada antes
	a.ok(200, a.a, "POST", "/contas/"+ids[0]+"/pagar", "", nil)
	gravar := func(c api.CancelamentoDaEntrada) error {
		_, err := a.m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: c.Itens})
		return err
	}
	if err := gravar(antiga); !dynamo.CondicaoFalhou(err) {
		t.Fatalf("conta paga no meio: %v", err)
	}
	if err := gravar(preparar(1, 1)); err != nil {
		t.Fatal(err)
	}
	if c, _, _ := a.m.conta(ctx, e, ids[1]); c.Situacao != Cancelado {
		t.Fatalf("segunda: %s", c.Situacao)
	}
	if s, err := a.m.SituacoesDasContas(ctx, e, ids); err != nil || s[ids[0]] != api.ContaPaga || s[ids[1]] != api.ContaCancelada {
		t.Fatalf("situações: %v %v", s, err)
	}
	preparar(0, 1)
}
