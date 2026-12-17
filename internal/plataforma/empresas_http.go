package plataforma

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/eventos"
	"github.com/odanielbarbosa/modul-api/internal/comum/idempotencia"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Empresas (EmpresaController do Java e os controllers de empresa do módulo plataforma): o operador da plataforma
// lista, provisiona, inativa, reativa e exclui; o membro com MINHA_EMPRESA_* lê e altera a própria empresa.
const (
	acessoMinhaEmpresaVisualizar = "MINHA_EMPRESA_VISUALIZAR"
	acessoMinhaEmpresaEditar     = "MINHA_EMPRESA_EDITAR"
)

func (m *Modulo) rotasDeEmpresas(rt *web.Roteador) {
	ler := algumAcesso(acessoEmpresasVisualizar, acessoMinhaEmpresaVisualizar)
	escrever := algumAcesso(acessoEmpresasEditar, acessoMinhaEmpresaEditar)
	operador := auth.ExigirAcesso(acessoEmpresasEditar)
	rt.Handle("GET /empresas", auth.ExigirAcesso(acessoEmpresasVisualizar)(web.Handler(m.listarEmpresas)))
	rt.Handle("POST /empresas", operador(web.Handler(m.provisionarEmpresa)))
	rt.Handle("GET /empresas/{id}", ler(web.Handler(m.buscarEmpresa)))
	rt.Handle("PUT /empresas/{id}", escrever(web.Handler(m.alterarEmpresa)))
	rt.Handle("DELETE /empresas/{id}", operador(web.Handler(m.excluirEmpresa)))
	rt.Handle("POST /empresas/{id}/inativar", escrever(web.Handler(m.inativarEmpresa)))
	rt.Handle("POST /empresas/{id}/ativar", escrever(web.Handler(m.ativarEmpresa)))
	rt.Handle("PUT /empresas/{id}/dominio", escrever(web.Handler(m.alterarDominioDaEmpresa)))
	rt.Handle("GET /cep/{cep}", escrever(web.Handler(m.buscarCep)))
	rt.Handle("POST /empresas/{id}/administrador", operador(web.Handler(m.criarAdministrador)))
	m.rotasDoLogo(rt, escrever)
}

// algumAcesso recusa quem não tem nenhum dos acessos (o hasAnyAuthority do Java): 403 COMUM.ACESSO_NEGADO.
func algumAcesso(acessos ...string) web.Middleware {
	return func(next http.Handler) http.Handler {
		return auth.Exigir(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u, _ := auth.UsuarioDoContexto(r.Context())
			for _, a := range acessos {
				if u.Tem(a) {
					next.ServeHTTP(w, r)
					return
				}
			}
			web.Responder(w, r, erros.Novo(erros.AcessoNegado, "COMUM.ACESSO_NEGADO",
				"Seu usuário não tem permissão para esta operação."))
		}))
	}
}

func errEmpresaDeOutro(id string) error {
	return erros.Novo(erros.AcessoNegado, "EMPRESA.ACESSO_NEGADO", "Acesso negado: a empresa "+id+" não pertence ao usuário.")
}

func errEmpresa(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "EMPRESA."+codigo, mensagem)
}

var errEmpresaEmExclusao = errEmpresa("EMPRESA_EM_EXCLUSAO",
	"A empresa está sendo excluída definitivamente: não dá para mudar a situação dela.")

type respostaDaEmpresa struct {
	ID           string    `json:"id"`
	RazaoSocial  string    `json:"razaoSocial"`
	NomeFantasia *string   `json:"nomeFantasia"`
	Cnpj         string    `json:"cnpj"`
	Telefone     *string   `json:"telefone"`
	Endereco     *Endereco `json:"endereco"`
	Dominio      string    `json:"dominio"`
	Situacao     string    `json:"situacao"`
	CriadaEm     time.Time `json:"criadaEm"`
	Versao       int64     `json:"versao"`
	// LogoAtualizadoEm: quando o logo mudou (null = sem logo); o front põe na URL do logo (?v=) para furar o cache.
	LogoAtualizadoEm *time.Time `json:"logoAtualizadoEm"`
	// TitularID: a titular da conta (null = esta é a titular). Secundarias só na titular.
	TitularID   *string  `json:"titularId"`
	Secundarias []string `json:"secundarias"`
	// Origem do cadastro (anúncio ou link); só nas leituras do operador.
	Origem *OrigemDoCadastro `json:"origem,omitempty"`
}

