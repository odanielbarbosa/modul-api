package financeiro

import (
	"encoding/json"
	"testing"
)

type resumoDeTeste struct {
	TotalReceitas     float64 `json:"totalReceitas"`
	DespesasPagas     float64 `json:"despesasPagas"`
	DespesasPendentes float64 `json:"despesasPendentes"`
	Quantidade        int     `json:"quantidadeDeContas"`
}

type contaComRateio struct {
	ID              string  `json:"id"`
	Versao          int64   `json:"versao"`
	CentroDeCustoID *string `json:"centroDeCustoId"`
	Rateio          []struct {
		CentroDeCustoID   string  `json:"centroDeCustoId"`
		CentroDeCustoNome string  `json:"centroDeCustoNome"`
		Valor             float64 `json:"valor"`
		Percentual        float64 `json:"percentual"`
	} `json:"rateio"`
}

func TestRefazerPartes(t *testing.T) {
	partes := []ParteDoRateio{{Valor: 3333}, {Valor: 3333}, {Valor: 3334}}
	novas := refazerPartes(partes, 1000) // R$ 10,00 em três
	if novas[0].Valor+novas[1].Valor+novas[2].Valor != 1000 || novas[2].Valor != 334 {
		t.Fatalf("partes: %+v", novas)
	}
	if got := refazerPartes(partes, 10000); got[0].Valor != 3333 {
		t.Fatalf("sem mudança: %+v", got)
	}
}

