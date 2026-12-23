package plataforma

import (
	"regexp"
	"strings"
	"testing"
)

const (
	cadastroDaEmpresaA = `{"empresa":{"razaoSocial":"Alfa Obras Ltda","cnpj":"11.444.777/0001-61"},
	"nome":"Ana Gestora","email":"ana@gmail.com","senha":"senha-da-ana"}`
	cadastroDaEmpresaB = `{"empresa":{"razaoSocial":"Beta Reformas Ltda","nomeFantasia":"Beta","cnpj":"12.345.678/0001-95"},
	"nome":"Beto Gestor","email":"beto@gmail.com","senha":"senha-do-beto"}`
)

type paginaDeUsuarios struct {
	Itens        []respostaDoUsuario `json:"itens"`
	Pagina       int                 `json:"pagina"`
	Tamanho      int                 `json:"tamanho"`
	TotalItens   int64               `json:"totalItens"`
	TotalPaginas int                 `json:"totalPaginas"`
}

// duasEmpresas: o operador (setup) e as empresas A (Ana) e B (Beto), com os tokens.
func duasEmpresas(t *testing.T) (a *ambiente, operador, ana, beto respostaDoCadastroTeste) {
	a = montar(t)
	a.setup()
	op, _ := a.entrar("op@modul.com.br", "senha-forte-1")
	operador.Token = op.Token
	ana, _ = a.cadastrar(cadastroDaEmpresaA)
	beto, _ = a.cadastrar(cadastroDaEmpresaB)
	a.emails()
	return a, operador, ana, beto
}

func (a *ambiente) criarUsuarioPelaAPI(token, corpo string) respostaDoUsuario {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: token, corpo: corpo})
	if rec.Code != 201 {
		a.t.Fatalf("criar usuário: %d %s", rec.Code, rec.Body.String())
	}
	var u respostaDoUsuario
	lerJSON(rec, &u)
	return u
}