func daEmpresa(e Empresa) respostaDaEmpresa {
	r := respostaDaEmpresa{ID: e.ID, RazaoSocial: e.RazaoSocial, Cnpj: formatarCnpj(e.Cnpj), Dominio: e.Dominio,
		Situacao: e.Situacao, CriadaEm: instante(e.CriadaEm), Versao: e.Versao}
	if e.NomeFantasia != "" {
		r.NomeFantasia = &e.NomeFantasia
	}
	if e.Telefone != "" {
		r.Telefone = &e.Telefone
	}
	r.Endereco = e.Endereco
	if e.LogoTipo != "" {
		t := instante(e.LogoAtualizadoEm)
		r.LogoAtualizadoEm = &t
	}
	if e.TitularID != "" {
		r.TitularID = &e.TitularID
	}
	r.Secundarias = slices.Sorted(slices.Values(e.Secundarias))
	if r.Secundarias == nil {
		r.Secundarias = []string{}
	}
	return r
}

// empresaAlvo é o isolamento das rotas por id (exigirEmpresaDoUsuario do Java): o membro só a própria empresa (outra
// = 403 EMPRESA.ACESSO_NEGADO); o operador, qualquer uma, com o acesso da operação.
func (m *Modulo) empresaAlvo(r *http.Request, acessoDoOperador string) (Empresa, error) {
	quem, _ := auth.UsuarioDoContexto(r.Context())
	id, err := uuidDoTexto("id", r.PathValue("id"))
	if err != nil {
		return Empresa{}, err
	}
	if (!quem.Operador() || !quem.Tem(acessoDoOperador)) && (quem.Operador() || quem.Empresa.String() != id) {
		return Empresa{}, errEmpresaDeOutro(id)
	}
	e, existe, err := m.empresas.buscar(r.Context(), id)
	if err != nil {
		return Empresa{}, err
	}
	if !existe {
		return Empresa{}, errEmpresaNaoEncontrada(id)
	}
	return e, nil
}

func (m *Modulo) buscarEmpresa(w http.ResponseWriter, r *http.Request) error {
	e, err := m.empresaAlvo(r, acessoEmpresasVisualizar)
	if err != nil {
		return err
	}
	if quem, _ := auth.UsuarioDoContexto(r.Context()); quem.Operador() {
		return web.JSON(w, http.StatusOK, doOperador(e))
	}
	return web.JSON(w, http.StatusOK, daEmpresa(e))
}

// doOperador é a empresa com o que só o operador vê: de onde veio o cadastro.
func doOperador(e Empresa) respostaDaEmpresa {
	r := daEmpresa(e)
	r.Origem = e.Origem
	return r
}

// listarEmpresas: todas as empresas (inclusive em exclusão), com ?situacao=, ?busca= (razão social, nome fantasia ou
// CNPJ) e paginação.
func (m *Modulo) listarEmpresas(w http.ResponseWriter, r *http.Request) error {
	p, err := lerPaginacao(r, "razaoSocial,asc", "razaoSocial", "nomeFantasia", "cnpj", "situacao", "criadaEm")
	if err != nil {
		return err
	}
	q := r.URL.Query()
	situacao := ""
	if s := strings.TrimSpace(q.Get("situacao")); s != "" {
		situacao = strings.ToUpper(s)
		if !contem([]string{EmpresaAtiva, EmpresaInativa, EmpresaSuspensa, EmpresaExcluindo}, situacao) {
			return errEmpresa("DADOS_INVALIDOS", "Situação inválida. Use ATIVA, INATIVA, SUSPENSA ou EXCLUINDO.")
		}
	}
	busca := strings.ToLower(strings.TrimSpace(q.Get("busca")))
	todas, err := m.empresas.todas(r.Context())
	if err != nil {
		return err
	}
	var filtradas []Empresa
	for _, e := range todas {
		if situacao != "" && e.Situacao != situacao {
			continue
		}
		if busca != "" && !strings.Contains(strings.ToLower(e.RazaoSocial), busca) &&
			!strings.Contains(strings.ToLower(e.NomeFantasia), busca) && !strings.Contains(e.Cnpj, busca) {
			continue
		}
		filtradas = append(filtradas, e)
	}
	return web.JSON(w, http.StatusOK, paginar(filtradas, p, chaveDeOrdemDaEmpresa,
		func(e Empresa) string { return e.ID }, doOperador))
}

