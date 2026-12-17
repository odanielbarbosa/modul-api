package contratos

import (
	"sync"
	"testing"

	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

func TestLancarNoFinanceiro(t *testing.T) {
	a := montar(t, nil)
	centroDeCusto := "6b0f2a43-5f4b-4d0e-9c43-0a4f7f9d2b11"
	a.financeiro.centrosDeCusto[a.empresaA.String()+"|"+centroDeCusto] = "Residencial Ipê"
	c := a.criar(a.a, `{"tipo":"FORNECEDOR","titulo":"Locação de andaime","parte":{"nome":"Andaimes Silva",`+
		`"documento":"11222333000181"},"valor":1000,"periodicidade":"MENSAL","dataInicio":"2026-12-01",`+
		`"dataFim":"2027-05-31","centroDeCustoId":"`+centroDeCusto+`"}`)
	caminho := "/" + c.ID + "/contas"

	rec := a.ok(200, a.leitor, "GET", caminho, "", nil)
	if corpo(rec) != `{"quantidade":0,"pendentes":0,"valorPendente":0,"pagas":0,"valorPago":0,"proximoVencimento":null}` {
		t.Fatalf("sem contas: %s", corpo(rec))
	}

	// o aditivo de 01/03/2027 muda o valor dali em diante (vale no próprio dia)
	a.ok(200, a.a, "POST", "/"+c.ID+"/aditivos", `{"descricao":"Mais andaimes","novoValor":1200,"dataAssinatura":"2027-03-01"}`, nil)

	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho, `{"quantidade":0}`)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho, `{"quantidade":121}`)
	a.regra("CONTRATOS.DADOS_INVALIDOS", "Tipo inválido. Use RECEITA ou DESPESA.", a.a, "POST", caminho, `{"tipo":"x"}`)
	rec = a.ok(201, a.a, "POST", caminho, "", nil)
	if corpo(rec) != `{"quantidade":6,"pendentes":6,"valorPendente":6600.00,"pagas":0,"valorPago":0,"proximoVencimento":"2026-12-01"}` {
		t.Fatalf("lançado: %s", corpo(rec))
	}
	p := a.financeiro.lancados[0]
	var centavos []int64
	var vencimentos []string
	for _, parcela := range p.Parcelas {
		centavos = append(centavos, parcela.Centavos)
		vencimentos = append(vencimentos, parcela.Vencimento)
	}
	if p.ContratoID != c.ID || p.Receita || p.Descricao != "Contrato nº 1 — Locação de andaime" || p.Categoria != "Contratos" ||
		p.CentroDeCustoID != centroDeCusto || p.ParteNome != "Andaimes Silva" || p.ParteDocumento != "11222333000181" ||
		!igual(centavos, []int64{100000, 100000, 100000, 120000, 120000, 120000}) ||
		vencimentos[0] != "2026-12-01" || vencimentos[5] != "2027-05-01" {
		t.Fatalf("parcelas: %+v", p)
	}
	a.regra("CONTRATOS.CONTAS_JA_LANCADAS", "O contrato 1 já tem contas pendentes no financeiro. Cancele-as lá para lançar de novo.",
		a.a, "POST", caminho, "")
	a.regra("CONTRATOS.CONTRATO_COM_CONTAS", "O contrato tem contas no financeiro. Encerre o contrato em vez de excluir "+
		"(dá para cancelar as contas que ainda vão vencer).", a.a, "DELETE", "/"+c.ID, "")

	// encerrar cancelando as contas que vencem depois do encerramento
	a.ok(200, a.a, "POST", "/"+c.ID+"/encerrar", `{"data":"2027-02-15","cancelarContasFuturas":true}`, nil)
	rec = a.ok(200, a.a, "GET", caminho, "", nil)
	if corpo(rec) != `{"quantidade":3,"pendentes":3,"valorPendente":3000.00,"pagas":0,"valorPago":0,"proximoVencimento":"2026-12-01"}` {
		t.Fatalf("depois do encerramento: %s", corpo(rec))
	}
	a.regra("CONTRATOS.CONTRATO_ENCERRADO", "O contrato 1 está encerrado.", a.a, "POST", caminho, "")

	// sem o Financeiro: contas zeradas e nada de lançar
	a.licencas.ligar(ModuloFinanceiro, false)
	rec = a.ok(200, a.a, "GET", caminho, "", nil)
	if corpo(rec) != `{"quantidade":0,"pendentes":0,"valorPendente":0,"pagas":0,"valorPago":0,"proximoVencimento":null}` {
		t.Fatalf("sem financeiro: %s", corpo(rec))
	}
	outro := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"valor":100,"dataInicio":"2026-12-01"}`)
	a.regra("CONTRATOS.FINANCEIRO_INDISPONIVEL", "Ligar o contrato a centros de custo e contas exige o módulo Financeiro.",
		a.a, "POST", "/"+outro.ID+"/contas", "")
	a.licencas.ligar(ModuloFinanceiro, true)

	// valor único rateado (o resto nas primeiras), receita do cliente, categoria e primeiro vencimento informados
	rec = a.ok(201, a.a, "POST", "/"+outro.ID+"/contas", `{"quantidade":3,"categoria":" Serviços ","primeiroVencimento":"2027-01-15"}`, nil)
	p = a.financeiro.lancados[1]
	if !p.Receita || p.Categoria != "Serviços" || p.CentroDeCustoID != "" || len(p.Parcelas) != 3 ||
		p.Parcelas[0] != (financeiroapi.Parcela{Vencimento: "2027-01-15", Centavos: 3334}) ||
		p.Parcelas[2] != (financeiroapi.Parcela{Vencimento: "2027-03-15", Centavos: 3333}) {
		t.Fatalf("rateio: %+v %s", p, corpo(rec))
	}

	parceiro := a.criar(a.a, `{"tipo":"PARCEIRO","titulo":"x","parte":{"nome":"y"},"valor":0.02,"dataInicio":"2026-12-01"}`)
	a.regra("CONTRATOS.TIPO_OBRIGATORIO", "Informe se as contas do contrato são a receber (RECEITA) ou a pagar (DESPESA).",
		a.a, "POST", "/"+parceiro.ID+"/contas", "")
	a.regra("CONTRATOS.PARCELAS_INVALIDAS", "O valor do contrato não dá um centavo por parcela.", a.a, "POST",
		"/"+parceiro.ID+"/contas", `{"tipo":"despesa","quantidade":3}`)
}

func TestLancarAoMesmoTempo(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"valor":100,"dataInicio":"2026-12-01"}`)
	var wg sync.WaitGroup
	codigos := make([]int, 4)
	for i := range codigos {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codigos[i] = a.chamar(a.a, "POST", "/"+c.ID+"/contas", "").Code
		}()
	}
	wg.Wait()
	criados := 0
	for _, codigo := range codigos {
		switch codigo {
		case 201:
			criados++
		case 422:
		default:
			t.Fatalf("status: %v", codigos)
		}
	}
	if criados != 1 || len(a.financeiro.lancados) != 1 {
		t.Fatalf("lançamentos ao mesmo tempo: %v", codigos)
	}
}

