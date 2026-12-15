package contratos

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

type medicaoJSON struct {
	ID                 string  `json:"id"`
	Numero             int64   `json:"numero"`
	InformadaPor       string  `json:"informadaPor"`
	Percentual         float64 `json:"percentual"`
	ValorBruto         float64 `json:"valorBruto"`
	Retencao           float64 `json:"retencao"`
	ValorLiquido       float64 `json:"valorLiquido"`
	Situacao           string  `json:"situacao"`
	PrazoDias          int     `json:"prazoDias"`
	Vencimento         *string `json:"vencimento"`
	ContaID            *string `json:"contaId"`
	SituacaoDaConta    *string `json:"situacaoDaConta"`
	AprovadaPor        *string `json:"aprovadaPor"`
	Versao             int64   `json:"versao"`
	MedidoAntes        float64 `json:"medidoAntes"`
	MedidoAcumulado    float64 `json:"medidoAcumulado"`
	ValorDoContrato    float64 `json:"valorDoContrato"`
	RetencaoPercentual float64 `json:"retencaoPercentual"`
	Empresa            struct {
		Nome string  `json:"nome"`
		Cnpj *string `json:"cnpj"`
	} `json:"empresa"`
}

type medicoesJSON struct {
	Resumo struct {
		ValorDoContrato    float64 `json:"valorDoContrato"`
		MedidoAcumulado    float64 `json:"medidoAcumulado"`
		PercentualMedido   float64 `json:"percentualMedido"`
		SaldoAMedir        float64 `json:"saldoAMedir"`
		RetencaoPercentual float64 `json:"retencaoPercentual"`
		PrazoDaMedicaoDias int     `json:"prazoDaMedicaoDias"`
		Rascunhos          int64   `json:"rascunhos"`
	} `json:"resumo"`
	Itens []medicaoJSON `json:"itens"`
}

func (a *ambiente) medir(contrato, corpo string) medicaoJSON {
	a.t.Helper()
	var m medicaoJSON
	a.ok(201, a.a, "POST", "/"+contrato+"/medicoes", corpo, &m)
	return m
}

func (a *ambiente) medicoes(contrato string) medicoesJSON {
	a.t.Helper()
	var m medicoesJSON
	a.ok(200, a.leitor, "GET", "/"+contrato+"/medicoes", "", &m)
	return m
}

const periodo = `"periodoInicio":"2026-11-01","periodoFim":"2026-11-30","data":"2026-12-05"`

