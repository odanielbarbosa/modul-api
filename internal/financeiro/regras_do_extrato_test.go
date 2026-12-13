package financeiro

import (
	"strings"
	"testing"
)

type regraDeTeste struct {
	ID                string  `json:"id"`
	Texto             string  `json:"texto"`
	Tipo              string  `json:"tipo"`
	Categoria         string  `json:"categoria"`
	CentroDeCustoNome *string `json:"centroDeCustoNome"`
	Versao            int64   `json:"versao"`
}

type linhaComRegra struct {
	Descricao string        `json:"descricao"`
	Regra     *regraDeTeste `json:"regra"`
}

func TestRegrasDoExtrato(t *testing.T) {
	a := montar(t, nil)
	banco := a.criarConta(a.a, `{"nome":"Banco do Brasil","saldoInicial":1000}`)
	centro := a.criarCentroDeCusto(a.a, "Escritório")
	a.lancar(a.a, `{"tipo":"DESPESA","valor":42.90,"descricao":"Tarifa já lançada","categoria":"Banco","dataVencimento":"2026-12-06"}`)

	var tarifa, posto regraDeTeste
	a.ok(201, a.a, "POST", "/extrato/regras", `{"texto":"  tarifa ","tipo":"despesa","categoria":"Tarifas bancárias"}`, &tarifa)
	if tarifa.Texto != "tarifa" || tarifa.Tipo != "DESPESA" || tarifa.Categoria != "Tarifas bancárias" {
		t.Fatalf("criar: %+v", tarifa)
	}
	a.ok(201, a.a, "POST", "/extrato/regras", `{"texto":"Posto Ipiranga","tipo":"DESPESA","categoria":"Combustível",`+
		`"centroDeCustoId":"`+centro+`"}`, &posto)
	if posto.CentroDeCustoNome == nil || *posto.CentroDeCustoNome != "Escritório" {
		t.Fatalf("centro: %+v", posto)
	}
	// texto mais curto e genérico: perde para o mais longo
	a.ok(201, a.a, "POST", "/extrato/regras", `{"texto":"posto","tipo":"DESPESA","categoria":"Outros"}`, nil)
	a.erro(409, "FINANCEIRO.REGRA_DO_EXTRATO_JA_EXISTE", a.a, "POST", "/extrato/regras", `{"texto":"TARIFÁ","tipo":"DESPESA","categoria":"X"}`)
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/extrato/regras", `{"texto":"x","tipo":"DESPESA","categoria":"X"}`)
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/extrato/regras", `{"texto":"abc","categoria":"X"}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/extrato/regras", `{"texto":"abc","tipo":"DESPESA","categoria":"X"}`)

	caminho := "/contas-bancarias/" + banco.ID + "/extrato"
	a.enviar(a.a, caminho, "extrato.ofx", extratoOFX(
		trn("B1", "20261206", "-42.90", "TARIFA PACOTE"),
		trn("B2", "20261207", "-15.00", "TARIFA DOC"),
		trn("B3", "20261207", "-250.00", "POSTO IPIRANGA CENTRO"),
		trn("B4", "20261208", "15.00", "ESTORNO TARIFA"),
	))
	var linhas []linhaComRegra
	a.ok(200, a.leitor, "GET", caminho, "", &linhas)
	regraDe := func(texto string) *regraDeTeste {
		for _, l := range linhas {
			if strings.Contains(l.Descricao, texto) {
				return l.Regra
			}
		}
		t.Fatalf("sem linha %s", texto)
		return nil
	}
	if regraDe("TARIFA PACOTE") != nil {
		t.Fatal("linha com conta parecida (sugestão) não leva regra")
	}
	if r := regraDe("TARIFA DOC"); r == nil || r.Categoria != "Tarifas bancárias" {
		t.Fatalf("tarifa: %+v", r)
	}
	if r := regraDe("POSTO IPIRANGA"); r == nil || r.ID != posto.ID {
		t.Fatalf("posto (a mais longa vence): %+v", r)
	}
	if regraDe("ESTORNO") != nil {
		t.Fatal("entrada não bate em regra de saída")
	}

	// renomear a categoria vale para a regra; editar e excluir
	var lista []regraDeTeste
	a.ok(200, a.leitor, "GET", "/extrato/regras", "", &lista)
	if len(lista) != 3 || lista[0].Texto != "posto" {
		t.Fatalf("lista: %+v", lista)
	}
	a.ok(200, a.a, "PUT", "/extrato/regras/"+tarifa.ID, `{"texto":"tarifa","tipo":"DESPESA","categoria":"Banco","versao":0}`, &tarifa)
	if tarifa.Categoria != "Banco" || tarifa.Versao != 1 {
		t.Fatalf("editar: %+v", tarifa)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/extrato/regras/"+tarifa.ID, `{"texto":"tarifa","tipo":"DESPESA","categoria":"Banco","versao":0}`)
	a.ok(204, a.a, "DELETE", "/extrato/regras/"+tarifa.ID, "", nil)
	a.erro(404, "FINANCEIRO.REGRA_DO_EXTRATO_NAO_ENCONTRADA", a.a, "DELETE", "/extrato/regras/"+tarifa.ID, "")
	a.erro(404, "FINANCEIRO.REGRA_DO_EXTRATO_NAO_ENCONTRADA", a.b, "DELETE", "/extrato/regras/"+posto.ID, "")
}