func TestCriarEListarUsuarios(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
		corpo: `{"nome":"Bia","email":"Bia@Alfa.com","senha":"senha-da-bia","acessos":["financeiro_editar"]}`})
	var bia respostaDoUsuario
	lerJSON(rec, &bia)
	if rec.Code != 201 || rec.Header().Get("Location") != "/usuarios/"+bia.ID || bia.Email != "bia@alfa.com" ||
		strings.Join(bia.Acessos, ",") != "FINANCEIRO_EDITAR,FINANCEIRO_VISUALIZAR" ||
		bia.EmailConfirmado || bia.SenhaProvisoria || bia.Tipo != "MEMBRO" || *bia.EmpresaID != ana.EmpresaID {
		t.Fatalf("criar: %d %s", rec.Code, rec.Body.String())
	}
	casos := []struct {
		corpo, codigo string
		status        int
	}{
		{`{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia"}`, "IDENTIDADE_ACESSO.USUARIO_JA_EXISTE", 409},
		{`{"email":"x@alfa.com","senha":"curta"}`, "COMUM.DADOS_INVALIDOS", 400},
		{`{"nome":"X","email":"x@alfa.com","senha":"senha-do-x","acessos":["EMPRESAS_VISUALIZAR"]}`,
			"IDENTIDADE_ACESSO.ACESSO_NAO_CONCEDIVEL", 403},
		{`{"empresaId":"00000000-0000-0000-0000-000000000001","nome":"X","email":"x@alfa.com","senha":"senha-do-x"}`,
			"IDENTIDADE_ACESSO.USUARIO_DE_OUTRA_EMPRESA", 403},
	}
	for _, c := range casos {
		rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token, corpo: c.corpo})
		if rec.Code != c.status || codigo(t, rec) != c.codigo {
			t.Fatalf("%s: %d %s", c.corpo, rec.Code, rec.Body.String())
		}
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
		corpo: `{"senha":"curta"}`}); !strings.Contains(rec.Body.String(), "nome é obrigatório") ||
		!strings.Contains(rec.Body.String(), "senha deve ter de 8 a 72 caracteres") {
		t.Fatalf("mensagens: %s", rec.Body.String())
	}
	a.criarUsuarioPelaAPI(ana.Token, `{"nome":"carlos","email":"carlos@alfa.com","senha":"senha-do-carlos"}`)

	lista := a.chamar(pedido{metodo: "GET", caminho: "/usuarios", token: ana.Token})
	var p paginaDeUsuarios
	lerJSON(lista, &p)
	if lista.Code != 200 || p.TotalItens != 3 || p.Tamanho != 20 || p.TotalPaginas != 1 ||
		p.Itens[0].Nome != "Ana Gestora" || p.Itens[1].Nome != "Bia" || p.Itens[2].Nome != "carlos" {
		t.Fatalf("lista: %d %s", lista.Code, lista.Body.String())
	}
	lista = a.chamar(pedido{metodo: "GET", caminho: "/usuarios?ordenar=email,desc&tamanho=2&pagina=1", token: ana.Token})
	lerJSON(lista, &p)
	if p.TotalItens != 3 || p.TotalPaginas != 2 || len(p.Itens) != 1 || p.Itens[0].Email != "ana@gmail.com" {
		t.Fatalf("página 2 por e-mail: %s", lista.Body.String())
	}
	lista = a.chamar(pedido{metodo: "GET", caminho: "/usuarios?busca=ALFA&situacao=ativo", token: ana.Token})
	lerJSON(lista, &p)
	if p.TotalItens != 2 {
		t.Fatalf("busca: %s", lista.Body.String())
	}
	erradas := map[string]string{
		"/usuarios?situacao=talvez":   "IDENTIDADE_ACESSO.DADOS_INVALIDOS",
		"/usuarios?ordenar=senha":     "COMUM.PARAMETRO_INVALIDO",
		"/usuarios?ordenar=nome,cima": "COMUM.PARAMETRO_INVALIDO",
		"/usuarios?tamanho=0":         "COMUM.PARAMETRO_INVALIDO",
		"/usuarios?pagina=10001":      "COMUM.PARAMETRO_INVALIDO",
		"/usuarios?pagina=um":         "COMUM.PARAMETRO_INVALIDO",
		"/usuarios/nao-e-uuid":        "COMUM.REQUISICAO_INVALIDA",
		"/usuarios/" + strings.Repeat("0", 8) + "-0000-0000-0000-000000000000": "IDENTIDADE_ACESSO.USUARIO_NAO_ENCONTRADO",
	}
	for caminho, esperado := range erradas {
		if rec := a.chamar(pedido{metodo: "GET", caminho: caminho, token: ana.Token}); codigo(t, rec) != esperado {
			t.Fatalf("%s: %d %s", caminho, rec.Code, rec.Body.String())
		}
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios?ordenar=senha", token: ana.Token}); !strings.Contains(
		rec.Body.String(), "Não é possível ordenar por 'senha'. Campos aceitos: nome, email, situacao, criadoEm.") {
		t.Fatalf("mensagem da ordenação: %s", rec.Body.String())
	}
}