func TestMedicoes(t *testing.T) {
	a := montar(t, nil)
	centro := "6b0f2a43-5f4b-4d0e-9c43-0a4f7f9d2b11"
	a.financeiro.centrosDeCusto[a.empresaA.String()+"|"+centro] = "Escola"

	// contrato por medição precisa de valor; retenção de 0 a 30%
	a.regra("CONTRATOS.DADOS_INVALIDOS", "Contrato por medição precisa do valor total do contrato.", a.a, "POST", "",
		`{"tipo":"CLIENTE","titulo":"Obra","parte":{"nome":"Prefeitura"},"dataInicio":"2026-11-01","comoCobra":"MEDICAO"}`)
	a.regra("CONTRATOS.DADOS_INVALIDOS", "Retenção (caução) deve ficar entre 0% e 30%.", a.a, "POST", "",
		`{"tipo":"CLIENTE","titulo":"Obra","parte":{"nome":"Prefeitura"},"valor":1,"dataInicio":"2026-11-01",`+
			`"comoCobra":"MEDICAO","retencaoPercentual":30.01}`)
	rec := a.ok(201, a.a, "POST", "", `{"tipo":"CLIENTE","titulo":"Reforma da escola","parte":{"nome":"Prefeitura"},`+
		`"valor":100000,"dataInicio":"2026-11-01","comoCobra":"medicao","retencaoPercentual":5,"centroDeCustoId":"`+centro+`"}`, nil)
	if !strings.Contains(corpo(rec), `"comoCobra":"MEDICAO","retencaoPercentual":5.0000}`) {
		t.Fatalf("contrato por medição: %s", corpo(rec))
	}
	var c contratoJSON
	_ = json.Unmarshal(rec.Body.Bytes(), &c)
	caminho := "/" + c.ID + "/medicoes"

	// contrato por parcelas não mede
	parcelas := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"valor":100,"dataInicio":"2026-12-01"}`)
	a.regra("CONTRATOS.CONTRATO_POR_PARCELAS", "O contrato 2 cobra por parcelas. Para registrar medições, mude "+
		"\"Como cobra\" para Medição.", a.a, "POST", "/"+parcelas.ID+"/medicoes", `{`+periodo+`,"percentual":10}`)

	// validações
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho, `{"percentual":10}`)
	if !temCampo(p, "periodoInicio", "início do período é obrigatório") || !temCampo(p, "data", "data da medição é obrigatória") {
		t.Fatalf("obrigatórios: %+v", p)
	}
	a.regra("CONTRATOS.DADOS_INVALIDOS", "Informe o percentual executado ou o valor da medição.", a.a, "POST", caminho,
		`{`+periodo+`}`)
	a.regra("CONTRATOS.DADOS_INVALIDOS", "Informe o percentual executado ou o valor da medição, não os dois.", a.a,
		"POST", caminho, `{`+periodo+`,"percentual":10,"valor":10}`)
	a.regra("CONTRATOS.DADOS_INVALIDOS", "O percentual executado deve ser maior que 0% e no máximo 100%.", a.a,
		"POST", caminho, `{`+periodo+`,"percentual":100.01}`)
	a.regra("CONTRATOS.PERIODO_INVALIDO", "O fim do período não pode ser antes do início.", a.a, "POST", caminho,
		`{"periodoInicio":"2026-11-30","periodoFim":"2026-11-01","data":"2026-12-05","valor":1}`)
	a.regra("CONTRATOS.MEDICAO_ACIMA_DO_CONTRATO", "Com esta medição, o medido (R$ 100.000,01) passaria do valor do "+
		"contrato (R$ 100.000,00). Reduza a medição ou faça um aditivo de valor antes.", a.a, "POST", caminho,
		`{`+periodo+`,"valor":100000.01}`)

	// 1ª pelo percentual (o valor sai do contrato), 2ª pelo valor (o percentual sai do valor) com outro prazo
	m1 := a.medir(c.ID, `{`+periodo+`,"descricao":"Fundação","percentual":30}`)
	if m1.Numero != 1 || m1.InformadaPor != PorPercentual || m1.ValorBruto != 30000 || m1.Retencao != 1500 ||
		m1.ValorLiquido != 28500 || m1.Situacao != Rascunho || m1.PrazoDias != 30 || m1.Vencimento != nil {
		t.Fatalf("medição 1: %+v", m1)
	}
	m2 := a.medir(c.ID, `{"periodoInicio":"2026-12-01","periodoFim":"2026-12-31","data":"2027-01-05","valor":50000,"prazoDias":15}`)
	if m2.Numero != 2 || m2.InformadaPor != PorValor || m2.Percentual != 50 || m2.ValorLiquido != 47500 || m2.PrazoDias != 15 {
		t.Fatalf("medição 2: %+v", m2)
	}
	l := a.medicoes(c.ID)
	if len(l.Itens) != 2 || l.Itens[0].Numero != 1 || l.Resumo.Rascunhos != 2 || l.Resumo.MedidoAcumulado != 0 ||
		l.Resumo.PrazoDaMedicaoDias != 15 || l.Resumo.ValorDoContrato != 100000 || l.Resumo.RetencaoPercentual != 5 {
		t.Fatalf("lista: %+v", l)
	}
	// rascunho muda; o prazo novo fica lembrado
	var editada medicaoJSON
	a.ok(200, a.a, "PUT", caminho+"/"+m1.ID, `{`+periodo+`,"percentual":25.5,"prazoDias":20,"versao":0}`, &editada)
	if editada.ValorBruto != 25500 || editada.Versao != 1 || editada.PrazoDias != 20 {
		t.Fatalf("editada: %+v", editada)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", caminho+"/"+m1.ID, `{`+periodo+`,"percentual":30,"versao":0}`)
	a.ok(200, a.a, "PUT", caminho+"/"+m1.ID, `{`+periodo+`,"percentual":30,"prazoDias":30}`, nil)

	// aprovar: uma conta a receber do líquido, vencendo na data + prazo; aprovar de novo não lança outra
	var aprovada medicaoJSON
	a.ok(200, a.a, "POST", caminho+"/"+m1.ID+"/aprovar", "", &aprovada)
	if aprovada.Situacao != Aprovada || aprovada.ContaID == nil || *aprovada.SituacaoDaConta != "PENDENTE" ||
		*aprovada.Vencimento != "2027-01-04" || *aprovada.AprovadaPor != "Ana Souza" {
		t.Fatalf("aprovada: %+v", aprovada)
	}
	a.ok(200, a.a, "POST", caminho+"/"+m1.ID+"/aprovar", "", nil)
	if len(a.financeiro.medicoesLancadas) != 1 {
		t.Fatalf("aprovar de novo lançou outra: %d", len(a.financeiro.medicoesLancadas))
	}
	lancada := a.financeiro.medicoesLancadas[0]
	if !lancada.Receita || lancada.Centavos != 2_850_000 || lancada.Vencimento != "2027-01-04" ||
		lancada.Categoria != "Medições" || lancada.CentroDeCustoID != centro || lancada.ParteNome != "Prefeitura" ||
		lancada.Descricao != "Medição 1 — Reforma da escola" || lancada.ContratoID != c.ID || lancada.MedicaoID != m1.ID {
		t.Fatalf("conta da medição: %+v", lancada)
	}
	a.regra("CONTRATOS.MEDICAO_NAO_EDITAVEL", "A medição 1 não está em rascunho: só o rascunho pode ser alterado ou "+
		"excluído.", a.a, "PUT", caminho+"/"+m1.ID, `{`+periodo+`,"percentual":1}`)
	a.regra("CONTRATOS.MEDICAO_NAO_EDITAVEL", "A medição 1 não está em rascunho: só o rascunho pode ser alterado ou "+
		"excluído.", a.a, "DELETE", caminho+"/"+m1.ID, "")
	a.ok(200, a.a, "POST", caminho+"/"+m2.ID+"/aprovar", "", nil)

	// o acumulado aprovado (80%) mais a nova não passa de 100%
	a.regra("CONTRATOS.MEDICAO_ACIMA_DO_CONTRATO", "Com esta medição, o medido (R$ 100.000,01) passaria do valor do "+
		"contrato (R$ 100.000,00). Reduza a medição ou faça um aditivo de valor antes.", a.a, "POST", caminho,
		`{`+periodo+`,"valor":20000.01}`)
	m3 := a.medir(c.ID, `{`+periodo+`,"percentual":20}`)
	l = a.medicoes(c.ID)
	if l.Resumo.MedidoAcumulado != 80000 || l.Resumo.PercentualMedido != 80 || l.Resumo.SaldoAMedir != 20000 ||
		l.Resumo.Rascunhos != 1 || *l.Itens[1].SituacaoDaConta != "PENDENTE" {
		t.Fatalf("resumo: %+v", l.Resumo)
	}
	// o boletim traz o acumulado
	var boletim medicaoJSON
	a.ok(200, a.leitor, "GET", caminho+"/"+m2.ID, "", &boletim)
	if boletim.MedidoAntes != 30000 || boletim.MedidoAcumulado != 80000 || boletim.ValorDoContrato != 100000 ||
		boletim.Empresa.Nome != "Construtora Sol" || boletim.Empresa.Cnpj == nil || *boletim.Empresa.Cnpj != "11.222.333/0001-81" {
		t.Fatalf("boletim: %+v", boletim)
	}
	a.ok(204, a.a, "DELETE", caminho+"/"+m3.ID, "", nil)
	a.erro(404, "CONTRATOS.MEDICAO_NAO_ENCONTRADA", a.leitor, "GET", caminho+"/"+m3.ID, "")
	a.regra("CONTRATOS.MEDICAO_NAO_APROVADA", "A medição 4 ainda está em rascunho: para desistir dela, exclua.", a.a,
		"POST", caminho+"/"+a.medir(c.ID, `{`+periodo+`,"valor":1}`).ID+"/cancelar", "")

	// mudar a forma de cobrar com medições não pode
	a.regra("CONTRATOS.CONTRATO_COM_MEDICOES", "O contrato 1 tem medições. Exclua as em rascunho e cancele as "+
		"aprovadas antes de mudar a forma de cobrar.", a.a, "PUT", "/"+c.ID,
		`{"tipo":"CLIENTE","titulo":"Reforma da escola","parte":{"nome":"Prefeitura"},"valor":100000,`+
			`"dataInicio":"2026-11-01","comoCobra":"PARCELAS"}`)
	// a edição sem "comoCobra" (front antigo) mantém a medição e a retenção
	a.ok(200, a.a, "PUT", "/"+c.ID, `{"tipo":"CLIENTE","titulo":"Reforma da escola","parte":{"nome":"Prefeitura"},`+
		`"valor":100000,"dataInicio":"2026-11-01","centroDeCustoId":"`+centro+`"}`, nil)
	if l = a.medicoes(c.ID); l.Resumo.RetencaoPercentual != 5 {
		t.Fatalf("edição sem como cobra: %+v", l.Resumo)
	}

	// cancelar: a conta pendente é cancelada e a medição sai do acumulado; a paga não deixa
	var cancelada medicaoJSON
	a.ok(200, a.a, "POST", caminho+"/"+m1.ID+"/cancelar", "", &cancelada)
	if cancelada.Situacao != Cancelada || *cancelada.SituacaoDaConta != "CANCELADO" {
		t.Fatalf("cancelada: %+v", cancelada)
	}
	a.ok(200, a.a, "POST", caminho+"/"+m1.ID+"/cancelar", "", nil)
	if l = a.medicoes(c.ID); l.Resumo.MedidoAcumulado != 50000 {
		t.Fatalf("depois de cancelar: %+v", l.Resumo)
	}
	l2 := a.medicoes(c.ID).Itens[1]
	a.financeiro.pagar(a.empresaA, *l2.ContaID)
	a.regra("CONTRATOS.MEDICAO_PAGA", "A conta da medição 2 já foi paga no Financeiro, então a medição não pode mais "+
		"ser cancelada. Para corrigir o valor, registre a diferença na próxima medição.", a.a, "POST",
		caminho+"/"+m2.ID+"/cancelar", "")

	// o histórico do contrato registra a aprovação e o cancelamento
	var historico []struct {
		Tipo      string `json:"tipo"`
		Descricao string `json:"descricao"`
	}
	a.ok(200, a.leitor, "GET", "/"+c.ID+"/alteracoes", "", &historico)
	descricoes := map[string]string{}
	for _, h := range historico {
		descricoes[h.Descricao] = h.Tipo
	}
	if len(historico) != 3 || descricoes["Medição 1 aprovada: R$ 30.000,00 (líquido R$ 28.500,00)"] != MedicaoAprovada ||
		descricoes["Medição 1 cancelada: R$ 30.000,00"] != MedicaoCancelada {
		t.Fatalf("histórico: %+v", historico)
	}

	// outra empresa não vê; o leitor não aprova
	a.erro(404, "CONTRATOS.CONTRATO_NAO_ENCONTRADO", a.b, "GET", caminho, "")
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", caminho+"/"+m1.ID+"/aprovar", "")
}

func TestMedicaoComFornecedorESemFinanceiro(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, `{"tipo":"FORNECEDOR","titulo":"Empreitada","parte":{"nome":"Construtora"},"valor":1000,`+
		`"dataInicio":"2026-11-01","comoCobra":"MEDICAO"}`)
	m := a.medir(c.ID, `{`+periodo+`,"valor":400}`)
	var aprovada medicaoJSON
	a.ok(200, a.a, "POST", "/"+c.ID+"/medicoes/"+m.ID+"/aprovar", "", &aprovada)
	if len(a.financeiro.medicoesLancadas) != 1 || a.financeiro.medicoesLancadas[0].Receita ||
		a.financeiro.medicoesLancadas[0].Centavos != 40_000 {
		t.Fatalf("a pagar: %+v", a.financeiro.medicoesLancadas)
	}

	// sem o Financeiro, a aprovação só congela
	a.licencas.ligar(ModuloFinanceiro, false)
	m = a.medir(c.ID, `{`+periodo+`,"valor":100}`)
	a.ok(200, a.a, "POST", "/"+c.ID+"/medicoes/"+m.ID+"/aprovar", "", &aprovada)
	if aprovada.Situacao != Aprovada || aprovada.ContaID != nil || len(a.financeiro.medicoesLancadas) != 1 {
		t.Fatalf("sem financeiro: %+v", aprovada)
	}
	a.licencas.ligar(ModuloFinanceiro, true)

	// parceiro: o tipo da conta é obrigatório
	parceiro := a.criar(a.a, `{"tipo":"PARCEIRO","titulo":"x","parte":{"nome":"y"},"valor":1000,`+
		`"dataInicio":"2026-11-01","comoCobra":"MEDICAO"}`)
	m = a.medir(parceiro.ID, `{`+periodo+`,"valor":100}`)
	a.regra("CONTRATOS.TIPO_OBRIGATORIO", "Informe se as contas do contrato são a receber (RECEITA) ou a pagar (DESPESA).",
		a.a, "POST", "/"+parceiro.ID+"/medicoes/"+m.ID+"/aprovar", "")
	a.ok(200, a.a, "POST", "/"+parceiro.ID+"/medicoes/"+m.ID+"/aprovar", `{"tipo":"RECEITA"}`, nil)

	// excluir o contrato sem contas leva as medições junto
	semConta := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"valor":1000,`+
		`"dataInicio":"2026-11-01","comoCobra":"MEDICAO"}`)
	a.medir(semConta.ID, `{`+periodo+`,"valor":100}`)
	a.ok(204, a.a, "DELETE", "/"+semConta.ID, "", nil)
	if itens, _ := a.m.doTipo(t.Context(), tenant.DaRotina(a.empresaA), "MEDICAO#"+semConta.ID+"#", false); len(itens) != 0 {
		t.Fatalf("medições ficaram: %d", len(itens))
	}
}

