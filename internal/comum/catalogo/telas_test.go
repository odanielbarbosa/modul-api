package catalogo

import (
	"strings"
	"testing"
)

func acessos(lista ...string) map[string]bool {
	m := map[string]bool{}
	for _, a := range lista {
		m[a] = true
	}
	return m
}

// O código da tela é o caminho do menu do front em maiúsculas (o front esconde abas sem pedir o catálogo).
func TestCodigoDaTelaEhOCaminho(t *testing.T) {
	for recurso, telas := range telasDoRecurso {
		vistos := map[string]bool{}
		for _, tela := range telas {
			if tela.Codigo != strings.ToUpper(strings.ReplaceAll(tela.Caminho, "-", "_")) {
				t.Errorf("%s: código %s não bate com o caminho %s", recurso, tela.Codigo, tela.Caminho)
			}
			if vistos[tela.Codigo] || tela.Rotulo == "" || len(tela.Rotas) == 0 {
				t.Errorf("%s: tela %s repetida, sem rótulo ou sem rotas", recurso, tela.Codigo)
			}
			vistos[tela.Codigo] = true
		}
	}
}

func TestAcessoDeTela(t *testing.T) {
	if r, tela, op, ok := AcessoDeTela("FINANCEIRO.CONTAS_EDITAR"); !ok || r != "FINANCEIRO" || tela != "CONTAS" || op != Editar {
		t.Fatalf("contas: %s %s %s %v", r, tela, op, ok)
	}
	for _, a := range []string{"FINANCEIRO.NAO_EXISTE_EDITAR", "FINANCEIRO.CONTAS", "FINANCEIRO_EDITAR", "USUARIOS.X_EDITAR", ""} {
		if _, _, _, ok := AcessoDeTela(a); ok {
			t.Errorf("%q valeu", a)
		}
	}
	if !AcessoValido("ESTOQUE.SALDOS_VISUALIZAR") || AcessoValido("ESTOQUE.SALDOS_APAGAR") {
		t.Fatal("AcessoValido com tela")
	}
}

func TestPodeUsarRota(t *testing.T) {
	modulo := acessos("FINANCEIRO_VISUALIZAR", "FINANCEIRO_EDITAR")
	contas := acessos("FINANCEIRO_VISUALIZAR", "FINANCEIRO_EDITAR", "FINANCEIRO.CONTAS_EDITAR", "FINANCEIRO.CONTAS_VISUALIZAR",
		"FINANCEIRO.CATEGORIAS_VISUALIZAR")
	casos := []struct {
		nome    string
		acessos map[string]bool
		caminho string
		leitura bool
		pode    bool
	}{
		{"sem personalizar vale o módulo", modulo, "/financeiro/categorias", false, true},
		{"fora de módulo com telas", contas, "/usuarios", false, true},
		{"outro módulo sem personalizar", contas, "/estoque/materiais", false, true},
		{"tela com editar", contas, "/financeiro/contas/123/pagar", false, true},
		{"tela com editar lê", contas, "/financeiro/contas", true, true},
		{"subrota da tela", contas, "/financeiro/contas/1/comprovantes/2", true, true},
		{"tela só de ver não grava", contas, "/financeiro/categorias", false, false},
		{"tela só de ver lê", contas, "/financeiro/categorias", true, true},
		{"tela sem acesso", contas, "/financeiro/contas-bancarias/1", true, false},
		{"leitura usada pela tela", contas, "/financeiro/contas-bancarias", true, true},
		{"usada não grava", contas, "/financeiro/contas-bancarias", false, false},
		{"prefixo mais longo: resumo", contas, "/financeiro/contas/fluxo-de-caixa", true, false},
		{"livre", acessos("FINANCEIRO_VISUALIZAR", "FINANCEIRO.CATEGORIAS_VISUALIZAR"), "/financeiro/avisos/meu", false, true},
		{"rota sem tela pede a operação", acessos("FINANCEIRO.CATEGORIAS_VISUALIZAR"), "/financeiro/nova-rota", false, false},
		{"rota sem tela com editar", contas, "/financeiro/nova-rota", false, true},
		{"rota sem tela lê", acessos("FINANCEIRO.CATEGORIAS_VISUALIZAR"), "/financeiro/nova-rota", true, true},
		{"contratos inteiro", acessos("CONTRATOS.CONTRATOS_VISUALIZAR"), "/contratos/1/anexos", true, true},
		{"contratos só ver", acessos("CONTRATOS.CONTRATOS_VISUALIZAR"), "/contratos/1/anexos", false, false},
		{"estoque detalhe usado", acessos("ESTOQUE.MOVIMENTACOES_EDITAR"), "/estoque/materiais/9", true, true},
		{"estoque grava outra tela", acessos("ESTOQUE.MOVIMENTACOES_EDITAR"), "/estoque/materiais", false, false},
	}
	for _, c := range casos {
		if got := PodeUsarRota(c.acessos, c.caminho, c.leitura); got != c.pode {
			t.Errorf("%s: %s leitura=%v = %v", c.nome, c.caminho, c.leitura, got)
		}
	}
}
