package orcamentos

import (
	"strings"
	"testing"
)

func TestExigirSemContratoNemObra(t *testing.T) {
	casos := map[string]struct {
		o    Orcamento
		quer string
	}{
		"livre":               {Orcamento{}, ""},
		"com contrato":        {Orcamento{ContratoID: "c"}, "ORCAMENTOS.ORCAMENTO_COM_CONTRATO: Este orçamento já virou contrato e não pode ser excluído."},
		"com obra":            {Orcamento{CentroDeCustoID: "o"}, "ORCAMENTOS.ORCAMENTO_COM_OBRA: Este orçamento já abriu a obra no Financeiro e não pode ser excluído."},
		"com contrato e obra": {Orcamento{ContratoID: "c", CentroDeCustoID: "o"}, "ORCAMENTOS.ORCAMENTO_COM_CONTRATO: Este orçamento já virou contrato e não pode ser excluído."},
	}
	for nome, c := range casos {
		veio := ""
		if err := c.o.exigirSemContratoNemObra("pode ser excluído"); err != nil {
			veio = err.Error()
		}
		if veio != c.quer {
			t.Errorf("%s: %q", nome, veio)
		}
	}
}

// Com a obra aberta (sem contrato) ou com o contrato, o orçamento não é excluído nem muda de etapa ou de valor; o resto
// dele continua editável.
func TestOrcamentoComObraOuContratoFicaTravado(t *testing.T) {
	a := montar(t)
	ganho := func() orcamentoJSON {
		o := a.criar(a.a, corpoBasico)
		a.ok(200, a.a, "POST", "/"+o.ID+"/etapa", etapa(Ganho, 0, ""), &o)
		return o
	}
	for codigo, virar := range map[string]string{
		"ORCAMENTOS.ORCAMENTO_COM_OBRA":     "/obra",
		"ORCAMENTOS.ORCAMENTO_COM_CONTRATO": "/contrato",
	} {
		o := ganho()
		a.ok(200, a.a, "POST", "/"+o.ID+virar, `{"versao":1}`, nil)
		a.erro(422, codigo, a.a, "DELETE", "/"+o.ID, "")
		a.erro(422, codigo, a.a, "POST", "/"+o.ID+"/etapa", etapa(EmNegociacao, 2, ""))
		outroValor := strings.Replace(corpoComVersao(corpoBasico, 2), `"itens":[`,
			`"itens":[{"descricao":"A mais","quantidade":1,"valorUnitario":10},`, 1)
		a.erro(422, codigo, a.a, "PUT", "/"+o.ID, outroValor)
		a.ok(200, a.a, "PUT", "/"+o.ID, corpoComVersao(corpoBasico, 2), nil)
	}
}
