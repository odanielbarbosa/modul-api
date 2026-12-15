package comercial

import (
	"testing"

	"github.com/google/uuid"
)

// O Comercial é uma área do operador (/operacao/comercial): ele acompanha os leads da empresa configurada
// (MODUL_COMERCIAL_EMPRESA_ID), os mesmos que a empresa gravou pelas rotas antigas.
func TestOperadorAcompanhaOsLeadsDaEmpresaConfigurada(t *testing.T) {
	a := montarComEmpresa(t)
	// Lead gravado pela própria empresa nas rotas antigas (o dado que já existia em produção).
	antigo := a.adicionar(a.a, cnpj1)

	op := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar, AcessoDoOperadorEditar})
	var pagina paginaJSON[leadJSON]
	a.ok(200, op, "GET", raizDoOperador+"/empresas", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].ID != antigo.ID {
		t.Fatalf("o operador vê os leads da empresa: %+v", pagina)
	}

	var novo leadJSON
	rec := a.ok(201, op, "POST", raizDoOperador+"/empresas", `{"cnpj":"`+cnpj2+`"}`, &novo)
	if rec.Header().Get("Location") != raizDoOperador+"/empresas/"+novo.ID {
		t.Fatalf("Location: %q", rec.Header().Get("Location"))
	}
	a.ok(201, op, "POST", raizDoOperador+"/empresas/"+novo.ID+"/interacoes", `{"tipo":"LIGACAO","texto":"Primeiro contato"}`, nil)
	a.ok(200, op, "GET", raizDoOperador+"/empresas/"+novo.ID+"/interacoes", "", nil)
	a.ok(200, op, "GET", raizDoOperador+"/funil", "", nil)
	a.ok(200, op, "GET", raizDoOperador+"/catalogo/cnaes", "", nil)

	// Gravado pelo operador, está na partição da empresa (as rotas antigas veem).
	a.ok(200, a.a, "GET", "/empresas/"+novo.ID, "", nil)

	// Só leitura: o GET passa, a escrita não.
	leitor := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar})
	a.ok(200, leitor, "GET", raizDoOperador+"/empresas/"+novo.ID, "", nil)
	a.erro(403, "COMUM.ACESSO_NEGADO", leitor, "DELETE", raizDoOperador+"/empresas/"+novo.ID, "")
	// O operador sem a gestão do ModuLIA não entra, nem com os acessos antigos do Comercial.
	a.erro(403, "COMUM.ACESSO_NEGADO", a.token(uuid.New(), uuid.Nil, []string{AcessoVisualizar, AcessoEditar}),
		"GET", raizDoOperador+"/empresas", "")
}

func TestContaDeEmpresaNaoEntraNoComercialDoOperador(t *testing.T) {
	a := montarComEmpresa(t)
	todos := []string{AcessoDoOperadorVisualizar, AcessoDoOperadorEditar, AcessoVisualizar, AcessoEditar}
	// Nem membro da própria empresa configurada, nem de outra, mesmo com os acessos.
	for _, empresa := range []uuid.UUID{a.empresaA, uuid.New()} {
		tok := a.token(uuid.New(), empresa, todos)
		a.erro(403, "COMUM.ACESSO_NEGADO", tok, "GET", raizDoOperador+"/empresas", "")
		a.erro(403, "COMUM.ACESSO_NEGADO", tok, "POST", raizDoOperador+"/empresas", `{"cnpj":"`+cnpj1+`"}`)
		a.erro(403, "COMUM.ACESSO_NEGADO", tok, "GET", raizDoOperador+"/busca?uf=SC&cnae=1091102", "")
	}
	// Sem token: 401.
	a.erro(401, "COMUM.NAO_AUTENTICADO", "", "GET", raizDoOperador+"/empresas", "")
}

func TestRotasAntigasSoParaAEmpresaConfigurada(t *testing.T) {
	a := montarComEmpresa(t)
	a.ok(200, a.a, "GET", "/empresas", "", nil)
	// Outra empresa, mesmo licenciada e com os acessos: o Comercial saiu do sistema dos clientes.
	a.erro(404, "COMUM.NAO_ENCONTRADO", a.b, "GET", "/empresas", "")
	a.erro(404, "COMUM.NAO_ENCONTRADO", a.b, "POST", "/empresas", `{"cnpj":"`+cnpj1+`"}`)
}

func TestOperadorSemEmpresaConfigurada(t *testing.T) {
	a := montar(t, Config{})
	op := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar, AcessoDoOperadorEditar})
	a.erro(404, "COMERCIAL.EMPRESA_NAO_CONFIGURADA", op, "GET", raizDoOperador+"/empresas", "")
	// Sem a empresa configurada, as rotas antigas seguem como antes (qualquer empresa licenciada).
	a.ok(200, a.b, "GET", "/empresas", "", nil)
}

// montarComEmpresa é o ambiente com a empresa A como a do Comercial do operador.
func montarComEmpresa(t *testing.T) *ambiente {
	t.Helper()
	a := montar(t, Config{})
	a.m.cfg.Empresa = a.empresaA
	return a
}
