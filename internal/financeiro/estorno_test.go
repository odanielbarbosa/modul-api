package financeiro

import (
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

func codigoDe(err error) string {
	if p, ok := erros.Como(err); ok {
		return p.Codigo
	}
	return ""
}

// somas são os totais que as contas deixam nos resumos, sem os zerados.
func somas(atual, novo Conta) map[string]int64 {
	d := deltas{}
	d.somar(atual, -1)
	d.somar(novo, 1)
	x := map[string]int64{}
	for sk, v := range d {
		for c, n := range v.campos {
			if n != 0 {
				x[sk+" "+c] = n
			}
		}
	}
	return x
}

func TestEstornarDesfazABaixa(t *testing.T) {
	pendente := Conta{ID: "c", Tipo: Despesa, Valor: 10000, Desconto: 500, FormaDePagamento: "BOLETO", CategoriaID: "cat",
		Situacao: Pendente, DataVencimento: "2026-12-10", CentroDeCustoID: "a", FornecedorOuClienteID: "f", QuantidadeDeAnexos: 2,
		Rateio: []ParteDoRateio{{CentroDeCustoID: "a", Valor: 6000}, {CentroDeCustoID: "b", Valor: 3500}}}
	paga := darBaixa(pendente, "2026-12-11", "banco")
	paga.Desconto, paga.Acrescimo, paga.FormaDePagamento = 0, 300, "PIX"
	if paga.Situacao != Pago || paga.ContaBancariaID != "banco" || paga.DataPagamento != "2026-12-11" {
		t.Fatalf("baixa: %+v", paga)
	}
	volta, err := estornar(paga)
	if err != nil {
		t.Fatal(err)
	}
	if volta.Situacao != Pendente || volta.DataPagamento != "" || volta.ContaBancariaID != "" || volta.Desconto != 500 ||
		volta.Acrescimo != 0 || volta.FormaDePagamento != "BOLETO" || volta.AntesDaBaixa != nil || volta.QuantidadeDeAnexos != 2 {
		t.Fatalf("estorno: %+v", volta)
	}
	// os resumos (centros do rateio, categoria, fornecedor e saldo do banco) voltam exatamente ao que eram
	ida, retorno := somas(pendente, paga), somas(paga, volta)
	if len(ida) == 0 || ida[skResumoDaContaBancaria("banco")+" "+campoSaidas] != 10300 {
		t.Fatalf("a baixa deveria mexer nos totais: %v", ida)
	}
	for k := range retorno {
		retorno[k] = -retorno[k]
	}
	if !maps.Equal(ida, retorno) {
		t.Fatalf("totais não voltaram:\n%v\n%v", ida, retorno)
	}

	// a conta paga antes do campo fica com o que tem
	antiga := paga
	antiga.AntesDaBaixa = nil
	if v, err := estornar(antiga); err != nil || v.Acrescimo != 300 || v.FormaDePagamento != "PIX" {
		t.Fatalf("antiga: %+v %v", v, err)
	}
	for _, s := range []string{Pendente, Cancelado} {
		if _, err := estornar(Conta{Situacao: s}); codigoDe(err) != "FINANCEIRO.CONTA_NAO_PAGA" {
			t.Fatalf("%s: %v", s, err)
		}
	}
	if _, err := estornar(Conta{Situacao: Pago, CartaoID: "x"}); codigoDe(err) != "FINANCEIRO.CONTA_DO_CARTAO" {
		t.Fatalf("compra no cartão: %v", err)
	}
	// a fatura: sai do banco e volta a dever no cartão
	fatura := darBaixa(Conta{ID: "f", Tipo: Despesa, Valor: 900, FaturaDe: "cartao", Situacao: Pendente}, "2026-12-20", "banco")
	aberta, err := estornar(fatura)
	if err != nil {
		t.Fatal(err)
	}
	x := somas(fatura, aberta)
	if x[skResumoDaContaBancaria("banco")+" "+campoSaidas] != -900 || x[skResumoDaContaBancaria("cartao")+" "+campoEntradas] != -900 {
		t.Fatalf("fatura: %v", x)
	}
}

func TestLinhasDaConta(t *testing.T) {
	linhas := []LinhaDoExtrato{{ID: "1", Situacao: LinhaConciliada, ContaID: "c"}, {ID: "2", Situacao: LinhaConciliada, ContaID: "outra"},
		{ID: "3", Situacao: LinhaPendente}}
	if got := linhasDaConta(linhas, "c"); len(got) != 1 || got[0].ID != "1" {
		t.Fatalf("linhas: %+v", got)
	}
}

func TestEstornarConta(t *testing.T) {
	a := montar(t, nil)
	centro := a.criarCentroDeCusto(a.a, "Obra")
	banco := a.criarConta(a.a, `{"nome":"Banco","saldoInicial":1000}`)
	l := a.lancar(a.a, `{"tipo":"DESPESA","valor":100,"descricao":"Cimento","categoria":"Material","dataVencimento":"2026-12-05",`+
		`"desconto":10,"centroDeCustoId":"`+centro+`"}`)
	resumo := func() string { return corpo(a.ok(200, a.a, "GET", "/centros-de-custo/"+centro+"/resumo", "", nil)) }
	antes := resumo()
	estornar := "/contas/" + l.ID + "/estornar"
	a.erro(422, "FINANCEIRO.CONTA_NAO_PAGA", a.a, "POST", estornar, "")
	a.ok(200, a.a, "POST", "/contas/"+l.ID+"/pagar", `{"contaBancariaId":"`+banco.ID+`","desconto":0,"acrescimo":5,"formaDePagamento":"PIX"}`, nil)
	if c := a.conta(a.a, banco.ID); c.SaldoAtual != 895 {
		t.Fatalf("saldo depois de pagar: %+v", c)
	}
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", estornar, "")
	a.erro(404, "FINANCEIRO.CONTA_NAO_ENCONTRADA", a.b, "POST", estornar, "")
	a.erro(404, "FINANCEIRO.CONTA_NAO_ENCONTRADA", a.a, "POST", "/contas/"+uuid.NewString()+"/estornar", "")
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "POST", estornar, `{"versao":0}`)
	rec := a.ok(200, a.a, "POST", estornar, `{"versao":1}`, nil)
	for _, parte := range []string{`"situacao":"PENDENTE"`, `"dataPagamento":null`, `"contaBancariaId":null`, `"desconto":10.00`,
		`"acrescimo":0.00`, `"formaDePagamento":null`, `"versao":2`} {
		if !strings.Contains(rec.Body.String(), parte) {
			t.Fatalf("falta %s: %s", parte, rec.Body.String())
		}
	}
	if c := a.conta(a.a, banco.ID); c.SaldoAtual != 1000 || c.Movimentos != 0 {
		t.Fatalf("saldo depois do estorno: %+v", c)
	}
	if depois := resumo(); depois != antes {
		t.Fatalf("resumo do centro:\n%s\n%s", antes, depois)
	}
	a.erro(422, "FINANCEIRO.CONTA_NAO_PAGA", a.a, "POST", estornar, `{"versao":1}`)
	// pendente de novo: paga outra vez
	a.ok(200, a.a, "POST", "/contas/"+l.ID+"/pagar", "", nil)
}