func TestEditarInativarAtivarEResetar(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	bia := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia",
		"acessos":["USUARIOS_EDITAR"]}`)
	caminho := "/usuarios/" + bia.ID

	if rec := a.chamar(pedido{metodo: "GET", caminho: caminho, token: ana.Token}); rec.Code != 200 {
		t.Fatalf("buscar: %d %s", rec.Code, rec.Body.String())
	}
	rec := a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token,
		corpo: `{"nome":" Bia Souza ","acessos":["USUARIOS_EDITAR","CONTRATOS_EDITAR","COMERCIAL_EDITAR"],"versao":0}`})
	var editada respostaDoUsuario
	lerJSON(rec, &editada)
	if rec.Code != 200 || editada.Nome != "Bia Souza" || editada.Versao != 1 ||
		strings.Join(editada.Acessos, ",") != "CONTRATOS_EDITAR,CONTRATOS_VISUALIZAR,USUARIOS_EDITAR,USUARIOS_VISUALIZAR" {
		// COMERCIAL_* (módulo retirado do catálogo, ainda gravado em usuários antigos) some ao salvar, sem erro
		t.Fatalf("editar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token,
		corpo: `{"nome":"Bia","versao":0}`}); rec.Code != 409 || codigo(t, rec) != "COMUM.CONFLITO_DE_VERSAO" {
		t.Fatalf("versão antiga: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token, corpo: `{"nome":" "}`}); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "nome é obrigatório") {
		t.Fatalf("sem nome: %d %s", rec.Code, rec.Body.String())
	}

	// Bia (só usuários e leads) não mexe na Ana, que tem mais acessos; nem concede o que não tem.
	tokBia, _ := a.entrar("bia@alfa.com", "senha-da-bia")
	anaID := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: ana.Token})
	var me respostaDoUsuario
	lerJSON(anaID, &me)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + me.ID + "/resetar-senha", token: tokBia.Token}); rec.Code != 403 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.USUARIO_COM_MAIS_ACESSOS" {
		t.Fatalf("hierarquia: %d %s", rec.Code, rec.Body.String())
	}
	// nem reativa quem a Ana inativou e tem acesso que ela não tem (desfaria uma ação de quem está acima)
	caio := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Caio","email":"caio@alfa.com","senha":"senha-do-caio",
		"acessos":["FINANCEIRO_VISUALIZAR"]}`)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + caio.ID + "/inativar", token: ana.Token}); rec.Code != 200 {
		t.Fatalf("inativar o Caio: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + caio.ID + "/ativar", token: tokBia.Token}); rec.Code != 403 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.USUARIO_COM_MAIS_ACESSOS" {
		t.Fatalf("reativar acima da hierarquia: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: tokBia.Token,
		corpo: `{"nome":"X","email":"x@alfa.com","senha":"senha-do-x","acessos":["FINANCEIRO_VISUALIZAR"]}`}); rec.Code != 403 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.ACESSO_NAO_CONCEDIVEL" {
		t.Fatalf("conceder: %d %s", rec.Code, rec.Body.String())
	}

	reset := a.chamar(pedido{metodo: "POST", caminho: caminho + "/resetar-senha", token: ana.Token})
	var r respostaDoReset
	lerJSON(reset, &r)
	if reset.Code != 200 || r.UsuarioID != bia.ID || r.Email != "bia@alfa.com" || len(r.SenhaProvisoria) != 12 {
		t.Fatalf("resetar: %d %s", reset.Code, reset.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tokBia.Token}); rec.Code != 401 {
		t.Fatalf("token da Bia depois do reset: %d", rec.Code)
	}
	if tok, _ := a.entrar("bia@alfa.com", r.SenhaProvisoria); !tok.SenhaProvisoria {
		t.Fatal("senha do reset não é provisória")
	}

	inativo := a.chamar(pedido{metodo: "POST", caminho: caminho + "/inativar", token: ana.Token})
	if inativo.Code != 200 || !strings.Contains(inativo.Body.String(), `"situacao":"INATIVO"`) {
		t.Fatalf("inativar: %d %s", inativo.Code, inativo.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/login",
		corpo: `{"email":"bia@alfa.com","senha":"` + r.SenhaProvisoria + `"}`}); rec.Code == 200 {
		t.Fatal("usuário inativo entrou")
	}
	ativo := a.chamar(pedido{metodo: "POST", caminho: caminho + "/ativar", token: ana.Token})
	if ativo.Code != 200 || !strings.Contains(ativo.Body.String(), `"situacao":"ATIVO"`) {
		t.Fatalf("ativar: %d %s", ativo.Code, ativo.Body.String())
	}
}

// Isolamento: o gestor da empresa B não enxerga nem altera usuário da empresa A (404, como o RLS do Java).
func TestUsuariosIsoladosPorEmpresa(t *testing.T) {
	a, _, ana, beto := duasEmpresas(t)
	bia := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia"}`)
	caminho := "/usuarios/" + bia.ID
	for _, p := range []pedido{
		{metodo: "GET", caminho: caminho},
		{metodo: "PUT", caminho: caminho, corpo: `{"nome":"Invasor"}`},
		{metodo: "POST", caminho: caminho + "/inativar"},
		{metodo: "POST", caminho: caminho + "/ativar"},
		{metodo: "POST", caminho: caminho + "/resetar-senha"},
	} {
		p.token = beto.Token
		if rec := a.chamar(p); rec.Code != 404 || codigo(t, rec) != "IDENTIDADE_ACESSO.USUARIO_NAO_ENCONTRADO" {
			t.Fatalf("%s %s: %d %s", p.metodo, p.caminho, rec.Code, rec.Body.String())
		}
	}
	// ?empresaId= de outra empresa é ignorado para o membro.
	lista := a.chamar(pedido{metodo: "GET", caminho: "/usuarios?empresaId=" + ana.EmpresaID, token: beto.Token})
	var p paginaDeUsuarios
	lerJSON(lista, &p)
	if p.TotalItens != 1 || p.Itens[0].Email != "beto@gmail.com" {
		t.Fatalf("lista do Beto: %s", lista.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: beto.Token,
		corpo: `{"empresaId":"` + ana.EmpresaID + `","nome":"X","email":"x@alfa.com","senha":"senha-do-x"}`}); rec.Code != 403 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.USUARIO_DE_OUTRA_EMPRESA" {
		t.Fatalf("criar em outra empresa: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios/administradores-por-empresa?empresaIds=" + ana.EmpresaID,
		token: beto.Token}); rec.Code != 403 || codigo(t, rec) != "COMUM.ACESSO_NEGADO" {
		t.Fatalf("administradores pelo membro: %d %s", rec.Code, rec.Body.String())
	}
}

