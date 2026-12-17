package plataforma

import (
	"errors"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestTemMaisAcessosEmOutraEmpresa(t *testing.T) {
	casos := map[string]struct {
		outras []acessosNoutraEmpresa
		quer   bool
	}{
		"sem outra empresa": {nil, false},
		"os dois com o mesmo lá": {[]acessosNoutraEmpresa{{daPessoa: []string{"USUARIOS_EDITAR"},
			deQuemPede: []string{"USUARIOS_EDITAR"}}}, false},
		"quem pede não entra lá": {[]acessosNoutraEmpresa{{daPessoa: []string{"FINANCEIRO_VISUALIZAR"}}}, true},
		"mais na segunda": {[]acessosNoutraEmpresa{
			{daPessoa: []string{"FINANCEIRO_VISUALIZAR"}, deQuemPede: []string{"FINANCEIRO_VISUALIZAR"}},
			{daPessoa: []string{"FINANCEIRO_EDITAR"}, deQuemPede: []string{"FINANCEIRO_VISUALIZAR"}}}, true},
		"acesso de módulo retirado não conta": {[]acessosNoutraEmpresa{{daPessoa: []string{"COMERCIAL_EDITAR"}}}, false},
		"vínculo sem nenhum acesso":           {[]acessosNoutraEmpresa{{}}, false},
	}
	for nome, c := range casos {
		if tem := temMaisAcessosEmOutra(c.outras); tem != c.quer {
			t.Errorf("%s: %v", nome, tem)
		}
	}
}

func TestOutroQueGerenciaUsuarios(t *testing.T) {
	gestor := func(id, situacao string, acessos ...string) Usuario {
		return Usuario{ID: id, Situacao: situacao, Acessos: acessos}
	}
	ana := gestor("ana", UsuarioAtivo, acessoUsuariosEditar)
	inativoNaOrigem := gestor("caio", UsuarioAtivo, acessoUsuariosEditar)
	inativoNaOrigem.origem = &origemDoMembro{Situacao: UsuarioInativo}
	sozinha := []Usuario{ana, gestor("bia", UsuarioAtivo, "USUARIOS_VISUALIZAR"),
		gestor("beto", UsuarioInativo, acessoUsuariosEditar), inativoNaOrigem}
	if u, ok := outroQueGerencia(sozinha, "ana"); ok {
		t.Fatalf("a Ana é a única: %+v", u)
	}
	if u, ok := outroQueGerencia(append(sozinha, gestor("davi", UsuarioAtivo, acessoUsuariosEditar)), "ana"); !ok || u.ID != "davi" {
		t.Fatalf("o Davi também gerencia: %+v %v", u, ok)
	}
}

func TestConferenciaRecusada(t *testing.T) {
	itens := []types.TransactWriteItem{{Put: &types.Put{}}, {ConditionCheck: &types.ConditionCheck{}}}
	recusa := func(codigos ...string) error {
		e := &types.TransactionCanceledException{}
		for _, c := range codigos {
			e.CancellationReasons = append(e.CancellationReasons, types.CancellationReason{Code: aws.String(c)})
		}
		return e
	}
	if !conferenciaRecusada(recusa("None", "ConditionalCheckFailed"), itens) {
		t.Error("a conferência caiu")
	}
	if conferenciaRecusada(recusa("ConditionalCheckFailed", "None"), itens) || conferenciaRecusada(errors.New("x"), itens) ||
		conferenciaRecusada(nil, itens) {
		t.Error("não foi a conferência")
	}
}

func TestContarOcupantesDoPlano(t *testing.T) {
	usuarios := []Usuario{
		{ID: "1", EmpresaID: "a", Situacao: UsuarioAtivo},
		{ID: "2", EmpresaID: "a", Situacao: UsuarioInativo},
		{ID: "3", EmpresaID: "a", Situacao: UsuarioAtivo, origem: &origemDoMembro{EmpresaID: "b"}},
	}
	if n := contarOcupantes(usuarios); n != 1 {
		t.Fatalf("%d (o inativo e quem veio de outra empresa não ocupam)", n)
	}
}

func (a *ambiente) esperar(p pedido, status int, cod string) {
	a.t.Helper()
	rec := a.chamar(p)
	if rec.Code != status || (cod != "" && codigo(a.t, rec) != cod) {
		a.t.Fatalf("%s %s: %d %s (esperava %d %s)", p.metodo, p.caminho, rec.Code, rec.Body.String(), status, cod)
	}
}

// Só a empresa de origem mexe na senha e no e-mail, e quem mexe está à altura da pessoa nas outras empresas da conta.
func TestLoginSoMudaPelaEmpresaDeOrigem(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	a.m.licencas = licencasFalsas{empresas: map[string]int{ana.EmpresaID: 2}}
	_, cookie := a.entrar("ana@gmail.com", "senha-da-ana")
	rec := a.chamar(pedido{metodo: "POST", caminho: "/minhas-empresas", token: ana.Token,
		corpo: `{"razaoSocial":"Alfa Locações Ltda"}`, cabecalhos: idem()})
	if rec.Code != http.StatusCreated {
		t.Fatalf("criar: %d %s", rec.Code, rec.Body.String())
	}
	var loc struct {
		ID string `json:"id"`
	}
	lerJSON(rec, &loc)
	ana.Token, cookie = a.renovarToken(cookie.Value)
	_, tokLoc, st := a.trocar(cookie.Value, ana.Token, loc.ID)
	if st != 200 {
		t.Fatalf("trocar: %d", st)
	}

	// Davi só existe na secundária; a Bia vem da titular por um vínculo
	a.criarUsuarioPelaAPI(tokLoc, `{"nome":"Davi","email":"davi@alfa.com","senha":"senha-do-davi",
		"acessos":["USUARIOS_EDITAR","FINANCEIRO_EDITAR"]}`)
	davi, _ := a.entrar("davi@alfa.com", "senha-do-davi")
	bia := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia",
		"acessos":["FINANCEIRO_EDITAR"]}`)
	a.esperar(pedido{metodo: "POST", caminho: "/usuarios/" + bia.ID + "/vinculo", token: tokLoc,
		corpo: `{"acessos":["FINANCEIRO_VISUALIZAR"]}`, cabecalhos: idem()}, 201, "")
	daBia := "/usuarios/" + bia.ID
	a.esperar(pedido{metodo: "POST", caminho: daBia + "/resetar-senha", token: davi.Token}, 403,
		"IDENTIDADE_ACESSO.CONTA_DE_OUTRA_EMPRESA")
	a.esperar(pedido{metodo: "POST", caminho: daBia + "/resetar-senha", token: tokLoc}, 403,
		"IDENTIDADE_ACESSO.CONTA_DE_OUTRA_EMPRESA")
	a.esperar(pedido{metodo: "PUT", caminho: daBia, token: davi.Token,
		corpo: `{"nome":"Bia","email":"davi.novo@alfa.com","acessos":["FINANCEIRO_VISUALIZAR"]}`}, 403,
		"IDENTIDADE_ACESSO.CONTA_DE_OUTRA_EMPRESA")
	// nome e acessos (com o mesmo e-mail, como a tela manda) continuam como eram
	a.esperar(pedido{metodo: "PUT", caminho: daBia, token: davi.Token,
		corpo: `{"nome":"Bia S","email":"bia@alfa.com","acessos":["FINANCEIRO_EDITAR"]}`}, 200, "")
	a.entrar("bia@alfa.com", "senha-da-bia")

	// Caio é da secundária e tem, na titular, um acesso que o Davi não tem lá
	caio := a.criarUsuarioPelaAPI(tokLoc, `{"nome":"Caio","email":"caio@alfa.com","senha":"senha-do-caio",
		"acessos":["FINANCEIRO_VISUALIZAR"]}`)
	doCaio := "/usuarios/" + caio.ID
	a.esperar(pedido{metodo: "POST", caminho: doCaio + "/resetar-senha", token: davi.Token}, 200, "")
	a.esperar(pedido{metodo: "POST", caminho: doCaio + "/vinculo", token: ana.Token,
		corpo: `{"acessos":["FINANCEIRO_EDITAR"]}`, cabecalhos: map[string]string{
			"Idempotency-Key": "00000000-0000-4000-8000-000000000011"}}, 201, "")
	a.esperar(pedido{metodo: "POST", caminho: doCaio + "/resetar-senha", token: davi.Token}, 403,
		"IDENTIDADE_ACESSO.CONTA_COM_MAIS_ACESSOS_EM_OUTRA_EMPRESA")
	a.esperar(pedido{metodo: "PUT", caminho: doCaio, token: davi.Token,
		corpo: `{"nome":"Caio","email":"outro@alfa.com","acessos":["FINANCEIRO_VISUALIZAR"]}`}, 403,
		"IDENTIDADE_ACESSO.CONTA_COM_MAIS_ACESSOS_EM_OUTRA_EMPRESA")
	// a Ana administra a titular
	a.esperar(pedido{metodo: "POST", caminho: doCaio + "/resetar-senha", token: tokLoc}, 200, "")

	// o limite do plano conta a conta inteira: Ana, Bia, Davi e Caio, vistos de qualquer uma das duas
	for _, e := range []string{ana.EmpresaID, loc.ID} {
		if n, err := a.m.UsuariosNoLimite(t.Context(), idDaEmpresa(e)); err != nil || n != 4 {
			t.Fatalf("usuários no limite: %d %v", n, err)
		}
	}
}

func TestEmpresaNuncaFicaSemQuemGerencie(t *testing.T) {
	a, _, _, beto := duasEmpresas(t)
	var me respostaDoUsuario
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: beto.Token}), &me)
	doBeto := "/usuarios/" + me.ID
	a.esperar(pedido{metodo: "POST", caminho: doBeto + "/inativar", token: beto.Token}, 422,
		"IDENTIDADE_ACESSO.INATIVAR_A_SI_MESMO")
	semGerenciar := pedido{metodo: "PUT", caminho: doBeto, token: beto.Token,
		corpo: `{"nome":"Beto","acessos":["FINANCEIRO_VISUALIZAR"]}`}
	a.esperar(semGerenciar, 422, "IDENTIDADE_ACESSO.EMPRESA_SEM_ADMINISTRADOR")

	// com outra pessoa que gerencia, o Beto pode largar os próprios acessos
	bel := a.criarUsuarioPelaAPI(beto.Token, `{"nome":"Bel","email":"bel@beta.com","senha":"senha-da-bel",
		"acessos":["USUARIOS_EDITAR"]}`)
	a.esperar(semGerenciar, 200, "")
	tokBel, _ := a.entrar("bel@beta.com", "senha-da-bel")
	a.esperar(pedido{metodo: "PUT", caminho: "/usuarios/" + bel.ID, token: tokBel.Token, corpo: `{"nome":"Bel","acessos":[]}`},
		422, "IDENTIDADE_ACESSO.EMPRESA_SEM_ADMINISTRADOR")
}
