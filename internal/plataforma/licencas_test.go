package plataforma

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// licencasFalsas faz o papel do módulo de licenças: limite de usuários e módulos liberados por empresa e os módulos
// desligados.
type licencasFalsas struct {
	limites    map[string]int
	empresas   map[string]int
	extras     map[string]int
	liberados  map[string][]string
	desligados map[string]bool
}

func (l licencasFalsas) EmpresaTemAcessoAoModulo(_ context.Context, e tenant.EmpresaID, modulo string) (bool, error) {
	for _, m := range l.liberados[e.String()] {
		if m == modulo {
			return true, nil
		}
	}
	return false, nil
}

func (l licencasFalsas) ModuloLigado(_ context.Context, modulo string) (bool, error) {
	return !l.desligados[modulo], nil
}

func (l licencasFalsas) ItensDaEmpresaNova(_ context.Context, _ tenant.EmpresaID, modulos []string) (licencasapi.EmpresaNova, error) {
	return licencasapi.EmpresaNova{Modulos: modulos}, nil
}

func (l licencasFalsas) ItensDoCadastro(_ context.Context, _ tenant.EmpresaID, modulos []string, _ string) (licencasapi.EmpresaNova, error) {
	return licencasapi.EmpresaNova{Modulos: modulos}, nil
}

func (l licencasFalsas) LimiteDeUsuarios(_ context.Context, e tenant.EmpresaID) (*int, error) {
	if n, ok := l.limites[e.String()]; ok {
		return &n, nil
	}
	return nil, nil
}

func (l licencasFalsas) LimiteDeEmpresas(_ context.Context, e tenant.EmpresaID) (licencasapi.LimiteDeEmpresas, error) {
	limite := licencasapi.LimiteDeEmpresas{DoPlano: 1, Extras: l.extras[e.String()]}
	if n, ok := l.empresas[e.String()]; ok {
		limite.DoPlano = n
	}
	return limite, nil
}

const mensagemDoLimite = "O plano da empresa permite até 3 usuário(s) ativo(s). Inative alguém ou fale com o suporte para mudar de plano."

// Limite de usuários do plano (LimiteDeUsuarios do Java): criar, ativar, aprovar e o administrador pelo operador.
func TestLimiteDeUsuariosDoPlano(t *testing.T) {
	a, operador, ana, beto := duasEmpresas(t)
	a.m.licencas = licencasFalsas{limites: map[string]int{ana.EmpresaID: 3}}
	limite := func(t *testing.T, status int, corpo string, cod string) {
		t.Helper()
		if status != 422 || cod != "IDENTIDADE_ACESSO.LIMITE_DE_USUARIOS" || !strings.Contains(corpo, mensagemDoLimite) {
			t.Fatalf("esperado o limite: %d %s", status, corpo)
		}
	}

	bia := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia"}`)
	carlos := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Carlos","email":"carlos@alfa.com","senha":"senha-do-carlos"}`)
	rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
		corpo: `{"nome":"Duda","email":"duda@alfa.com","senha":"senha-da-duda"}`})
	limite(t, rec.Code, rec.Body.String(), codigo(t, rec))

	// Isolamento: o limite da Alfa não vale para a Beta (sem plano com limite).
	for _, nome := range []string{"b1", "b2", "b3", "b4"} {
		a.criarUsuarioPelaAPI(beto.Token, `{"nome":"`+nome+`","email":"`+nome+`@beta.com","senha":"senha-`+nome+`"}`)
	}

	// Operador: o administrador também conta.
	rec = a.chamar(pedido{metodo: "POST", caminho: "/empresas/" + ana.EmpresaID + "/administrador", token: operador.Token,
		corpo: `{"nome":"Edu","email":"edu@alfa.com"}`})
	limite(t, rec.Code, rec.Body.String(), codigo(t, rec))

	// Inativar libera a vaga; ativar de novo com a empresa cheia não passa; ativar quem já está ativo passa.
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + bia.ID + "/inativar", token: ana.Token}); rec.Code != 200 {
		t.Fatalf("inativar: %d %s", rec.Code, rec.Body.String())
	}
	a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Duda","email":"duda@alfa.com","senha":"senha-da-duda"}`)
	rec = a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + bia.ID + "/ativar", token: ana.Token})
	limite(t, rec.Code, rec.Body.String(), codigo(t, rec))
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + carlos.ID + "/ativar", token: ana.Token}); rec.Code != 200 {
		t.Fatalf("ativar quem já está ativo: %d %s", rec.Code, rec.Body.String())
	}

	// Aprovar pedido de acesso com a empresa cheia: 422 e o pedido continua pendente.
	token := a.gerarConvite(ana.Token)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/convites/" + token + "/pedidos",
		corpo: `{"nome":"Fê","email":"fe@mail.com"}`}); rec.Code != 202 {
		t.Fatalf("pedir: %d %s", rec.Code, rec.Body.String())
	}
	a.emails()
	var pedidos []respostaDoPedido
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/usuarios/pedidos", token: ana.Token}), &pedidos)
	rec = a.chamar(pedido{metodo: "POST", caminho: "/usuarios/pedidos/" + pedidos[0].ID + "/aprovar", token: ana.Token})
	limite(t, rec.Code, rec.Body.String(), codigo(t, rec))
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + carlos.ID + "/inativar", token: ana.Token}); rec.Code != 200 {
		t.Fatalf("inativar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/pedidos/" + pedidos[0].ID + "/aprovar", token: ana.Token}); rec.Code != 200 {
		t.Fatalf("aprovar com vaga: %d %s", rec.Code, rec.Body.String())
	}
	if len(a.emails()) != 1 {
		t.Fatal("sem o e-mail do aprovado")
	}
}