func TestOperadorNasEmpresas(t *testing.T) {
	a, op, ana, beto := duasEmpresas(t)
	operadores := a.chamar(pedido{metodo: "GET", caminho: "/usuarios", token: op.Token})
	var p paginaDeUsuarios
	lerJSON(operadores, &p)
	if p.TotalItens != 1 || p.Itens[0].Tipo != "OPERADOR" {
		t.Fatalf("operadores: %s", operadores.Body.String())
	}
	daAlfa := a.chamar(pedido{metodo: "GET", caminho: "/usuarios?empresaId=" + ana.EmpresaID, token: op.Token})
	lerJSON(daAlfa, &p)
	if p.TotalItens != 1 || p.Itens[0].Email != "ana@gmail.com" {
		t.Fatalf("usuários da Alfa: %s", daAlfa.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios?empresaId=x", token: op.Token}); rec.Code != 400 {
		t.Fatalf("empresaId inválido: %d", rec.Code)
	}
	// O operador cria na empresa (EMPRESAS_EDITAR), mas não dá acesso de operador a usuário de empresa.
	criado := a.criarUsuarioPelaAPI(op.Token, `{"empresaId":"`+beto.EmpresaID+`","nome":"Bel","email":"bel@beta.com",
		"senha":"senha-da-bel","acessos":["USUARIOS_EDITAR"]}`)
	if criado.EmpresaID == nil || *criado.EmpresaID != beto.EmpresaID {
		t.Fatalf("criado na Beta: %+v", criado)
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: op.Token,
		corpo: `{"empresaId":"` + beto.EmpresaID + `","nome":"X","email":"x@beta.com","senha":"senha-do-x","acessos":["EMPRESAS_EDITAR"]}`}); rec.Code != 422 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.ACESSO_SO_DO_OPERADOR" {
		t.Fatalf("acesso de operador: %d %s", rec.Code, rec.Body.String())
	}
	outro := a.criarUsuarioPelaAPI(op.Token, `{"nome":"Olga","email":"olga@modul.com.br","senha":"senha-da-olga",
		"acessos":["OPERACAO_VISUALIZAR"]}`)
	if outro.Tipo != "OPERADOR" || outro.EmpresaID != nil {
		t.Fatalf("operador novo: %+v", outro)
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios/" + outro.ID, token: ana.Token}); rec.Code != 404 {
		t.Fatalf("membro lendo operador: %d", rec.Code)
	}

	semAdmin := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + criado.ID + "/inativar", token: op.Token})
	if semAdmin.Code != 200 {
		t.Fatalf("inativar pelo operador: %d %s", semAdmin.Code, semAdmin.Body.String())
	}
	rec := a.chamar(pedido{metodo: "GET", token: op.Token, caminho: "/usuarios/administradores-por-empresa?empresaIds=" +
		beto.EmpresaID + "," + ana.EmpresaID + "&empresaIds=" + beto.EmpresaID + ",00000000-0000-0000-0000-000000000001"})
	var lista []administradoresDaEmpresa
	lerJSON(rec, &lista)
	if rec.Code != 200 || len(lista) != 3 || lista[0].EmpresaID != beto.EmpresaID || lista[0].AdministradoresAtivos != 1 ||
		lista[2].AdministradoresAtivos != 0 || !lista[2].SemAdministrador {
		t.Fatalf("administradores: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", token: op.Token, caminho: "/usuarios/administradores-por-empresa?empresaIds="}); rec.Code != 422 ||
		codigo(t, rec) != "IDENTIDADE_ACESSO.DADOS_INVALIDOS" {
		t.Fatalf("sem empresas: %d %s", rec.Code, rec.Body.String())
	}
}

