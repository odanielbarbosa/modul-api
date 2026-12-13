package financeiro

import (
	"strings"
	"testing"
)

type faturaDeTeste struct {
	Mes        string  `json:"mes"`
	Fechamento string  `json:"fechamento"`
	Vencimento string  `json:"vencimento"`
	Valor      float64 `json:"valor"`
	Situacao   string  `json:"situacao"`
	ContaID    string  `json:"contaId"`
	Compras    []struct {
		Descricao string  `json:"descricao"`
		Valor     float64 `json:"valor"`
		Fatura    *string `json:"fatura"`
		CartaoID  *string `json:"cartaoId"`
	} `json:"compras"`
}

func TestMesDaFatura(t *testing.T) {
	c := ContaBancaria{DiaFechamento: 10, DiaVencimento: 20}
	d := func(s string) Data { x, _ := lerData(s); return x }
	casos := map[string]string{"2026-12-09": "2026-12", "2026-12-10": "2027-01", "2026-12-31": "2027-01"}
	for data, mes := range casos {
		if got := mesDaFatura(c, d(data)); got != mes {
			t.Fatalf("%s: %s, queria %s", data, got, mes)
		}
	}
	// vence antes do dia de fechamento: no mês seguinte ao fechamento
	c = ContaBancaria{DiaFechamento: 28, DiaVencimento: 5}
	if got := mesDaFatura(c, d("2026-12-27")); got != "2027-01" {
		t.Fatalf("vence no mês seguinte: %s", got)
	}
	if f, v := datasDaFatura(c, "2027-03"); f.String() != "2027-02-28" || v.String() != "2027-03-05" {
		t.Fatalf("datas: %s %s", f, v)
	}
}