func TestEstornarSoltaALinhaDoExtrato(t *testing.T) {
	a := montar(t, nil)
	banco := a.criarConta(a.a, `{"nome":"Banco","saldoInicial":1000}`)
	caminho := "/contas-bancarias/" + banco.ID + "/extrato"
	cimento := a.lancar(a.a, `{"tipo":"DESPESA","valor":350,"descricao":"Cimento","categoria":"Material","dataVencimento":"2026-12-05"}`)
	a.enviar(a.a, caminho, "extrato.ofx", extratoOFX(trn("A1", "20261204", "-350.00", "PAG CIMENTO"), trn("A2", "20261206", "-42.90", "TARIFA")))
	linhas := a.extrato(a.a, banco.ID, "")
	pag, tarifa := porDescricao(linhas, "CIMENTO"), porDescricao(linhas, "TARIFA")
	a.ok(200, a.a, "POST", caminho+"/"+pag.ID+"/conciliar", `{"contaId":"`+cimento.ID+`"}`, nil)
	var lancada linhaDeTeste
	a.ok(201, a.a, "POST", caminho+"/"+tarifa.ID+"/lancar", `{"categoria":"Tarifas"}`, &lancada)
	pendentes := func() int {
		var r struct {
			Total int `json:"total"`
		}
		a.ok(200, a.a, "GET", "/extrato/a-conciliar", "", &r)
		return r.Total
	}
	if pendentes() != 0 {
		t.Fatalf("a conciliar: %d", pendentes())
	}

	a.ok(200, a.a, "POST", "/contas/"+cimento.ID+"/estornar", "", nil)
	a.ok(200, a.a, "POST", "/contas/"+*lancada.ContaID+"/estornar", "", nil)
	linhas = a.extrato(a.a, banco.ID, "PENDENTE")
	if len(linhas) != 2 || pendentes() != 2 {
		t.Fatalf("as linhas não voltaram: %+v %d", linhas, pendentes())
	}
	// cada uma volta a sugerir a conta dela, inclusive a que o "Lançar" criou
	if s := porDescricao(linhas, "CIMENTO").Sugestoes; len(s) != 1 || s[0].ID != cimento.ID {
		t.Fatalf("sugestão do cimento: %+v", s)
	}
	if s := porDescricao(linhas, "TARIFA").Sugestoes; len(s) != 1 || s[0].ID != *lancada.ContaID {
		t.Fatalf("sugestão da tarifa: %+v", s)
	}
	if c := a.conta(a.a, banco.ID); c.SaldoAtual != 1000 {
		t.Fatalf("saldo: %+v", c)
	}
}