func TestCronograma(t *testing.T) {
	v := Dinheiro(120_000)
	c := Contrato{Numero: 1, Valor: &v, Periodicidade: Trimestral, DataInicio: "2026-01-31", DataFim: "2026-12-31",
		IndiceDeReajuste: Nenhum}
	parcelas, err := cronograma(c, nil, nil, Data{}, nil)
	if err != nil || len(parcelas) != 4 || parcelas[1].Vencimento != "2026-04-30" || parcelas[3].Vencimento != "2026-10-31" {
		t.Fatalf("trimestral: %+v %v", parcelas, err)
	}
	c.DataFim = ""
	if parcelas, _ := cronograma(c, nil, nil, Data{}, nil); len(parcelas) != 4 {
		t.Fatalf("sem fim: um ano (%d)", len(parcelas))
	}
	c.Periodicidade = Anual
	if parcelas, _ := cronograma(c, nil, nil, Data{}, nil); len(parcelas) != 1 {
		t.Fatalf("anual sem fim: %d", len(parcelas))
	}
	zero := Dinheiro(0)
	c.Valor = &zero
	if _, err := cronograma(c, nil, nil, Data{}, nil); err == nil || err.Error() != "CONTRATOS.PARCELAS_INVALIDAS: O valor do contrato não dá um centavo por parcela." {
		t.Fatalf("zero: %v", err)
	}
	c.Valor = nil
	if _, err := cronograma(c, nil, nil, Data{}, nil); err == nil || err.Error() != "CONTRATOS.SEM_VALOR: O contrato 1 não tem valor: informe o valor antes de lançar no financeiro." {
		t.Fatalf("sem valor: %v", err)
	}
}
