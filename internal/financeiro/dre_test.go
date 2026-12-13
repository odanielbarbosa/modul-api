package financeiro

import "testing"

type dreDeTeste struct {
	Meses    []string `json:"meses"`
	Receitas []struct {
		Categoria string    `json:"categoria"`
		Valores   []float64 `json:"valores"`
		Total     float64   `json:"total"`
	} `json:"receitas"`
	Despesas []struct {
		Categoria string    `json:"categoria"`
		Valores   []float64 `json:"valores"`
		Total     float64   `json:"total"`
	} `json:"despesas"`
	TotalReceitas []float64 `json:"totalReceitas"`
	TotalDespesas []float64 `json:"totalDespesas"`
	Resultado     []float64 `json:"resultado"`
	Totais        struct {
		Receitas  float64 `json:"receitas"`
		Despesas  float64 `json:"despesas"`
		Resultado float64 `json:"resultado"`
	} `json:"totais"`
}

func TestDRE(t *testing.T) {
	a := montar(t, nil) // hoje = 2026-12-07
	a.lancar(a.a, `{"tipo":"RECEITA","descricao":"Medição","valor":1000,"categoria":"Obras","dataVencimento":"2026-11-10"}`)
	// competência em outubro, vencendo em dezembro: conta em outubro
	a.lancar(a.a, `{"tipo":"RECEITA","descricao":"Medição antiga","valor":400,"categoria":"Obras","dataVencimento":"2026-12-15","competencia":"2026-10"}`)
	a.lancar(a.a, `{"tipo":"DESPESA","descricao":"Cimento","valor":300,"categoria":"Material","dataVencimento":"2026-11-05","desconto":50}`)
	a.lancar(a.a, `{"tipo":"DESPESA","descricao":"Areia","valor":100,"categoria":"Material","dataVencimento":"2026-12-05"}`)
	cancelada := a.lancar(a.a, `{"tipo":"DESPESA","descricao":"Errada","valor":999,"categoria":"Material","dataVencimento":"2026-11-05"}`)
	a.ok(200, a.a, "POST", "/contas/"+cancelada.ID+"/cancelar", "", nil)
	a.lancar(a.a, `{"tipo":"DESPESA","descricao":"Fora","valor":77,"categoria":"Material","dataVencimento":"2027-02-05"}`)
	// recorrente: a projeção de dezembro entra
	a.ok(201, a.a, "POST", "/contas-recorrentes", `{"tipo":"DESPESA","valor":120,"descricao":"Internet","categoria":"Utilidades",`+
		`"periodicidade":"MENSAL","dataBase":"2026-12-20","vigenciaInicio":"2026-12-01"}`, nil)
	// cartão: a compra conta, a fatura não
	cartao := a.criarConta(a.a, `{"nome":"Nubank","tipo":"CARTAO_CREDITO","diaFechamento":10,"diaVencimento":20}`)
	a.ok(201, a.a, "POST", "/cartoes/"+cartao.ID+"/compras", `{"descricao":"Gasolina","valor":60,"data":"2026-11-20","categoria":"Combustível"}`, nil)

	var d dreDeTeste
	a.ok(200, a.leitor, "GET", "/contas/dre?inicio=2026-10&fim=2026-12", "", &d)
	if len(d.Meses) != 3 || d.Meses[0] != "2026-10" || d.Meses[2] != "2026-12" {
		t.Fatalf("meses: %+v", d.Meses)
	}
	if len(d.Receitas) != 1 || d.Receitas[0].Categoria != "Obras" || d.Receitas[0].Valores[0] != 400 ||
		d.Receitas[0].Valores[1] != 1000 || d.Receitas[0].Total != 1400 {
		t.Fatalf("receitas: %+v", d.Receitas)
	}
	despesas := map[string][]float64{}
	for _, l := range d.Despesas {
		despesas[l.Categoria] = l.Valores
	}
	if len(d.Despesas) != 3 || d.Despesas[0].Categoria != "Material" ||
		despesas["Material"][1] != 250 || despesas["Material"][2] != 100 ||
		despesas["Utilidades"][2] != 120 || despesas["Combustível"][1] != 60 {
		t.Fatalf("despesas: %+v", d.Despesas)
	}
	if d.Resultado[0] != 400 || d.Resultado[1] != 690 || d.Resultado[2] != -220 ||
		d.Totais.Receitas != 1400 || d.Totais.Despesas != 530 || d.Totais.Resultado != 870 {
		t.Fatalf("resultado: %+v %+v", d.Resultado, d.Totais)
	}
	// por centro de custo: só as dele
	centro := a.criarCentroDeCusto(a.a, "Casa")
	a.lancar(a.a, `{"tipo":"RECEITA","descricao":"Sinal","valor":50,"categoria":"Obras","dataVencimento":"2026-11-01","centroDeCustoId":"`+centro+`"}`)
	a.ok(200, a.a, "GET", "/contas/dre?inicio=2026-11&fim=2026-11&centroDeCustoId="+centro, "", &d)
	if d.Totais.Receitas != 50 || d.Totais.Despesas != 0 || len(d.Despesas) != 0 {
		t.Fatalf("do centro: %+v", d)
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/contas/dre?inicio=2026-01&fim=2027-01", "")
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/contas/dre?inicio=2026-12&fim=2026-11", "")
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/contas/dre?fim=2026-11", "")
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/contas/dre?inicio=2026-13&fim=2026-12", "")
	a.ok(200, a.b, "GET", "/contas/dre?inicio=2026-10&fim=2026-12", "", &d)
	if d.Totais.Receitas != 0 || len(d.Receitas) != 0 {
		t.Fatalf("outra empresa: %+v", d)
	}
}
