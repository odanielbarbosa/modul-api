package financeiro

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

type respostaDoLoteNoTeste struct {
	Contas []contaComComplementos `json:"contas"`
	Falhas []falhaDoLote          `json:"falhas"`
}

func TestAcoesEmLote(t *testing.T) {
	a := montar(t, nil)
	nova := func(desc string) string {
		var c contaComComplementos
		a.ok(201, a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":100,"descricao":"`+desc+`","categoria":"Material",`+
			`"dataVencimento":"2026-12-10","desconto":10}`, &c)
		return c.ID
	}
	c1, c2, c3 := nova("Areia"), nova("Brita"), nova("Cal")
	a.ok(200, a.a, "POST", "/contas/"+c3+"/pagar", "", nil)
	sumida := uuid.NewString()

	var r respostaDoLoteNoTeste
	a.ok(200, a.a, "POST", "/contas/lote/pagar", `{"ids":["`+c1+`","`+c2+`","`+c3+`","`+sumida+`","`+c1+`"],`+
		`"dataPagamento":"2026-12-05","formaDePagamento":"PIX"}`, &r)
	if len(r.Contas) != 2 || len(r.Falhas) != 2 {
		t.Fatalf("lote: %+v", r)
	}
	for _, c := range r.Contas {
		if c.Situacao != "PAGO" || *c.FormaDePagamento != "PIX" || c.ValorLiquido != 90 {
			t.Fatalf("paga: %+v", c)
		}
	}
	if r.Falhas[0].ID != c3 || r.Falhas[0].Codigo != "FINANCEIRO.CONTA_JA_PAGA" ||
		r.Falhas[1].Codigo != "FINANCEIRO.CONTA_NAO_ENCONTRADA" {
		t.Fatalf("falhas: %+v", r.Falhas)
	}

	c4 := nova("Tijolo")
	a.ok(200, a.a, "POST", "/contas/lote/cancelar", `{"ids":["`+c4+`","`+c1+`"]}`, &r)
	if len(r.Contas) != 1 || r.Contas[0].Situacao != "CANCELADO" || len(r.Falhas) != 1 {
		t.Fatalf("cancelar: %+v", r)
	}

	// limites e validação
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/contas/lote/pagar", `{"ids":[]}`)
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "POST", "/contas/lote/pagar", `{"ids":["x"]}`)
	muitos := make([]string, 101)
	for i := range muitos {
		muitos[i] = `"` + uuid.NewString() + `"`
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/contas/lote/cancelar", `{"ids":[`+strings.Join(muitos, ",")+`]}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/contas/lote/pagar", `{"ids":["`+c2+`"]}`)
	// outra empresa não enxerga
	a.ok(200, a.b, "POST", "/contas/lote/cancelar", `{"ids":["`+c2+`"]}`, &r)
	if len(r.Falhas) != 1 || r.Falhas[0].Codigo != "FINANCEIRO.CONTA_NAO_ENCONTRADA" {
		t.Fatalf("outra empresa: %+v", r)
	}

	// exportar só os selecionados
	rec := a.ok(200, a.a, "GET", "/contas/exportar?ids="+c1+","+c4, "", nil)
	if strings.Count(rec.Body.String(), "\r\n") != 3 || !strings.Contains(rec.Body.String(), "Areia") ||
		strings.Contains(rec.Body.String(), "Brita") {
		t.Fatalf("exportar: %s", rec.Body.String())
	}
}

func TestFiltrosSalvos(t *testing.T) {
	a := montar(t, nil)
	if rec := a.ok(200, a.leitor, "GET", "/contas/filtros-salvos", "", nil); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("vazio: %s", rec.Body.String())
	}
	a.ok(200, a.leitor, "PUT", "/contas/filtros-salvos",
		`{"filtros":[{"nome":"  Pix   do mês ","valores":{"formaDePagamento":"PIX","situacao":""}}]}`, nil)
	rec := a.ok(200, a.leitor, "GET", "/contas/filtros-salvos", "", nil)
	if strings.TrimSpace(rec.Body.String()) != `[{"nome":"Pix do mês","valores":{"formaDePagamento":"PIX"}}]` {
		t.Fatalf("salvo: %s", rec.Body.String())
	}
	// é de cada pessoa
	if rec := a.ok(200, a.a, "GET", "/contas/filtros-salvos", "", nil); strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("outra pessoa: %s", rec.Body.String())
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.leitor, "PUT", "/contas/filtros-salvos",
		`{"filtros":[{"nome":"A","valores":{}},{"nome":"a","valores":{}}]}`)
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.leitor, "PUT", "/contas/filtros-salvos",
		`{"filtros":[{"nome":"","valores":{}}]}`)
}