func chaveDeOrdemDaEmpresa(e Empresa, campo string) string {
	switch campo {
	case "nomeFantasia":
		if e.NomeFantasia == "" {
			return "￿" // nulo por último na ordem crescente, como no Postgres
		}
		return chaveDeTexto(e.NomeFantasia)
	case "cnpj":
		return e.Cnpj
	case "situacao":
		return e.Situacao
	case "criadaEm":
		return strconv.FormatInt(e.CriadaEm+1e15, 10)
	}
	return chaveDeTexto(e.RazaoSocial)
}

// todas lê as empresas (GSI1 EMPRESAS, por razão social).
func (s empresas) todas(ctx context.Context) ([]Empresa, error) {
	indice, campo, _ := dynamo.Indice(1)
	var lista []Empresa
	var inicio map[string]types.AttributeValue
	for {
		out, err := s.c.API.Query(ctx, &dynamodb.QueryInput{
			TableName: aws.String(s.tabela), IndexName: aws.String(indice),
			KeyConditionExpression:    aws.String(campo + " = :pk"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":pk": texto(dynamo.Global("EMPRESAS"))},
			ExclusiveStartKey:         inicio,
		})
		if err != nil {
			return nil, err
		}
		var pagina []Empresa
		if err := attributevalue.UnmarshalListOfMaps(out.Items, &pagina); err != nil {
			return nil, err
		}
		lista = append(lista, pagina...)
		if out.LastEvaluatedKey == nil {
			return lista, nil
		}
		inicio = out.LastEvaluatedKey
	}
}

type pedidoDeAlterarEmpresa struct {
	RazaoSocial  string `json:"razaoSocial" validate:"naovazio" msg:"naovazio:razão social é obrigatória"`
	NomeFantasia string `json:"nomeFantasia"`
	// Telefone e Endereco: ausentes (null) = mantém; "" ou o endereço todo vazio = apaga.
	Telefone *string   `json:"telefone"`
	Endereco *Endereco `json:"endereco"`
	// Cnpj: ausente (null) = mantém. A empresa sem CNPJ (cadastro do teste grátis) informa uma vez; depois não muda
	// (o mesmo CNPJ passa, outro = 422 PLATAFORMA.CNPJ_NAO_MUDA).
	Cnpj   *string `json:"cnpj" validate:"omitnil,max=30" msg:"max:CNPJ inválido"`
	Versao *int64  `json:"versao"`
}

var errCnpjNaoMuda = erros.Novo(erros.RegraDeNegocio, "PLATAFORMA.CNPJ_NAO_MUDA", "O CNPJ não pode ser alterado.")

// cnpjDaAlteracao decide o CNPJ do PUT: o da empresa (ausente, o mesmo, ou vazio para quem ainda não tem) ou, para
// a empresa sem CNPJ, o informado e válido (novo = true: o CNPJ# único entra na transação).
func cnpjDaAlteracao(atual string, pedido *string) (cnpj string, novo bool, err error) {
	if pedido == nil {
		return atual, false, nil
	}
	informado := SomenteDigitos(*pedido)
	if atual != "" {
		if informado != atual {
			return "", false, errCnpjNaoMuda
		}
		return atual, false, nil
	}
	if strings.TrimSpace(*pedido) == "" {
		return "", false, nil
	}
	if !CnpjValido(informado) {
		return "", false, errCnpjInvalido(*pedido)
	}
	return informado, true, nil
}