func TestEstornarFatura(t *testing.T) {
	a := montar(t, nil)
	banco := a.criarConta(a.a, `{"nome":"Banco","saldoInicial":1000}`)
	cartao := a.criarConta(a.a, `{"nome":"Nubank","tipo":"CARTAO_CREDITO","diaFechamento":10,"diaVencimento":20}`)
	var compras []comID
	compra := `{"descricao":"Cimento","valor":100,"data":"2026-12-05","categoria":"Material"}`
	a.ok(201, a.a, "POST", "/cartoes/"+cartao.ID+"/compras", compra, &compras)
	var dez faturaDeTeste
	a.ok(200, a.a, "GET", "/cartoes/"+cartao.ID+"/faturas/2026-12", "", &dez)
	a.ok(200, a.a, "POST", "/contas/"+dez.ContaID+"/pagar", `{"contaBancariaId":"`+banco.ID+`"}`, nil)
	a.erro(422, "FINANCEIRO.CONTA_DO_CARTAO", a.a, "POST", "/contas/"+compras[0].ID+"/estornar", "")

	a.ok(200, a.a, "POST", "/contas/"+dez.ContaID+"/estornar", "", nil)
	a.ok(200, a.a, "GET", "/cartoes/"+cartao.ID+"/faturas/2026-12", "", &dez)
	if dez.Situacao != FaturaAberta || dez.Valor != 100 {
		t.Fatalf("fatura: %+v", dez)
	}
	if b, c := a.conta(a.a, banco.ID), a.conta(a.a, cartao.ID); b.SaldoAtual != 1000 || c.SaldoAtual != -100 {
		t.Fatalf("saldos: %+v %+v", b, c)
	}
	a.ok(201, a.a, "POST", "/cartoes/"+cartao.ID+"/compras", compra, nil) // a fatura aberta aceita compra de novo
}
