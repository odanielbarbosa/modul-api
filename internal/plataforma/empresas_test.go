package plataforma

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

type paginaDeEmpresas struct {
	Itens      []respostaDaEmpresa `json:"itens"`
	TotalItens int64               `json:"totalItens"`
}

func TestListarEBuscarEmpresas(t *testing.T) {
	a, op, ana, beto := duasEmpresas(t)
	lista := a.chamar(pedido{metodo: "GET", caminho: "/empresas", token: op.Token})
	var p paginaDeEmpresas
	lerJSON(lista, &p)
	if lista.Code != 200 || p.TotalItens != 3 || p.Itens[0].RazaoSocial != "Alfa Obras Ltda" ||
		p.Itens[1].RazaoSocial != "Ártico Construções Ltda" || p.Itens[2].RazaoSocial != "Beta Reformas Ltda" {
		t.Fatalf("lista: %d %s", lista.Code, lista.Body.String())
	}
	for caminho, total := range map[string]int64{
		"/empresas?busca=beta":                 1,
		"/empresas?busca=12345678":             1,
		"/empresas?situacao=ativa":             3,
		"/empresas?situacao=INATIVA":           0,
		"/empresas?ordenar=nomeFantasia,desc":  3,
		"/empresas?ordenar=criadaEm&tamanho=1": 3,
	} {
		lerJSON(a.chamar(pedido{metodo: "GET", caminho: caminho, token: op.Token}), &p)
		if p.TotalItens != total {
			t.Fatalf("%s: %d", caminho, p.TotalItens)
		}
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas?situacao=x", token: op.Token}); rec.Code != 422 ||
		codigo(t, rec) != "EMPRESA.DADOS_INVALIDOS" {
		t.Fatalf("situação inválida: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas", token: ana.Token}); rec.Code != 403 ||
		codigo(t, rec) != "COMUM.ACESSO_NEGADO" {
		t.Fatalf("lista pelo membro: %d %s", rec.Code, rec.Body.String())
	}

	rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas/" + ana.EmpresaID, token: ana.Token})
	var e respostaDaEmpresa
	lerJSON(rec, &e)
	if rec.Code != 200 || e.Cnpj != "11.444.777/0001-61" || e.Dominio != "alfa.com.br" || e.Situacao != "ATIVA" ||
		e.Versao != 0 || !strings.Contains(rec.Body.String(), `"nomeFantasia":null`) {
		t.Fatalf("buscar a própria: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas/" + beto.EmpresaID, token: op.Token}); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"nomeFantasia":"Beta"`) {
		t.Fatalf("operador: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas/00000000-0000-0000-0000-000000000001", token: op.Token}); rec.Code != 404 ||
		codigo(t, rec) != "EMPRESA.NAO_ENCONTRADA" {
		t.Fatalf("inexistente: %d %s", rec.Code, rec.Body.String())
	}
}

// Isolamento: o membro da empresa A não lê nem altera a empresa B (403 EMPRESA.ACESSO_NEGADO, como o Java).
func TestEmpresasIsoladas(t *testing.T) {
	a, _, ana, beto := duasEmpresas(t)
	caminho := "/empresas/" + beto.EmpresaID
	for _, p := range []pedido{
		{metodo: "GET", caminho: caminho},
		{metodo: "PUT", caminho: caminho, corpo: `{"razaoSocial":"Invasora"}`},
		{metodo: "POST", caminho: caminho + "/inativar"},
		{metodo: "POST", caminho: caminho + "/ativar"},
	} {
		p.token = ana.Token
		if rec := a.chamar(p); rec.Code != 403 || codigo(t, rec) != "EMPRESA.ACESSO_NEGADO" {
			t.Fatalf("%s %s: %d %s", p.metodo, p.caminho, rec.Code, rec.Body.String())
		}
	}
	if rec := a.chamar(pedido{metodo: "PUT", caminho: caminho + "/dominio", token: ana.Token,
		corpo: `{"dominio":"invasor.com.br"}`}); rec.Code != 403 || codigo(t, rec) != "PLATAFORMA.DOMINIO_ACESSO_NEGADO" {
		t.Fatalf("domínio de outra: %d %s", rec.Code, rec.Body.String())
	}
	for _, p := range []pedido{
		{metodo: "DELETE", caminho: caminho},
		{metodo: "POST", caminho: caminho + "/administrador", corpo: `{"nome":"X","email":"x@beta.com"}`},
		{metodo: "POST", caminho: "/empresas", corpo: `{}`},
	} {
		p.token = ana.Token
		if rec := a.chamar(p); rec.Code != 403 || codigo(t, rec) != "COMUM.ACESSO_NEGADO" {
			t.Fatalf("%s %s: %d %s", p.metodo, p.caminho, rec.Code, rec.Body.String())
		}
	}
}

func TestAlterarInativarAtivarEmpresa(t *testing.T) {
	a, op, ana, beto := duasEmpresas(t)
	caminho := "/empresas/" + ana.EmpresaID
	rec := a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token,
		corpo: `{"razaoSocial":" Alfa Obras e Reformas Ltda ","nomeFantasia":"Alfa","versao":0}`})
	var e respostaDaEmpresa
	lerJSON(rec, &e)
	if rec.Code != 200 || e.RazaoSocial != "Alfa Obras e Reformas Ltda" || *e.NomeFantasia != "Alfa" || e.Versao != 1 {
		t.Fatalf("alterar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token,
		corpo: `{"razaoSocial":"X","versao":0}`}); rec.Code != 409 || codigo(t, rec) != "COMUM.CONFLITO_DE_VERSAO" {
		t.Fatalf("versão antiga: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token, corpo: `{"razaoSocial":""}`}); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "razão social é obrigatória") {
		t.Fatalf("sem razão social: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: caminho + "/inativar", token: ana.Token}); rec.Code != 422 ||
		codigo(t, rec) != "EMPRESA.INATIVAR_PROPRIA_EMPRESA" {
		t.Fatalf("inativar a própria: %d %s", rec.Code, rec.Body.String())
	}

	daBeta := "/empresas/" + beto.EmpresaID
	if rec := a.chamar(pedido{metodo: "POST", caminho: daBeta + "/inativar", token: op.Token}); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"situacao":"INATIVA"`) {
		t.Fatalf("inativar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: beto.Token}); rec.Code != 401 ||
		codigo(t, rec) != "COMUM.EMPRESA_INATIVA" {
		t.Fatalf("token da empresa inativa: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: daBeta + "/ativar", token: op.Token}); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"situacao":"ATIVA"`) {
		t.Fatalf("ativar: %d %s", rec.Code, rec.Body.String())
	}
}

func TestProvisionarEAdministrador(t *testing.T) {
	a, op, ana, _ := duasEmpresas(t)
	corpo := `{"empresa":{"razaoSocial":"Gama Ltda","cnpj":"98.765.432/0001-98"},"admin":{"nome":"Gil","email":"Gil@Gama.com"}}`
	rec := a.chamar(pedido{metodo: "POST", caminho: "/empresas", token: op.Token, corpo: corpo})
	var r respostaDoProvisionamento
	lerJSON(rec, &r)
	if rec.Code != 201 || rec.Header().Get("Location") != "/empresas/"+r.EmpresaID || r.AdminEmail != "gil@gama.com" || r.AdminUsuario != "gil" ||
		len(r.SenhaProvisoria) != 16 || strings.Join(r.Modulos, ",") != "FINANCEIRO" {
		t.Fatalf("provisionar: %d %s", rec.Code, rec.Body.String())
	}
	if criadas := a.empresasCriadas(); !slices.Contains(criadas, r.EmpresaID) {
		t.Fatalf("aviso de empresa criada: %v (esperava %s)", criadas, r.EmpresaID)
	}
	if tok, _ := a.entrar("gil@gama.com", r.SenhaProvisoria); !tok.SenhaProvisoria {
		t.Fatal("o administrador novo não tem senha provisória")
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/empresas", token: op.Token, corpo: corpo}); rec.Code != 422 ||
		codigo(t, rec) != "EMPRESA.CNPJ_JA_CADASTRADO" {
		t.Fatalf("CNPJ repetido: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/empresas", token: op.Token, corpo: `{"empresa":{}}`}); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "admin é obrigatório") {
		t.Fatalf("corpo vazio: %d %s", rec.Code, rec.Body.String())
	}

	adm := a.chamar(pedido{metodo: "POST", caminho: "/empresas/" + ana.EmpresaID + "/administrador", token: op.Token,
		corpo: `{"nome":"Novo Admin","email":"admin2@alfa.com"}`})
	var novo respostaDoAdministrador
	lerJSON(adm, &novo)
	if adm.Code != 201 || adm.Header().Get("Location") != "/usuarios/"+novo.UsuarioID || novo.EmpresaID != ana.EmpresaID ||
		novo.Email != "admin2@alfa.com" || len(novo.SenhaProvisoria) != 16 {
		t.Fatalf("administrador: %d %s", adm.Code, adm.Body.String())
	}
	aviso := a.emailCom(a.emails(), "seu acesso de administrador")
	if aviso.Para != "admin2@alfa.com" || !strings.Contains(aviso.CorpoHTML, novo.SenhaProvisoria) {
		t.Fatalf("e-mail do administrador: %+v", aviso)
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/empresas/00000000-0000-0000-0000-000000000001/administrador",
		token: op.Token, corpo: `{"nome":"X","email":"x@x.com"}`}); rec.Code != 404 || codigo(t, rec) != "PLATAFORMA.EMPRESA_NAO_ENCONTRADA" {
		t.Fatalf("empresa inexistente: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/empresas/" + ana.EmpresaID + "/administrador", token: op.Token,
		corpo: `{"nome":"X","email":"admin2@alfa.com"}`}); rec.Code != 409 || codigo(t, rec) != "IDENTIDADE_ACESSO.USUARIO_JA_EXISTE" {
		t.Fatalf("e-mail repetido: %d %s", rec.Code, rec.Body.String())
	}
}

func TestAlterarDominioDaEmpresa(t *testing.T) {
	a, op, ana, beto := duasEmpresas(t)
	caio := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Caio","email":"caio@alfa.com.br","senha":"senha-do-caio"}`)
	rec := a.chamar(pedido{metodo: "PUT", caminho: "/empresas/" + ana.EmpresaID + "/dominio", token: ana.Token,
		corpo: `{"dominio":" AlfaObras.com.br "}`})
	var r respostaDoDominio
	lerJSON(rec, &r)
	if rec.Code != 200 || r.Dominio != "alfaobras.com.br" || r.UsuariosMigrados != 1 || r.Email != "ana@gmail.com" ||
		r.Token == nil || *r.Tipo != "Bearer" {
		t.Fatalf("domínio pela gestora: %d %s", rec.Code, rec.Body.String())
	}
	if u, _, _ := a.m.usuarios.buscar(context.Background(), caio.ID); u.Email != "caio@alfaobras.com.br" {
		t.Fatalf("login migrado: %s", u.Email)
	}
	if me := a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: *r.Token}); me.Code != 200 {
		t.Fatalf("token novo: %d", me.Code)
	}
	casos := map[string]string{
		`{"dominio":"sem ponto"}`:   "EMPRESA.DOMINIO_INVALIDO",
		`{"dominio":"beta.com.br"}`: "EMPRESA.DOMINIO_JA_CADASTRADO",
	}
	for corpo, esperado := range casos {
		if rec := a.chamar(pedido{metodo: "PUT", caminho: "/empresas/" + ana.EmpresaID + "/dominio", token: ana.Token,
			corpo: corpo}); rec.Code != 422 || codigo(t, rec) != esperado {
			t.Fatalf("%s: %d %s", corpo, rec.Code, rec.Body.String())
		}
	}
	rec = a.chamar(pedido{metodo: "PUT", caminho: "/empresas/" + beto.EmpresaID + "/dominio", token: op.Token,
		corpo: `{"dominio":"betareformas.com.br"}`})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"token":null`) ||
		!strings.Contains(rec.Body.String(), `"email":"op@modul.com.br"`) {
		t.Fatalf("domínio pelo operador: %d %s", rec.Code, rec.Body.String())
	}
}

func TestExclusaoDeEmpresaEmEtapas(t *testing.T) {
	a, op, ana, beto := duasEmpresas(t)
	ctx := context.Background()
	var limpezas []string
	a.m.RegistrarLimpeza("teste", func(_ context.Context, e tenant.EmpresaID, _ int) (int, error) {
		limpezas = append(limpezas, e.String())
		if len(limpezas) == 1 {
			return 1, nil
		}
		return 0, nil
	})
	// A Beta tem convite e um pedido pendente: tudo sai junto.
	token := a.gerarConvite(beto.Token)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/convites/" + token + "/pedidos",
		corpo: `{"nome":"Dani","email":"dani@mail.com"}`}); rec.Code != 202 {
		t.Fatalf("pedido: %d", rec.Code)
	}
	caminho := "/empresas/" + beto.EmpresaID
	if rec := a.chamar(pedido{metodo: "DELETE", caminho: caminho, token: op.Token}); rec.Code != 422 ||
		codigo(t, rec) != "PLATAFORMA.EMPRESA_NAO_INATIVA" {
		t.Fatalf("excluir ativa: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "DELETE", caminho: "/empresas/00000000-0000-0000-0000-000000000001", token: op.Token}); rec.Code != 404 ||
		codigo(t, rec) != "PLATAFORMA.EMPRESA_NAO_ENCONTRADA" {
		t.Fatalf("excluir inexistente: %d %s", rec.Code, rec.Body.String())
	}
	a.chamar(pedido{metodo: "POST", caminho: caminho + "/inativar", token: op.Token})
	for i := 0; i < 2; i++ {
		if rec := a.chamar(pedido{metodo: "DELETE", caminho: caminho, token: op.Token}); rec.Code != 204 {
			t.Fatalf("excluir: %d %s", rec.Code, rec.Body.String())
		}
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: caminho, token: op.Token}); !strings.Contains(rec.Body.String(), `"situacao":"EXCLUINDO"`) {
		t.Fatalf("em exclusão: %s", rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "POST", caminho: caminho + "/ativar", token: op.Token}); rec.Code != 422 ||
		codigo(t, rec) != "EMPRESA.EMPRESA_EM_EXCLUSAO" {
		t.Fatalf("ativar em exclusão: %d %s", rec.Code, rec.Body.String())
	}

	if err := a.m.ContinuarExclusoes(ctx); err != nil {
		t.Fatal(err)
	}
	if len(limpezas) != 2 || limpezas[0] != beto.EmpresaID {
		t.Fatalf("limpezas dos módulos: %v", limpezas)
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: caminho, token: op.Token}); rec.Code != 404 {
		t.Fatalf("empresa excluída: %d", rec.Code)
	}
	if _, existe, _ := a.m.usuarios.buscarPorEmail(ctx, "beto@gmail.com"); existe {
		t.Fatal("o usuário da empresa excluída ficou")
	}
	if pendente, _ := a.m.pedidoPendenteComEmail(ctx, "dani@mail.com"); pendente {
		t.Fatal("o pedido pendente ficou")
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/convites/" + token}); rec.Code != 404 {
		t.Fatalf("convite da empresa excluída: %d", rec.Code)
	}
	// A Alfa não foi tocada; o CNPJ e o e-mail da Beta ficaram livres.
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/usuarios", token: ana.Token}); !strings.Contains(rec.Body.String(), "ana@gmail.com") {
		t.Fatalf("Alfa: %s", rec.Body.String())
	}
	a.cadastrar(cadastroDaEmpresaB)
}

// Telefone e endereço: opcionais, normalizados; ausentes no PUT = mantém; vazios = apaga.
func TestTelefoneEEnderecoDaEmpresa(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	caminho := "/empresas/" + ana.EmpresaID
	rec := a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token, corpo: `{"razaoSocial":"Alfa Ltda",
		"telefone":"+55 (47) 98888-7777","endereco":{"cep":"89010-000","logradouro":" Rua XV ","numero":"10",
		"bairro":"Centro","cidade":"Blumenau","uf":"sc"}}`})
	var e respostaDaEmpresa
	lerJSON(rec, &e)
	if rec.Code != 200 || e.Telefone == nil || *e.Telefone != "47988887777" || e.Endereco == nil ||
		*e.Endereco != (Endereco{Cep: "89010000", Logradouro: "Rua XV", Numero: "10", Bairro: "Centro", Cidade: "Blumenau", Uf: "SC"}) {
		t.Fatalf("gravar: %d %s", rec.Code, rec.Body.String())
	}
	// sem os campos: mantém
	rec = a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token, corpo: `{"razaoSocial":"Alfa Ltda"}`})
	lerJSON(rec, &e)
	if rec.Code != 200 || e.Telefone == nil || e.Endereco == nil {
		t.Fatalf("manter: %d %s", rec.Code, rec.Body.String())
	}
	for corpo, campo := range map[string]string{
		`{"razaoSocial":"A","telefone":"1234"}`:                                                                               "telefone",
		`{"razaoSocial":"A","endereco":{"cep":"123"}}`:                                                                        "endereco.cep",
		`{"razaoSocial":"A","endereco":{"cep":"89010000","logradouro":"R"}}`:                                                  "endereco.",
		`{"razaoSocial":"A","endereco":{"cep":"89010000","logradouro":"R","numero":"1","bairro":"B","cidade":"C","uf":"XX"}}`: "endereco.uf",
	} {
		if rec := a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token, corpo: corpo}); rec.Code != 400 ||
			!strings.Contains(rec.Body.String(), `"campo":"`+campo) {
			t.Fatalf("%s: %d %s", corpo, rec.Code, rec.Body.String())
		}
	}
	// vazios: apaga
	rec = a.chamar(pedido{metodo: "PUT", caminho: caminho, token: ana.Token,
		corpo: `{"razaoSocial":"Alfa Ltda","telefone":"","endereco":{"cep":"","logradouro":""}}`})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"telefone":null`) ||
		!strings.Contains(rec.Body.String(), `"endereco":null`) {
		t.Fatalf("apagar: %d %s", rec.Code, rec.Body.String())
	}
}

// GET /cep/{cep}: o ViaCEP pelo backend (a CSP do front só deixa a API).
func TestBuscarCep(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/89010000/json/":
			_, _ = w.Write([]byte(`{"cep":"89010-000","logradouro":"Rua XV de Novembro","bairro":"Centro",` +
				`"localidade":"Blumenau","uf":"SC"}`))
		case "/99999999/json/":
			_, _ = w.Write([]byte(`{"erro":"true"}`))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	a.m.cfg.URLDoCep = srv.URL
	rec := a.chamar(pedido{metodo: "GET", caminho: "/cep/89010-000", token: ana.Token})
	if rec.Code != 200 || rec.Body.String() == "" || !strings.Contains(rec.Body.String(),
		`"cep":"89010000","logradouro":"Rua XV de Novembro","bairro":"Centro","cidade":"Blumenau","uf":"SC"`) {
		t.Fatalf("cep: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/cep/99999999", token: ana.Token}); rec.Code != 404 ||
		codigo(t, rec) != "PLATAFORMA.CEP_NAO_ENCONTRADO" {
		t.Fatalf("não encontrado: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/cep/11111111", token: ana.Token}); rec.Code != 503 ||
		codigo(t, rec) != "PLATAFORMA.CEP_INDISPONIVEL" {
		t.Fatalf("fora do ar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/cep/123", token: ana.Token}); rec.Code != 400 {
		t.Fatalf("cep curto: %d %s", rec.Code, rec.Body.String())
	}
}

// empresaDoTesteGratis cadastra pelo modal do site (sem CNPJ), faz o primeiro acesso e devolve o token e a empresa.
func (a *ambiente) empresaDoTesteGratis(corpo string) (token, empresaID string) {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: corpo})
	if rec.Code != http.StatusCreated {
		a.t.Fatalf("teste grátis: %d %s", rec.Code, rec.Body.String())
	}
	var r respostaDoTesteGratis
	lerJSON(rec, &r)
	achados := senhaNoEmail.FindAllStringSubmatch(a.emailCom(a.emails(), "teste grátis").CorpoHTML, -1)
	tok, _ := a.entrar(r.Usuario, achados[1][1])
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/primeiro-acesso", token: tok.Token,
		corpo: `{"senhaAtual":"` + achados[1][1] + `","novaSenha":"senha-nova-1"}`}); rec.Code != 200 {
		a.t.Fatalf("primeiro acesso: %d %s", rec.Code, rec.Body.String())
	}
	novo, _ := a.entrar(r.Usuario, "senha-nova-1")
	u, _, _ := a.m.usuarios.buscarPorEmail(a.t.Context(), r.Email)
	return novo.Token, u.EmpresaID
}

// A empresa do teste grátis informa o CNPJ uma vez, em Minha Empresa; depois ele não muda.
func TestCnpjDaEmpresaSemCnpj(t *testing.T) {
	a, op, _, _ := duasEmpresas(t) // a Alfa tem o CNPJ 11.444.777/0001-61
	token, id := a.empresaDoTesteGratis(corpoDoTesteGratis)
	caminho := "/empresas/" + id
	put := func(corpo string) *httptest.ResponseRecorder {
		return a.chamar(pedido{metodo: "PUT", caminho: caminho, token: token, corpo: corpo})
	}
	// Ausente ou vazio: continua sem CNPJ.
	if rec := put(`{"razaoSocial":"Casa Nova Reformas Ltda"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"cnpj":""`) {
		t.Fatalf("sem cnpj: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"razaoSocial":"Casa Nova Reformas Ltda","cnpj":""}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"cnpj":""`) {
		t.Fatalf("cnpj vazio: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"razaoSocial":"Casa Nova Reformas Ltda","cnpj":"45.398.765/0001-61"}`); rec.Code != 422 ||
		codigo(t, rec) != "EMPRESA.CNPJ_INVALIDO" {
		t.Fatalf("inválido: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"razaoSocial":"Casa Nova Reformas Ltda","cnpj":"11.444.777/0001-61"}`); rec.Code != 422 ||
		codigo(t, rec) != "EMPRESA.CNPJ_JA_CADASTRADO" {
		t.Fatalf("de outra empresa: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"razaoSocial":"Casa Nova Reformas Ltda","cnpj":"45.398.765/0001-60"}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"cnpj":"45.398.765/0001-60"`) {
		t.Fatalf("informar: %d %s", rec.Code, rec.Body.String())
	}
	if usado, _ := a.m.empresas.existe(t.Context(), "CNPJ#45398765000160"); !usado {
		t.Fatal("CNPJ# não gravado")
	}
	// O mesmo (com ou sem máscara) passa; outro não.
	if rec := put(`{"razaoSocial":"Casa Nova","cnpj":"45398765000160"}`); rec.Code != 200 {
		t.Fatalf("o mesmo: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"razaoSocial":"Casa Nova","cnpj":"11.222.333/0001-81"}`); rec.Code != 422 ||
		codigo(t, rec) != "PLATAFORMA.CNPJ_NAO_MUDA" {
		t.Fatalf("trocar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"razaoSocial":"Casa Nova","cnpj":""}`); rec.Code != 422 || codigo(t, rec) != "PLATAFORMA.CNPJ_NAO_MUDA" {
		t.Fatalf("apagar: %d %s", rec.Code, rec.Body.String())
	}
	// Outra empresa sem CNPJ não pega o mesmo.
	outro, outraID := a.empresaDoTesteGratis(strings.Replace(corpoDoTesteGratis, "Carla@Gmail.com", "dora@gmail.com", 1))
	if rec := a.chamar(pedido{metodo: "PUT", caminho: "/empresas/" + outraID, token: outro,
		corpo: `{"razaoSocial":"Dora","cnpj":"45.398.765/0001-60"}`}); rec.Code != 422 || codigo(t, rec) != "EMPRESA.CNPJ_JA_CADASTRADO" {
		t.Fatalf("duplicado: %d %s", rec.Code, rec.Body.String())
	}
	// A empresa ainda sem CNPJ é excluída sem tropeçar no CNPJ# que não existe.
	a.chamar(pedido{metodo: "POST", caminho: "/empresas/" + outraID + "/inativar", token: op.Token})
	if rec := a.chamar(pedido{metodo: "DELETE", caminho: "/empresas/" + outraID, token: op.Token}); rec.Code != 204 {
		t.Fatalf("excluir: %d %s", rec.Code, rec.Body.String())
	}
	if err := a.m.ContinuarExclusoes(t.Context()); err != nil {
		t.Fatal(err)
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas/" + outraID, token: op.Token}); rec.Code != 404 {
		t.Fatalf("excluída: %d", rec.Code)
	}
	if usado, _ := a.m.empresas.existe(t.Context(), "CNPJ#45398765000160"); !usado {
		t.Fatal("a exclusão apagou o CNPJ# de outra empresa")
	}
}