// alterarEmpresa: razão social, nome fantasia, telefone, endereço e, uma vez, o CNPJ de quem ainda não tem (depois
// ele não muda); versao = trava otimista.
func (m *Modulo) alterarEmpresa(w http.ResponseWriter, r *http.Request) error {
	var pedido pedidoDeAlterarEmpresa
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	e, err := m.empresaAlvo(r, acessoEmpresasEditar)
	if err != nil {
		return err
	}
	if pedido.Versao != nil && *pedido.Versao != e.Versao {
		return erros.VersaoDesatualizada
	}
	depois := e
	depois.RazaoSocial, depois.NomeFantasia = strings.TrimSpace(pedido.RazaoSocial), strings.TrimSpace(pedido.NomeFantasia)
	if pedido.Telefone != nil {
		if depois.Telefone, err = normalizarTelefone(*pedido.Telefone); err != nil {
			return err
		}
	}
	if pedido.Endereco != nil {
		if depois.Endereco, err = normalizarEndereco(*pedido.Endereco); err != nil {
			return err
		}
	}
	cnpjNovo := false
	if depois.Cnpj, cnpjNovo, err = cnpjDaAlteracao(e.Cnpj, pedido.Cnpj); err != nil {
		return err
	}
	var extras []types.TransactWriteItem
	if cnpjNovo {
		if usado, err := m.empresas.existe(r.Context(), dynamo.Global("CNPJ", depois.Cnpj)); err != nil || usado {
			if err != nil {
				return err
			}
			return errCnpjJaCadastrado(depois.Cnpj)
		}
		extras = append(extras, m.empresas.itemDoCnpj(depois))
	}
	salva, err := m.salvarEmpresa(r.Context(), e, depois, extras...)
	if recusado := (*extraRecusado)(nil); errors.As(err, &recusado) && cnpjNovo && recusado.indice == 0 {
		return errCnpjJaCadastrado(depois.Cnpj)
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, daEmpresa(salva))
}

// inativarEmpresa: ninguém dela entra mais (a conferência do token e a renovação da sessão olham a situação da
// empresa). A própria empresa não: perderia o acesso.
func (m *Modulo) inativarEmpresa(w http.ResponseWriter, r *http.Request) error {
	quem, _ := auth.UsuarioDoContexto(r.Context())
	if !quem.Operador() && quem.Empresa.String() == strings.ToLower(strings.TrimSpace(r.PathValue("id"))) {
		return errEmpresa("INATIVAR_PROPRIA_EMPRESA",
			"Não é possível inativar a própria empresa: você perderia o acesso. Peça a outro operador de plataforma.")
	}
	return m.mudarSituacao(w, r, EmpresaInativa)
}

func (m *Modulo) ativarEmpresa(w http.ResponseWriter, r *http.Request) error {
	return m.mudarSituacao(w, r, EmpresaAtiva)
}

func (m *Modulo) mudarSituacao(w http.ResponseWriter, r *http.Request, situacao string) error {
	e, err := m.empresaAlvo(r, acessoEmpresasEditar)
	if err != nil {
		return err
	}
	if e.Situacao == EmpresaExcluindo {
		return errEmpresaEmExclusao
	}
	depois := e
	depois.Situacao = situacao
	salva, err := m.salvarEmpresa(r.Context(), e, depois)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, daEmpresa(salva))
}

func errFluxoNaoEncontrado(codigo, mensagem string) error {
	return erros.Novo(erros.NaoEncontrado, "PLATAFORMA."+codigo, mensagem)
}