func TestRateio(t *testing.T) {
	a := montar(t, nil) // hoje = 2026-12-07
	casa := a.criarCentroDeCusto(a.a, "Casa")
	escritorio := a.criarCentroDeCusto(a.a, "Escritório")
	carro := a.criarCentroDeCusto(a.a, "Carro")
	resumo := func(centro string) resumoDeTeste {
		var r resumoDeTeste
		a.ok(200, a.leitor, "GET", "/centros-de-custo/"+centro+"/resumo", "", &r)
		return r
	}

	// por percentual: 60/40 de R$ 1.000 (o centro informado é ignorado: o principal é o da maior parte)
	var c contaComRateio
	a.ok(201, a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":1000,"descricao":"Aluguel","categoria":"Imóveis",`+
		`"dataVencimento":"2026-12-10","centroDeCustoId":"`+carro+`","rateio":[{"centroDeCustoId":"`+escritorio+`","percentual":40},`+
		`{"centroDeCustoId":"`+casa+`","percentual":60}]}`, &c)
	if c.CentroDeCustoID == nil || *c.CentroDeCustoID != casa || len(c.Rateio) != 2 || c.Rateio[0].Valor != 400 ||
		c.Rateio[1].Valor != 600 || c.Rateio[1].Percentual != 60 || c.Rateio[0].CentroDeCustoNome != "Escritório" {
		t.Fatalf("rateio: %+v", c)
	}
	if r := resumo(casa); r.DespesasPendentes != 600 || r.Quantidade != 1 {
		t.Fatalf("casa: %+v", r)
	}
	if r := resumo(escritorio); r.DespesasPendentes != 400 || r.Quantidade != 1 {
		t.Fatalf("escritório: %+v", r)
	}
	if r := resumo(carro); r.DespesasPendentes != 0 {
		t.Fatalf("carro: %+v", r)
	}
	// a conta aparece na lista de cada centro (o secundário pelo ponteiro)
	lista := func(centro string) int {
		var p struct {
			Itens []contaComRateio `json:"itens"`
		}
		a.ok(200, a.leitor, "GET", "/contas?centroDeCustoId="+centro+"&inicio=2026-12-01&fim=2026-12-31", "", &p)
		return len(p.Itens)
	}
	if lista(casa) != 1 || lista(escritorio) != 1 || lista(carro) != 0 {
		t.Fatalf("listas: %d %d %d", lista(casa), lista(escritorio), lista(carro))
	}
	// o fluxo de caixa do centro conta só a parte dele
	var fluxo struct {
		TotalDespesas float64 `json:"totalDespesas"`
	}
	a.ok(200, a.leitor, "GET", "/contas/fluxo-de-caixa?inicio=2026-12-01&fim=2026-12-31&centroDeCustoId="+escritorio, "", &fluxo)
	if fluxo.TotalDespesas != 400 {
		t.Fatalf("fluxo do escritório: %+v", fluxo)
	}

	// por valor, editando: três centros; o desconto na baixa refaz as partes na proporção
	corpo := `{"tipo":"DESPESA","valor":1000,"descricao":"Aluguel","categoria":"Imóveis","dataVencimento":"2026-12-12",` +
		`"versao":` + jsonNumero(c.Versao) + `,"rateio":[{"centroDeCustoId":"` + casa + `","valor":500},` +
		`{"centroDeCustoId":"` + escritorio + `","valor":300},{"centroDeCustoId":"` + carro + `","valor":200}]}`
	a.ok(200, a.a, "PUT", "/contas/"+c.ID, corpo, &c)
	if len(c.Rateio) != 3 || resumo(carro).DespesasPendentes != 200 || resumo(escritorio).DespesasPendentes != 300 {
		t.Fatalf("editada: %+v %+v", c, resumo(carro))
	}
	if lista(carro) != 1 {
		t.Fatal("o carro entrou na lista")
	}
	a.ok(200, a.a, "POST", "/contas/"+c.ID+"/pagar", `{"dataPagamento":"2026-12-12","desconto":100}`, nil)
	if r := resumo(casa); r.DespesasPagas != 450 || r.DespesasPendentes != 0 {
		t.Fatalf("casa paga: %+v", r)
	}
	if r := resumo(carro); r.DespesasPagas != 180 {
		t.Fatalf("carro pago: %+v", r)
	}

	// uma conta nova; tirar o rateio no PUT tira o ponteiro e devolve tudo ao centro informado
	var d contaComRateio
	a.ok(201, a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":90,"descricao":"Luz","categoria":"Utilidades",`+
		`"dataVencimento":"2026-12-15","rateio":[{"centroDeCustoId":"`+casa+`","valor":45},{"centroDeCustoId":"`+carro+`","valor":45}]}`, &d)
	if *d.CentroDeCustoID != casa { // empate: a primeira
		t.Fatalf("empate: %+v", d)
	}
	a.ok(200, a.a, "PUT", "/contas/"+d.ID, `{"tipo":"DESPESA","valor":90,"descricao":"Luz","categoria":"Utilidades",`+
		`"dataVencimento":"2026-12-15","versao":`+jsonNumero(d.Versao)+`,"centroDeCustoId":"`+escritorio+`"}`, &d)
	if d.Rateio != nil || *d.CentroDeCustoID != escritorio || lista(carro) != 1 || resumo(escritorio).DespesasPendentes != 90 {
		t.Fatalf("sem rateio: %+v (carro %d)", d, lista(carro))
	}

	// renomear o centro acerta o nome nas partes
	var centro struct {
		Versao int64 `json:"versao"`
	}
	a.ok(200, a.a, "GET", "/centros-de-custo/"+escritorio, "", &centro)
	a.ok(200, a.a, "PUT", "/centros-de-custo/"+escritorio, `{"nome":"Sede","tipo":"ESCRITORIO","situacao":"EM_ANDAMENTO","versao":`+
		jsonNumero(centro.Versao)+`}`, nil)
	a.processarFila()
	var p struct {
		Itens []contaComRateio `json:"itens"`
	}
	a.ok(200, a.leitor, "GET", "/contas?centroDeCustoId="+carro+"&situacao=PAGO&inicio=2026-12-01&fim=2026-12-31", "", &p)
	if len(p.Itens) != 1 || p.Itens[0].Rateio[1].CentroDeCustoNome != "Sede" {
		t.Fatalf("renomeado: %+v", p.Itens)
	}

	// erros
	base := `{"tipo":"DESPESA","valor":100,"descricao":"x","categoria":"y","dataVencimento":"2026-12-01","rateio":`
	a.erro(422, "FINANCEIRO.RATEIO_INVALIDO", a.a, "POST", "/contas", base+`[{"centroDeCustoId":"`+casa+`","valor":100}]}`)
	a.erro(422, "FINANCEIRO.RATEIO_INVALIDO", a.a, "POST", "/contas", base+`[{"centroDeCustoId":"`+casa+`","valor":60},{"centroDeCustoId":"`+carro+`","valor":30}]}`)
	a.erro(422, "FINANCEIRO.RATEIO_INVALIDO", a.a, "POST", "/contas", base+`[{"centroDeCustoId":"`+casa+`","percentual":60},{"centroDeCustoId":"`+carro+`","percentual":30}]}`)
	a.erro(422, "FINANCEIRO.RATEIO_INVALIDO", a.a, "POST", "/contas", base+`[{"centroDeCustoId":"`+casa+`","valor":50},{"centroDeCustoId":"`+casa+`","valor":50}]}`)
	a.erro(422, "FINANCEIRO.RATEIO_INVALIDO", a.a, "POST", "/contas", base+`[{"centroDeCustoId":"`+casa+`","valor":50},{"centroDeCustoId":"`+carro+`","percentual":50}]}`)
	a.erro(404, "FINANCEIRO.CENTRO_DE_CUSTO_NAO_ENCONTRADO", a.a, "POST", "/contas", base+`[{"centroDeCustoId":"`+casa+`","valor":50},{"centroDeCustoId":"00000000-0000-0000-0000-000000000001","valor":50}]}`)
}

func jsonNumero(n int64) string { b, _ := json.Marshal(n); return string(b) }