// Várias criações ao mesmo tempo não passam do limite (a marca da vaga na transação).
func TestLimiteDeUsuariosConcorrente(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	a.m.licencas = licencasFalsas{limites: map[string]int{ana.EmpresaID: 3}}
	var wg sync.WaitGroup
	status := make([]int, 6)
	for i := range status {
		wg.Add(1)
		go func() {
			defer wg.Done()
			nome := string(rune('a' + i))
			rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
				corpo: `{"nome":"` + nome + `","email":"` + nome + `@alfa.com","senha":"senha-` + nome + `-123"}`})
			status[i] = rec.Code
		}()
	}
	wg.Wait()
	criados, limite := 0, 0
	for _, s := range status {
		switch s {
		case 201:
			criados++
		case 422:
			limite++
		}
	}
	if criados != 2 || limite != 4 {
		t.Fatalf("criados %d, no limite %d: %v", criados, limite, status)
	}
}

// O aprovado sem acessos escolhidos recebe VISUALIZAR só dos módulos ligados e liberados para a empresa hoje.
func TestAprovadoRecebeSoOsModulosLiberados(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	a.m.licencas = licencasFalsas{
		liberados:  map[string][]string{ana.EmpresaID: {"FINANCEIRO", "CONTRATOS", "ESTOQUE"}},
		desligados: map[string]bool{"ESTOQUE": true},
	}
	token := a.gerarConvite(ana.Token)
	a.chamar(pedido{metodo: "POST", caminho: "/convites/" + token + "/pedidos",
		corpo: `{"credencialGoogle":"` + a.credencialGoogle("gi@gmail.com", "Gi") + `"}`})
	var pedidos []respostaDoPedido
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/usuarios/pedidos", token: ana.Token}), &pedidos)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/pedidos/" + pedidos[0].ID + "/aprovar", token: ana.Token}); rec.Code != 200 {
		t.Fatalf("aprovar: %d %s", rec.Code, rec.Body.String())
	}
	var pagina paginaDeUsuarios
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/usuarios?busca=gi@", token: ana.Token}), &pagina)
	if len(pagina.Itens) != 1 || strings.Join(pagina.Itens[0].Acessos, ",") != "CONTRATOS_VISUALIZAR,FINANCEIRO_VISUALIZAR" {
		t.Fatalf("acessos do aprovado: %+v", pagina.Itens)
	}
}

// /acessos/catalogo sem os recursos dos módulos desligados.
func TestCatalogoDeAcessosSemModulosDesligados(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	recursos := func() []string {
		var lista []recursoDoCatalogo
		rec := a.chamar(pedido{metodo: "GET", caminho: "/acessos/catalogo", token: ana.Token})
		if err := json.Unmarshal(rec.Body.Bytes(), &lista); err != nil || rec.Code != 200 {
			t.Fatalf("catálogo: %d %s", rec.Code, rec.Body.String())
		}
		var codigos []string
		for _, r := range lista {
			codigos = append(codigos, r.Recurso)
		}
		return codigos
	}
	todos := recursos()
	a.m.licencas = licencasFalsas{desligados: map[string]bool{"ESTOQUE": true, "OPERACAO": true}}
	sem := strings.Join(recursos(), ",")
	if !slices.Contains(todos, "ESTOQUE") || !slices.Contains(todos, "OPERACAO") || strings.Contains(sem, "ESTOQUE") || strings.Contains(sem, "OPERACAO") ||
		strings.Contains(sem, "GESTAO_DO_NEGOCIO") || len(strings.Split(sem, ",")) != len(todos)-3 {
		t.Fatalf("catálogo com desligados: %s (todos: %v)", sem, todos)
	}
}