// chamadorDoBanco é quem chama, relido do banco (como o identidadeAcessoApi.buscarUsuario dos fluxos do Java).
func (m *Modulo) chamadorDoBanco(ctx context.Context) (Usuario, error) {
	quem, _ := auth.UsuarioDoContexto(ctx)
	u, existe, err := m.usuarios.buscar(ctx, quem.ID.String())
	if err != nil {
		return Usuario{}, err
	}
	if !existe {
		return Usuario{}, errFluxoNaoEncontrado("USUARIO_NAO_ENCONTRADO", "Usuário não encontrado: "+quem.ID.String())
	}
	// Os acessos e a empresa são os da empresa do token.
	return m.naEmpresaOuOrigem(ctx, u, quem.Empresa)
}

type pedidoDeDominio struct {
	Dominio string `json:"dominio" validate:"naovazio" msg:"naovazio:dominio é obrigatório"`
}

type respostaDoDominio struct {
	Dominio          string     `json:"dominio"`
	UsuariosMigrados int        `json:"usuariosMigrados"`
	Email            string     `json:"email"`
	Token            *string    `json:"token"`
	Tipo             *string    `json:"tipo"`
	ExpiraEm         *time.Time `json:"expiraEm"`
	SenhaProvisoria  bool       `json:"senhaProvisoria"`
}