// Aprovações do mesmo contrato ao mesmo tempo não passam juntas do valor.
func TestAprovarAoMesmoTempo(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"valor":1000,"dataInicio":"2026-11-01",`+
		`"comoCobra":"MEDICAO"}`)
	ids := []string{a.medir(c.ID, `{`+periodo+`,"valor":600}`).ID, a.medir(c.ID, `{`+periodo+`,"valor":600}`).ID}
	var wg sync.WaitGroup
	codigos := make([]int, 4)
	for i := range codigos {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codigos[i] = a.chamar(a.a, "POST", "/"+c.ID+"/medicoes/"+ids[i%2]+"/aprovar", "").Code
		}()
	}
	wg.Wait()
	l := a.medicoes(c.ID)
	if l.Resumo.MedidoAcumulado != 600 || len(a.financeiro.medicoesLancadas) != 1 {
		t.Fatalf("ao mesmo tempo: %v %+v %d", codigos, l.Resumo, len(a.financeiro.medicoesLancadas))
	}
}

func TestVisaoGeral(t *testing.T) {
	a := montar(t, nil)
	criar := func(corpo string) contratoJSON {
		return a.criar(a.a, `{"parte":{"nome":"p"},"titulo":"t",`+corpo+`}`)
	}
	// hoje é 07/12/2026
	criar(`"tipo":"CLIENTE","valor":1000,"periodicidade":"MENSAL","dataInicio":"2026-01-01","dataFim":"2026-12-31"`)
	criar(`"tipo":"CLIENTE","valor":3000,"periodicidade":"TRIMESTRAL","dataInicio":"2026-11-01"`)
	criar(`"tipo":"FORNECEDOR","valor":1200,"periodicidade":"ANUAL","dataInicio":"2026-11-01","dataFim":"2027-01-25"`)
	criar(`"tipo":"CLIENTE","valor":5000,"dataInicio":"2026-11-01"`)
	criar(`"tipo":"CLIENTE","valor":999,"periodicidade":"MENSAL","dataInicio":"2027-02-01"`)
	medicao := criar(`"tipo":"CLIENTE","valor":10000,"periodicidade":"MENSAL","dataInicio":"2026-11-01","comoCobra":"MEDICAO"`)
	a.medir(medicao.ID, `{`+periodo+`,"valor":100}`)
	a.medir(medicao.ID, `{`+periodo+`,"valor":100}`)
	encerrado := criar(`"tipo":"FORNECEDOR","valor":700,"periodicidade":"MENSAL","dataInicio":"2026-01-01","dataFim":"2026-12-20"`)
	a.ok(200, a.a, "POST", "/"+encerrado.ID+"/encerrar", `{"data":"2026-12-01"}`, nil)
	criar(`"tipo":"FORNECEDOR","valor":500,"periodicidade":"MENSAL","dataInicio":"2026-11-01","dataFim":"2027-03-01"`)
	// outra empresa não entra
	a.criar(a.b, `{"tipo":"CLIENTE","titulo":"t","parte":{"nome":"p"},"valor":1,"periodicidade":"MENSAL","dataInicio":"2026-11-01"}`)

	rec := a.ok(200, a.leitor, "GET", "/visao-geral", "", nil)
	esperado := `{"ativos":6,"mensalAReceber":2000.00,"mensalAPagar":600.00,"vencem":[{"dias":30,"quantidade":1},` +
		`{"dias":60,"quantidade":2},{"dias":90,"quantidade":3}],"reajustesParaAplicar":1,"medicoesEmRascunho":2,` +
		`"contratosComRascunho":1}`
	if corpo(rec) != esperado {
		t.Fatalf("visão geral:\n%s\nesperava\n%s", corpo(rec), esperado)
	}

	// os filtros da lista batem com os números
	total := func(consulta string) int64 {
		var p Pagina[contratoJSON]
		a.ok(200, a.leitor, "GET", "?"+consulta, "", &p)
		return p.TotalItens
	}
	for consulta, n := range map[string]int64{"ativos=true": 6, "venceEmDias=30": 1, "venceEmDias=60": 2,
		"venceEmDias=90": 3, "reajusteParaAplicar=true": 1, "medicoesEmRascunho=true": 1, "comoCobra=MEDICAO": 1,
		"ativos=true&tipo=FORNECEDOR": 2} {
		if got := total(consulta); got != n {
			t.Fatalf("%s: %d, esperava %d", consulta, got, n)
		}
	}
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.leitor, "GET", "?venceEmDias=0", "")
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.leitor, "GET", "?ativos=talvez", "")
}
