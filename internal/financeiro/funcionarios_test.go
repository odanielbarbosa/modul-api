package financeiro

import "testing"

func TestFuncionarios(t *testing.T) {
	a := montar(t, nil) // hoje = 2026-12-07
	var f struct {
		ID       string   `json:"id"`
		Tipo     string   `json:"tipo"`
		Funcao   *string  `json:"funcao"`
		ChavePix *string  `json:"chavePix"`
		Salario  *float64 `json:"salario"`
		Diaria   *float64 `json:"diaria"`
	}
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"João Pedreiro","tipo":"FUNCIONARIO","documento":"529.982.247-25",`+
		`"funcao":"Pedreiro","chavePix":"joao@pix.com","diaria":180}`, &f)
	if f.Tipo != "FUNCIONARIO" || *f.Funcao != "Pedreiro" || *f.ChavePix != "joao@pix.com" || f.Salario != nil || *f.Diaria != 180 {
		t.Fatalf("funcionário: %+v", f)
	}
	var fornecedor struct {
		ID     string  `json:"id"`
		Funcao *string `json:"funcao"`
	}
	// fora do funcionário, os campos dele não ficam
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Depósito","tipo":"FORNECEDOR","funcao":"x","salario":10}`, &fornecedor)
	if fornecedor.Funcao != nil {
		t.Fatalf("fornecedor com função: %+v", fornecedor)
	}
	conta := func(desc, venc, extra string) string {
		var c struct {
			ID string `json:"id"`
		}
		a.ok(201, a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":180,"descricao":"`+desc+`","categoria":"Diárias",`+
			`"dataVencimento":"`+venc+`","fornecedorOuClienteId":"`+f.ID+`"`+extra+`}`, &c)
		return c.ID
	}
	c1 := conta("Diária 01/12", "2026-12-01", "")
	c2 := conta("Diária 02/12", "2026-12-02", `,"acrescimo":20`)
	conta("Diária futura", "2026-12-20", "")
	a.ok(200, a.a, "POST", "/contas/"+c1+"/pagar", `{"dataPagamento":"2026-12-01"}`, nil)
	a.ok(200, a.a, "POST", "/contas/"+c2+"/pagar", `{"dataPagamento":"2026-12-03"}`, nil)

	// listas: o tipo FORNECEDOR não traz o funcionário; sem tipo traz; funcionarios=false tira
	total := func(q string) int {
		var p struct {
			TotalItens int `json:"totalItens"`
		}
		a.ok(200, a.leitor, "GET", "/fornecedores-e-clientes"+q, "", &p)
		return p.TotalItens
	}
	if total("") != 2 || total("?tipo=FORNECEDOR") != 1 || total("?tipo=FUNCIONARIO") != 1 || total("?funcionarios=false") != 1 ||
		total("?tipo=AMBOS") != 1 {
		t.Fatalf("listas: %d %d %d %d %d", total(""), total("?tipo=FORNECEDOR"), total("?tipo=FUNCIONARIO"), total("?funcionarios=false"), total("?tipo=AMBOS"))
	}

	var pagos []struct {
		FuncionarioID   string  `json:"funcionarioId"`
		Total           float64 `json:"total"`
		Quantidade      int     `json:"quantidade"`
		UltimoPagamento *string `json:"ultimoPagamento"`
	}
	a.ok(200, a.leitor, "GET", "/fornecedores-e-clientes/pagamentos-a-funcionarios?inicio=2026-12-01&fim=2026-12-31", "", &pagos)
	if len(pagos) != 1 || pagos[0].Total != 380 || pagos[0].Quantidade != 2 || *pagos[0].UltimoPagamento != "2026-12-03" {
		t.Fatalf("pagamentos: %+v", pagos)
	}
	a.ok(200, a.leitor, "GET", "/fornecedores-e-clientes/pagamentos-a-funcionarios?inicio=2026-12-02&fim=2026-12-02", "", &pagos)
	if len(pagos) != 1 || pagos[0].Total != 0 || pagos[0].UltimoPagamento != nil {
		t.Fatalf("sem pagamento: %+v", pagos)
	}
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/fornecedores-e-clientes/pagamentos-a-funcionarios?inicio=2026-12-01", "")
	a.erro(422, "FINANCEIRO.VALOR_INVALIDO", a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Zé","tipo":"FUNCIONARIO","salario":-1}`)
}