// alterarDominioDaEmpresa troca o domínio e migra os logins nele. O operador (EMPRESAS_EDITAR) em qualquer empresa;
// o membro com MINHA_EMPRESA_EDITAR na própria, e recebe um token novo (o login dele pode ter mudado).
func (m *Modulo) alterarDominioDaEmpresa(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeDominio
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	id, err := uuidDoTexto("id", r.PathValue("id"))
	if err != nil {
		return err
	}
	u, err := m.chamadorDoBanco(ctx)
	if err != nil {
		return err
	}
	plataforma := u.Operador() && contem(u.Acessos, acessoEmpresasEditar)
	propria := !u.Operador() && contem(u.Acessos, acessoMinhaEmpresaEditar) && u.EmpresaID == id
	if !plataforma && !propria {
		return erros.Novo(erros.AcessoNegado, "PLATAFORMA.DOMINIO_ACESSO_NEGADO", "Você não pode alterar o domínio desta empresa.")
	}
	e, existe, err := m.empresas.buscar(ctx, id)
	if err != nil {
		return err
	}
	if !existe {
		return errEmpresaNaoEncontrada(id)
	}
	salva, migrados, err := m.alterarDominio(ctx, e, pedido.Dominio)
	if err != nil {
		return err
	}
	resposta := respostaDoDominio{Dominio: salva.Dominio, UsuariosMigrados: migrados, Email: u.Email}
	if propria {
		if u, err = m.chamadorDoBanco(ctx); err != nil {
			return err
		}
		token, err := m.emissor.Emitir(u.DadosDoToken())
		if err != nil {
			return err
		}
		expira := token.ExpiraEm.UTC()
		resposta.Email, resposta.Token, resposta.Tipo, resposta.ExpiraEm = u.Email, &token.Token, &token.Tipo, &expira
		resposta.SenhaProvisoria = token.SenhaProvisoria
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type pedidoDeAdministrador struct {
	Nome    string `json:"nome" validate:"naovazio" msg:"naovazio:nome é obrigatório"`
	Usuario string `json:"usuario"`
	Email   string `json:"email" validate:"omitempty,email" msg:"email:e-mail inválido"`
}

type respostaDoAdministrador struct {
	UsuarioID       string `json:"usuarioId"`
	EmpresaID       string `json:"empresaId"`
	Usuario         string `json:"usuario"`
	Email           string `json:"email"`
	SenhaProvisoria string `json:"senhaProvisoria"`
}

// criarAdministrador de uma empresa existente (ex.: "sem administrador"), pelo operador: senha provisória na
// resposta e por e-mail.
func (m *Modulo) criarAdministrador(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeAdministrador
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	id, err := uuidDoTexto("id", r.PathValue("id"))
	if err != nil {
		return err
	}
	e, existe, err := m.empresas.buscar(ctx, id)
	if err != nil {
		return err
	}
	if !existe {
		return errFluxoNaoEncontrado("EMPRESA_NAO_ENCONTRADA", "Empresa não encontrada: "+id)
	}
	senha := gerarSenhaProvisoria()
	u, err := m.montarUsuario(ctx, chamadorDoSistema, e.ID, novoUsuario{nome: pedido.Nome, login: pedido.Usuario,
		email: pedido.Email, senha: senha, acessos: catalogo.AcessosDoAdminDaEmpresa(), senhaProvisoria: true})
	if err != nil {
		return err
	}
	var extras []types.TransactWriteItem
	if u.Email != "" {
		assunto, html := emailAdministradorCriado(e.RazaoSocial, u.ComoEntra(), senha, m.cfg.URLDoApp)
		aviso, err := m.emailNaFila(u.Email, assunto, html)
		if err != nil {
			return err
		}
		extras = append(extras, aviso)
	}
	if err := m.gravarUsuarioNovo(ctx, u, extras...); err != nil {
		return err
	}
	idempotencia.MarcarSensivel(ctx)
	w.Header().Set("Location", "/usuarios/"+u.ID)
	return web.JSON(w, http.StatusCreated, respostaDoAdministrador{UsuarioID: u.ID, EmpresaID: e.ID, Usuario: u.Login, Email: u.Email,
		SenhaProvisoria: senha})
}

type pedidoDeProvisionar struct {
	Empresa *struct {
		RazaoSocial  string `json:"razaoSocial" validate:"naovazio" msg:"naovazio:razaoSocial é obrigatória"`
		NomeFantasia string `json:"nomeFantasia"`
		Cnpj         string `json:"cnpj" validate:"naovazio" msg:"naovazio:cnpj é obrigatório"`
	} `json:"empresa" validate:"required" msg:"required:empresa é obrigatória"`
	Admin *struct {
		Nome    string `json:"nome" validate:"naovazio" msg:"naovazio:nome é obrigatório"`
		Usuario string `json:"usuario"`
		Email   string `json:"email" validate:"omitempty,email" msg:"email:e-mail inválido"`
	} `json:"admin" validate:"required" msg:"required:admin é obrigatório"`
	Modulos []string `json:"modulos"`
}

type respostaDoProvisionamento struct {
	EmpresaID       string   `json:"empresaId"`
	AdminUsuario    string   `json:"adminUsuario"`
	AdminEmail      string   `json:"adminEmail"`
	SenhaProvisoria string   `json:"senhaProvisoria"`
	Modulos         []string `json:"modulos"`
}

// provisionarEmpresa: o operador cria uma empresa (domínio derivado da razão social) com o administrador (senha
// provisória na resposta; sem e-mail, como no Java).
//
// Os módulos (os informados ou os do contrato padrão) são do módulo de licenças: a resposta só diz quais (fase 2).
func (m *Modulo) provisionarEmpresa(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeProvisionar
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	cnpj := SomenteDigitos(pedido.Empresa.Cnpj)
	if !CnpjValido(cnpj) {
		return errCnpjInvalido(pedido.Empresa.Cnpj)
	}
	if usado, err := m.empresas.existe(ctx, dynamo.Global("CNPJ", cnpj)); err != nil || usado {
		if err != nil {
			return err
		}
		return errCnpjJaCadastrado(cnpj)
	}
	email := ""
	if strings.TrimSpace(pedido.Admin.Email) != "" {
		var err error
		if email, err = NormalizarEmail(pedido.Admin.Email); err != nil {
			return err
		}
		if _, existe, err := m.usuarios.buscarPorEmail(ctx, email); err != nil || existe {
			if err != nil {
				return err
			}
			return errUsuarioJaExisteCom(email)
		}
	}
	login, err := m.usuarios.loginDoPedido(ctx, pedido.Admin.Usuario, pedido.Admin.Nome)
	if err != nil {
		return err
	}
	idDaEmpresa := uuid.New()
	empresa := Empresa{
		ID: idDaEmpresa.String(), RazaoSocial: strings.TrimSpace(pedido.Empresa.RazaoSocial),
		NomeFantasia: strings.TrimSpace(pedido.Empresa.NomeFantasia), Cnpj: cnpj, Situacao: EmpresaAtiva,
		CriadaEm: m.relogio.Agora().UnixMilli(),
	}
	senha := gerarSenhaProvisoria()
	hash, err := m.senhas.codificar(senha)
	if err != nil {
		return err
	}
	nova, err := m.licencasDaEmpresaNova(ctx, tenant.DoCadastro(idDaEmpresa), pedido.Modulos)
	if err != nil {
		return err
	}
	admin := Usuario{
		ID: uuid.NewString(), Tipo: auth.TipoMembro, EmpresaID: empresa.ID, Nome: strings.TrimSpace(pedido.Admin.Nome),
		Login: login, Email: email, SenhaHash: hash, Acessos: NormalizarAcessos(catalogo.AcessosDoAdminDaEmpresa()),
		Situacao: UsuarioAtivo, CriadoEm: empresa.CriadaEm, SenhaProvisoria: true, PrimeiroAcessoPendente: true,
	}
	for tentativa := 0; ; tentativa++ {
		if empresa.Dominio, err = m.empresas.dominioLivre(ctx, empresa.RazaoSocial); err != nil {
			return err
		}
		err = m.gravarEmpresaNova(ctx, empresa, tenant.DoCadastro(idDaEmpresa), admin, nova.Itens...)
		if !errors.Is(err, errDominioOcupado) || tentativa == 3 {
			break
		}
	}
	if err != nil {
		return err
	}
	idempotencia.MarcarSensivel(ctx)
	w.Header().Set("Location", "/empresas/"+empresa.ID)
	return web.JSON(w, http.StatusCreated, respostaDoProvisionamento{EmpresaID: empresa.ID,
		AdminUsuario: admin.Login, AdminEmail: email, SenhaProvisoria: senha, Modulos: nova.Modulos})
}

// itensParaCriarEmpresa são os itens da empresa nova (CNPJ e domínio únicos, nas posições de posicoes) e, no fim, a
// mensagem EmpresaCriada na fila, para os outros módulos reagirem (o Financeiro cadastra as categorias comuns).
func (m *Modulo) itensParaCriarEmpresa(e Empresa, id tenant.EmpresaID) ([]types.TransactWriteItem, posicoesUnicas, error) {
	itens, posicoes, err := m.empresas.itensParaCriar(e, id)
	if err != nil {
		return nil, posicoes, err
	}
	aviso, err := m.fila.ItemDaTransacao(eventos.EmpresaCriada, eventos.DadosDaEmpresaCriada{EmpresaID: e.ID})
	if err != nil {
		return nil, posicoes, err
	}
	return append(itens, aviso), posicoes, nil
}

// gravarEmpresaNova grava a empresa (CNPJ e domínio únicos), o administrador e as licenças numa transação.
func (m *Modulo) gravarEmpresaNova(ctx context.Context, e Empresa, id tenant.EmpresaID, admin Usuario, licencas ...types.TransactWriteItem) error {
	daEmpresa, posicoes, err := m.itensParaCriarEmpresa(e, id)
	if err != nil {
		return err
	}
	doAdmin, err := m.usuarios.itensParaCriar(admin)
	if err != nil {
		return err
	}
	trilha, err := m.itensDaTrilha(m.registroDaEmpresa(ctx, nil, &e), m.registroDoUsuario(ctx, nil, &admin))
	if err != nil {
		return err
	}
	itens := append(append(append(daEmpresa, doAdmin...), licencas...), trilha...)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	// Posições: CNPJ e domínio (posicoes), a empresa, depois os do administrador.
	switch i := indiceRecusado(err); i {
	case -1:
		return err
	case posicoes.cnpj:
		return errCnpjJaCadastrado(e.Cnpj)
	case posicoes.dominio:
		return errDominioOcupado
	default:
		return errDeUnicidade(itens, i, admin)
	}
}