func TestCartaoDeCredito(t *testing.T) {
	a := montar(t, nil) // hoje = 2026-12-07
	banco := a.criarConta(a.a, `{"nome":"Banco do Brasil","saldoInicial":1000}`)
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/contas-bancarias", `{"nome":"Nubank","tipo":"CARTAO_CREDITO"}`)
	cartao := a.criarConta(a.a, `{"nome":"Nubank","tipo":"CARTAO_CREDITO","diaFechamento":10,"diaVencimento":20}`)
	compras := "/cartoes/" + cartao.ID + "/compras"

	a.ok(201, a.a, "POST", compras, `{"descricao":"Cimento","valor":100,"data":"2026-12-05","categoria":"Material"}`, nil)
	a.ok(201, a.a, "POST", compras, `{"descricao":"Gasolina","valor":50,"data":"2026-12-10","categoria":"Combustível"}`, nil)
	var parcelas []comID
	a.ok(201, a.a, "POST", compras, `{"descricao":"Furadeira","valor":30,"data":"2026-11-20","categoria":"Ferramentas","parcelas":3}`, &parcelas)
	if len(parcelas) != 3 {
		t.Fatalf("parcelas: %+v", parcelas)
	}
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", compras, `{"descricao":"x","valor":10,"categoria":"x","parcelas":13}`)
	a.erro(404, "FINANCEIRO.CARTAO_NAO_ENCONTRADO", a.a, "POST", "/cartoes/"+banco.ID+"/compras", `{"descricao":"x","valor":10,"categoria":"x"}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", compras, `{"descricao":"x","valor":10,"categoria":"x"}`)

	var faturas []faturaDeTeste
	a.ok(200, a.leitor, "GET", "/cartoes/"+cartao.ID+"/faturas", "", &faturas)
	valores := map[string]float64{}
	for _, f := range faturas {
		valores[f.Mes] = f.Valor
	}
	if len(faturas) != 3 || valores["2026-12"] != 110 || valores["2027-01"] != 60 || valores["2027-02"] != 10 {
		t.Fatalf("faturas: %+v", faturas)
	}
	var dez faturaDeTeste
	a.ok(200, a.leitor, "GET", "/cartoes/"+cartao.ID+"/faturas/2026-12", "", &dez)
	if dez.Situacao != FaturaAberta || dez.Vencimento != "2026-12-20" || dez.Fechamento != "2026-12-10" || len(dez.Compras) != 2 {
		t.Fatalf("fatura de dezembro: %+v", dez)
	}
	a.erro(404, "FINANCEIRO.FATURA_NAO_ENCONTRADA", a.a, "GET", "/cartoes/"+cartao.ID+"/faturas/2030-01", "")
	if c := a.conta(a.a, cartao.ID); c.SaldoAtual != -180 {
		t.Fatalf("saldo do cartão: %+v", c)
	}

	fluxo := func() float64 {
		var f struct {
			TotalDespesas float64 `json:"totalDespesas"`
		}
		a.ok(200, a.a, "GET", "/contas/fluxo-de-caixa?inicio=2026-12-01&fim=2026-12-31", "", &f)
		return f.TotalDespesas
	}
	// dezembro: cimento, gasolina e a 2ª parcela da furadeira; a fatura (vence 20/12) não conta de novo
	if got := fluxo(); got != 160 {
		t.Fatalf("fluxo antes de pagar: %v", got)
	}

	// a fatura não se mexe pelas Contas; o cartão não paga conta
	a.erro(422, "FINANCEIRO.CONTA_DO_CARTAO", a.a, "PUT", "/contas/"+dez.ContaID,
		`{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"x","dataVencimento":"2026-12-20","versao":0}`)
	a.erro(422, "FINANCEIRO.CONTA_DO_CARTAO", a.a, "POST", "/contas/"+dez.ContaID+"/cancelar", "")
	luz := a.lancar(a.a, `{"tipo":"DESPESA","valor":80,"descricao":"Luz","categoria":"Utilidades","dataVencimento":"2026-12-15"}`)
	a.erro(422, "FINANCEIRO.CARTAO_NAO_PAGA_CONTA", a.a, "POST", "/contas/"+luz.ID+"/pagar", `{"contaBancariaId":"`+cartao.ID+`"}`)

	// pagar a fatura: sai do banco, entra no cartão, o fluxo não muda
	a.ok(200, a.a, "POST", "/contas/"+dez.ContaID+"/pagar", `{"dataPagamento":"2026-12-20","contaBancariaId":"`+banco.ID+`"}`, nil)
	if c := a.conta(a.a, banco.ID); c.SaldoAtual != 890 {
		t.Fatalf("saldo do banco: %+v", c)
	}
	if c := a.conta(a.a, cartao.ID); c.SaldoAtual != -70 {
		t.Fatalf("saldo do cartão depois de pagar: %+v", c)
	}
	if got := fluxo(); got != 160+80 { // + a luz, lançada no meio
		t.Fatalf("fluxo depois de pagar: %v", got)
	}
	a.ok(200, a.leitor, "GET", "/cartoes/"+cartao.ID+"/faturas/2026-12", "", &dez)
	if dez.Situacao != FaturaPaga {
		t.Fatalf("paga: %+v", dez)
	}
	a.erro(422, "FINANCEIRO.FATURA_PAGA", a.a, "POST", compras, `{"descricao":"x","valor":10,"data":"2026-12-01","categoria":"x"}`)

	// cancelar a furadeira: a parcela da fatura paga fica, as outras saem e as faturas diminuem
	var cancelou struct {
		Canceladas int `json:"canceladas"`
	}
	a.ok(200, a.a, "POST", compras+"/"+parcelas[2].ID+"/cancelar", "", &cancelou)
	if cancelou.Canceladas != 2 {
		t.Fatalf("canceladas: %+v", cancelou)
	}
	a.ok(200, a.leitor, "GET", "/cartoes/"+cartao.ID+"/faturas", "", &faturas)
	for _, f := range faturas {
		valores[f.Mes] = f.Valor
	}
	if valores["2027-01"] != 50 || valores["2027-02"] != 0 {
		t.Fatalf("faturas depois de cancelar: %+v", faturas)
	}
	a.erro(422, "FINANCEIRO.COMPRA_EM_FATURA_PAGA", a.a, "POST", compras+"/"+parcelas[2].ID+"/cancelar", "")
	a.erro(422, "FINANCEIRO.CONTA_DO_CARTAO", a.a, "POST", "/contas/"+parcelas[0].ID+"/cancelar", "")

	// OFX da fatura no cartão: sem sugestão; lançar vira compra na fatura; crédito não
	caminho := "/contas-bancarias/" + cartao.ID + "/extrato"
	a.enviar(a.a, caminho, "fatura.ofx", extratoOFX(
		trn("F1", "20261215", "-80.00", "UBER TRIP"),
		trn("F2", "20261216", "110.00", "PAGAMENTO RECEBIDO"),
	))
	linhas := a.extrato(a.a, cartao.ID, "")
	uber, pagamento := porDescricao(linhas, "UBER"), porDescricao(linhas, "PAGAMENTO")
	if len(uber.Sugestoes) != 0 {
		t.Fatalf("cartão não sugere: %+v", uber)
	}
	a.ok(201, a.a, "POST", caminho+"/"+uber.ID+"/lancar", `{"categoria":"Transporte"}`, nil)
	a.erro(422, "FINANCEIRO.CREDITO_NO_CARTAO", a.a, "POST", caminho+"/"+pagamento.ID+"/lancar", `{"categoria":"x"}`)
	var jan faturaDeTeste
	a.ok(200, a.leitor, "GET", "/cartoes/"+cartao.ID+"/faturas/2027-01", "", &jan)
	if jan.Valor != 130 || !strings.Contains(jan.Compras[0].Descricao, "UBER") {
		t.Fatalf("janeiro com o uber: %+v", jan)
	}
}