// Quem perdeu o e-mail da senha provisória pede outro pelo "esqueci a senha", antes do primeiro acesso. Se o gestor
// resetou a senha, a provisória não foi para o e-mail: o link não sai.
func TestEsqueciSenhaAntesDoPrimeiroAcesso(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	dani := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Dani","email":"dani@alfa.com","acessos":["FINANCEIRO_VISUALIZAR"]}`)
	a.emails()
	a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{"email":"dani@alfa.com"}`})
	m := a.emailCom(a.emails(), "redefinição de senha")
	if m.Para != "dani@alfa.com" {
		t.Fatalf("para: %s", m.Para)
	}
	link := tokenDoLink(t, m.CorpoHTML, "/redefinir-senha?token=")
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/redefinir-senha",
		corpo: `{"token":"` + link + `","novaSenha":"senha-da-dani"}`}); rec.Code != 204 {
		t.Fatalf("redefinir: %d %s", rec.Code, rec.Body.String())
	}
	if tok, _ := a.entrar("dani@alfa.com", "senha-da-dani"); tok.SenhaProvisoria {
		t.Fatalf("token: %+v", tok)
	}
	if u, _, _ := a.m.usuarios.buscar(t.Context(), dani.ID); u.EmailConfirmadoEm == 0 || u.PrimeiroAcessoPendente || u.SenhaPeloEmail {
		t.Fatalf("depois de redefinir: %+v", u)
	}

	rui := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Rui","email":"rui@alfa.com","acessos":["FINANCEIRO_VISUALIZAR"]}`)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + rui.ID + "/resetar-senha", token: ana.Token}); rec.Code != 200 {
		t.Fatalf("resetar: %d %s", rec.Code, rec.Body.String())
	}
	a.emails()
	a.chamar(pedido{metodo: "POST", caminho: "/esqueci-senha", corpo: `{"email":"rui@alfa.com"}`})
	if n := len(a.emails()); n != 0 {
		t.Fatalf("e-mails depois do reset pelo gestor: %d", n)
	}
}

// O gestor cria o acesso sem digitar senha: a provisória vai para o e-mail, a pessoa troca no primeiro acesso e o
// e-mail fica confirmado (o "esqueci a senha" passa a valer). Sem e-mail não dá para mandar a senha: 422.
func TestCriarUsuarioComSenhaPeloEmail(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	a.emails()
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/usuarios", token: ana.Token,
		corpo: `{"nome":"Sem Email","acessos":["FINANCEIRO_VISUALIZAR"]}`}); rec.Code != 422 ||
		!strings.Contains(rec.Body.String(), "Informe o e-mail") {
		t.Fatalf("sem e-mail: %d %s", rec.Code, rec.Body.String())
	}
	dani := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Dani","email":"dani@alfa.com","acessos":["FINANCEIRO_VISUALIZAR"]}`)
	m := a.emailCom(a.emails(), "seu acesso à")
	achados := regexp.MustCompile(`monospace;">([A-Za-z0-9_-]{16})<`).FindStringSubmatch(m.CorpoHTML)
	if m.Para != "dani@alfa.com" || len(achados) != 2 || !strings.Contains(m.CorpoHTML, "Ol&aacute;, Dani!") {
		t.Fatalf("e-mail: %s %s", m.Para, m.CorpoHTML)
	}
	provisoria := achados[1]
	u, _, _ := a.m.usuarios.buscar(t.Context(), dani.ID)
	if !u.SenhaProvisoria || !u.PrimeiroAcessoPendente || !u.SenhaPeloEmail || u.EmailConfirmadoEm != 0 {
		t.Fatalf("usuário: %+v", u)
	}
	tok, _ := a.entrar("dani@alfa.com", provisoria)
	if !tok.SenhaProvisoria {
		t.Fatalf("token: %+v", tok)
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/primeiro-acesso", token: tok.Token,
		corpo: `{"senhaAtual":"` + provisoria + `","novaSenha":"senha-da-dani"}`}); rec.Code != 200 {
		t.Fatalf("primeiro acesso: %d %s", rec.Code, rec.Body.String())
	}
	if u, _, _ = a.m.usuarios.buscar(t.Context(), dani.ID); u.EmailConfirmadoEm == 0 || u.SenhaProvisoria {
		t.Fatalf("depois do primeiro acesso: %+v", u)
	}
}
