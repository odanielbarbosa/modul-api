package plataforma

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Acesso personalizado por tela: o catálogo lista as telas, o administrador concede, a API aplica nas rotas e
// quem não tem tela nenhuma do módulo continua com o módulo inteiro.
func TestAcessoPorTela(t *testing.T) {
	a, _, ana, beto := duasEmpresas(t)

	rec := a.chamar(pedido{metodo: "GET", caminho: "/acessos/catalogo", token: ana.Token})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"codigo":"FINANCEIRO.CAIXA_E_BANCOS_EDITAR"`) ||
		!strings.Contains(rec.Body.String(), `"caminho":"caixa-e-bancos"`) || !strings.Contains(rec.Body.String(), `"telas":[]`) {
		t.Fatalf("catálogo: %d %s", rec.Code, rec.Body.String())
	}

	// tela sem o módulo: recusado
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
		corpo: `{"nome":"Caio","email":"caio@alfa.com","senha":"senha-do-caio","acessos":["FINANCEIRO_VISUALIZAR","FINANCEIRO.CONTAS_EDITAR"]}`}); rec.Code != 422 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.ACESSO_DE_TELA_SEM_MODULO" {
		t.Fatalf("sem módulo: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
		corpo: `{"nome":"Caio","email":"caio@alfa.com","senha":"senha-do-caio","acessos":["FINANCEIRO.NADA_EDITAR"]}`}); codigo(t, rec) != "IDENTIDADE_ACESSO.ACESSO_NAO_CONCEDIVEL" {
		t.Fatalf("tela inexistente: %d %s", rec.Code, rec.Body.String())
	}

	// Bia: Financeiro só em Contas (editar) e Categorias (ver); EDITAR da tela implica VISUALIZAR
	bia := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia",
		"acessos":["FINANCEIRO_EDITAR","FINANCEIRO.CONTAS_EDITAR","FINANCEIRO.CATEGORIAS_VISUALIZAR","USUARIOS_EDITAR"]}`)
	if !slices.Contains(bia.Acessos, "FINANCEIRO.CONTAS_VISUALIZAR") || !slices.Contains(bia.Acessos, "FINANCEIRO_VISUALIZAR") {
		t.Fatalf("acessos normalizados: %v", bia.Acessos)
	}
	tokBia, _ := a.entrar("bia@alfa.com", "senha-da-bia")

	// a API aplica a tela antes da rota (aqui só a plataforma está montada: passou da tela = 404 da rota)
	for _, c := range []struct {
		metodo, caminho string
		status          int
	}{
		{"GET", "/financeiro/contas", 404},
		{"POST", "/financeiro/contas/1/pagar", 404},
		{"GET", "/financeiro/categorias", 404},
		{"POST", "/financeiro/categorias", 403},
		{"GET", "/financeiro/contas-bancarias/1/extrato", 403},
		{"GET", "/financeiro/contas/fluxo-de-caixa", 403},
		{"GET", "/financeiro/contas-bancarias", 404}, // a lista usada pelo formulário de contas
		{"GET", "/estoque/materiais", 404},           // outro módulo: sem personalizar
	} {
		rec := a.chamar(pedido{metodo: c.metodo, caminho: c.caminho, token: tokBia.Token})
		if rec.Code != c.status || (c.status == 403 && codigo(t, rec) != "COMUM.ACESSO_NEGADO") {
			t.Errorf("%s %s: %d %s", c.metodo, c.caminho, rec.Code, rec.Body.String())
		}
	}
	// sem personalizar: o módulo inteiro (como hoje)
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/financeiro/contas-bancarias/1/extrato", token: ana.Token}); rec.Code != 404 {
		t.Fatalf("admin sem personalizar: %d", rec.Code)
	}

	// quem tem acesso personalizado só concede as telas que tem
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: tokBia.Token,
		corpo: `{"nome":"Davi","email":"davi@alfa.com","senha":"senha-do-davi","acessos":["FINANCEIRO_VISUALIZAR","FINANCEIRO.RESUMO_VISUALIZAR"]}`}); rec.Code != 403 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.ACESSO_NAO_CONCEDIVEL" {
		t.Fatalf("concede tela que não tem: %d %s", rec.Code, rec.Body.String())
	}
	a.criarUsuarioPelaAPI(tokBia.Token, `{"nome":"Davi","email":"davi@alfa.com","senha":"senha-do-davi",
		"acessos":["FINANCEIRO_VISUALIZAR","FINANCEIRO.CATEGORIAS_VISUALIZAR"]}`)

	// isolamento: o admin da Beta não mexe nos acessos da Bia
	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/usuarios/" + bia.ID, token: beto.Token,
		corpo: `{"nome":"Bia","acessos":["FINANCEIRO_EDITAR"]}`}); rec.Code != 403 && rec.Code != 404 {
		t.Fatalf("outra empresa: %d %s", rec.Code, rec.Body.String())
	}

	// tirar as telas volta ao módulo inteiro
	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/usuarios/" + bia.ID, token: ana.Token,
		corpo: `{"nome":"Bia","acessos":["FINANCEIRO_EDITAR","USUARIOS_EDITAR"],"versao":` +
			strconv.FormatInt(bia.Versao, 10) + `}`}); rec.Code != 200 {
		t.Fatalf("tirar telas: %d %s", rec.Code, rec.Body.String())
	}
	tokBia, _ = a.entrar("bia@alfa.com", "senha-da-bia")
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/financeiro/categorias", token: tokBia.Token}); rec.Code != 404 {
		t.Fatalf("sem telas: %d %s", rec.Code, rec.Body.String())
	}
}
