package financeiro

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

func TestPortaDosContratos(t *testing.T) {
	a := montar(t, nil)
	ctx := context.Background()
	e := tenant.DaRotina(a.empresaA)
	centroDeCusto := a.criarCentroDeCusto(a.a, "Residencial Ipê")
	contrato := uuid.NewString()

	if nome, ok, err := a.m.NomeDoCentroDeCusto(ctx, e, centroDeCusto); err != nil || !ok || nome != "Residencial Ipê" {
		t.Fatalf("nome do centro de custo: %q %v %v", nome, ok, err)
	}
	if _, ok, _ := a.m.NomeDoCentroDeCusto(ctx, tenant.DaRotina(uuid.New()), centroDeCusto); ok {
		t.Fatal("centro de custo de outra empresa")
	}

	var parcelas []api.Parcela
	for i := range 5 {
		parcelas = append(parcelas, api.Parcela{Vencimento: novaData(2030, 1, 10).MaisMeses(i).String(), Centavos: 100_000})
	}
	r, err := a.m.LancarParcelasDoContrato(ctx, e, api.ParcelasDoContrato{
		ContratoID: contrato, Descricao: "Contrato nº 1 — Locação de andaime", Categoria: "Equipamentos",
		CentroDeCustoID: centroDeCusto, ParteNome: "Andaimes Silva", ParteDocumento: "11.222.333/0001-81", Parcelas: parcelas,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r != (api.ContasDoContrato{Quantidade: 5, Pendentes: 5, ValorPendente: 500_000, ProximoVencimento: "2030-01-10"}) {
		t.Fatalf("resumo: %+v", r)
	}

	vivas, err := a.m.ContasVivasDoContrato(ctx, e, contrato)
	if err != nil || len(vivas) != 5 || vivas[0] != (api.ContaViva{Vencimento: "2030-01-10", Centavos: 100_000}) ||
		vivas[4].Vencimento != "2030-05-10" {
		t.Fatalf("contas vivas: %+v %v", vivas, err)
	}

	var pagina Pagina[lanc]
	a.ok(200, a.a, "GET", "/contas?contratoId="+contrato+"&ordenar=dataVencimento,asc", "", &pagina)
	if pagina.TotalItens != 5 || pagina.Itens[0].Descricao != "Contrato nº 1 — Locação de andaime (1/5)" ||
		pagina.Itens[0].Tipo != Despesa || *pagina.Itens[0].FornecedorOuClienteNome != "Andaimes Silva" ||
		pagina.Itens[0].Categoria != "Equipamentos" || *pagina.Itens[0].CentroDeCustoID != centroDeCusto || *pagina.Itens[4].Parcela != 5 {
		t.Fatalf("lista: %+v", pagina)
	}
	if rec := a.chamar(a.a, "GET", "/contas?contratoId="+contrato, ""); !strings.Contains(rec.Body.String(), `"contratoId":"`+contrato+`"`) {
		t.Fatalf("contratoId na resposta: %s", rec.Body.String())
	}
	a.ok(200, a.a, "GET", "/contas?contratoId="+uuid.NewString(), "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatalf("outro contrato: %d", pagina.TotalItens)
	}
	var pc Pagina[struct {
		Nome      string  `json:"nome"`
		Tipo      string  `json:"tipo"`
		Documento *string `json:"documento"`
	}]
	a.ok(200, a.a, "GET", "/fornecedores-e-clientes", "", &pc)
	fornecedoresOuClientes := pc.Itens
	if len(fornecedoresOuClientes) != 1 || fornecedoresOuClientes[0].Tipo != Fornecedor || *fornecedoresOuClientes[0].Documento != "11222333000181" {
		t.Fatalf("fornecedor ou cliente: %+v", fornecedoresOuClientes)
	}

	// paga a primeira; cancela as que vencem depois de 15/03
	a.ok(200, a.a, "GET", "/contas?contratoId="+contrato+"&ordenar=dataVencimento,asc", "", &pagina)
	a.ok(200, a.a, "POST", "/contas/"+pagina.Itens[0].ID+"/pagar", "", nil)
	n, err := a.m.CancelarContasDoContratoDepoisDe(ctx, e, contrato, "2030-03-15")
	if err != nil || n != 2 {
		t.Fatalf("cancelar: %d %v", n, err)
	}
	r, _ = a.m.ContasDoContrato(ctx, e, contrato)
	if r != (api.ContasDoContrato{Quantidade: 3, Pendentes: 2, ValorPendente: 200_000, Pagas: 1, ValorPago: 100_000,
		ProximoVencimento: "2030-02-10"}) {
		t.Fatalf("depois de cancelar: %+v", r)
	}

	// uma parcela só: conta avulsa, com o fornecedor ou cliente já cadastrado (achada pelo nome)
	r, err = a.m.LancarParcelasDoContrato(ctx, e, api.ParcelasDoContrato{
		ContratoID: contrato, Receita: false, Descricao: "Contrato nº 1 — Extra", Categoria: "Equipamentos",
		ParteNome: "andaimes silva", Parcelas: []api.Parcela{{Vencimento: "2030-07-01", Centavos: 5_000}},
	})
	if err != nil || r.Quantidade != 4 || r.ValorPendente != 205_000 {
		t.Fatalf("segundo lançamento: %+v %v", r, err)
	}
	a.ok(200, a.a, "GET", "/fornecedores-e-clientes", "", &pc)
	if fornecedoresOuClientes = pc.Itens; len(fornecedoresOuClientes) != 1 {
		t.Fatalf("fornecedor ou cliente repetido: %+v", fornecedoresOuClientes)
	}
	a.ok(200, a.a, "GET", "/contas?contratoId="+contrato+"&inicio=2030-07-01", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].ParcelamentoID != nil || pagina.Itens[0].Descricao != "Contrato nº 1 — Extra" {
		t.Fatalf("avulsa: %+v", pagina.Itens)
	}

	// outra empresa não vê as contas do contrato
	if r, _ := a.m.ContasDoContrato(ctx, tenant.DaRotina(uuid.New()), contrato); r.Quantidade != 0 {
		t.Fatalf("isolamento: %+v", r)
	}
}
