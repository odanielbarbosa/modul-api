package plataforma

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/idempotencia"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// CRUD de usuários (UsuarioController do Java). A empresa vem do token: o membro age só na própria empresa (usuário
// de outra empresa = 404, como o RLS do Java); o operador da plataforma mira uma empresa com ?empresaId= (listar) ou
// empresaId no corpo (criar), ou os outros operadores sem ela; ler exige EMPRESAS_VISUALIZAR, escrever
// EMPRESAS_EDITAR.
func (m *Modulo) rotasDeUsuarios(rt *web.Roteador) {
	ver := auth.ExigirAcesso(acessoUsuariosVisualizar)
	editar := auth.ExigirAcesso(acessoUsuariosEditar)
	rt.Handle("GET /usuarios", ver(web.Handler(m.listarUsuarios)))
	rt.Handle("POST /usuarios", editar(web.Handler(m.criarUsuario)))
	rt.Handle("GET /usuarios/administradores-por-empresa",
		auth.ExigirAcesso(acessoEmpresasVisualizar)(web.Handler(m.administradoresPorEmpresa)))
	rt.Handle("GET /usuarios/{id}", ver(web.Handler(m.buscarUsuario)))
	rt.Handle("PUT /usuarios/{id}", editar(web.Handler(m.editarUsuario)))
	rt.Handle("POST /usuarios/{id}/inativar", editar(web.Handler(m.inativarUsuario)))
	rt.Handle("POST /usuarios/{id}/ativar", editar(web.Handler(m.ativarUsuario)))
	rt.Handle("POST /usuarios/{id}/resetar-senha", editar(web.Handler(m.resetarSenha)))
	m.rotasDeConvites(rt, ver, editar)
}

var errSituacaoInvalida = errDadosInvalidos("DADOS_INVALIDOS", "Situação inválida. Use ATIVO ou INATIVO.")

func errUsuarioNaoEncontrado(id string) error {
	return erros.Novo(erros.NaoEncontrado, "IDENTIDADE_ACESSO.USUARIO_NAO_ENCONTRADO", "Usuário não encontrado: "+id)
}

// errParametroInvalido é o 400 do Spring para um parâmetro que não converte (UUID inválido no caminho ou na query).
func errParametroInvalido(nome string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "Parâmetro inválido: "+nome+".")
}

// uuidDoTexto confere o formato do UUID (o Spring recusa antes do controller).
func uuidDoTexto(nome, valor string) (string, error) {
	id, err := uuid.Parse(strings.TrimSpace(valor))
	if err != nil {
		return "", errParametroInvalido(nome)
	}
	return id.String(), nil
}

// usuarioAlvo lê o usuário de uma rota por id. O membro só enxerga a própria empresa (o resto = 404): quem é de lá
// ou, pelo vínculo, a visão de quem veio de outra empresa da conta. O operador enxerga tudo (o cadastro de origem) e
// o chamador confere leitura e escrita.
func (m *Modulo) usuarioAlvo(r *http.Request) (Usuario, chamador, error) {
	quem, _ := auth.UsuarioDoContexto(r.Context())
	ch := chamadorDe(quem)
	id, err := uuidDoTexto("id", r.PathValue("id"))
	if err != nil {
		return Usuario{}, ch, err
	}
	u, existe, err := m.usuarios.buscar(r.Context(), id)
	if err != nil {
		return Usuario{}, ch, err
	}
	if !existe {
		return Usuario{}, ch, errUsuarioNaoEncontrado(id)
	}
	if ch.operador() {
		return u, ch, nil
	}
	visao, membro, err := m.usuarios.naEmpresa(r.Context(), u, ch.empresa)
	if err != nil {
		return Usuario{}, ch, err
	}
	if !membro {
		return Usuario{}, ch, errUsuarioNaoEncontrado(id)
	}
	return visao, ch, nil
}

func (m *Modulo) buscarUsuario(w http.ResponseWriter, r *http.Request) error {
	u, ch, err := m.usuarioAlvo(r)
	if err != nil {
		return err
	}
	if err := ch.exigirPodeVer(u.EmpresaID); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, m.comEmpresaDeOrigem(r.Context(), u))
}

// listarUsuarios: ?situacao=ATIVO|INATIVO, ?busca= (nome ou e-mail, sem diferenciar maiúsculas), paginação e
// ordenação por nome, email, situacao ou criadoEm.
func (m *Modulo) listarUsuarios(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	quem, _ := auth.UsuarioDoContexto(ctx)
	ch := chamadorDe(quem)
	q := r.URL.Query()
	var alvo string
	if ch.operador() && q.Get("empresaId") != "" {
		var err error
		if alvo, err = uuidDoTexto("empresaId", q.Get("empresaId")); err != nil {
			return err
		}
	}
	p, err := lerPaginacao(r, "nome,asc", "nome", "email", "situacao", "criadoEm")
	if err != nil {
		return err
	}
	var particao string
	switch {
	case !ch.operador():
		particao = dynamo.DaEmpresa(quem.Empresa, "USUARIOS")
	case alvo == "":
		particao = dynamo.Global("OPERADORES")
	default:
		if err := ch.exigirPodeVer(alvo); err != nil {
			return err
		}
		particao = dynamo.DaEmpresa(tenant.ParaOperador(uuid.MustParse(alvo)), "USUARIOS")
	}
	situacao := ""
	if s := strings.TrimSpace(q.Get("situacao")); s != "" {
		situacao = strings.ToUpper(s)
		if situacao != UsuarioAtivo && situacao != UsuarioInativo {
			return errSituacaoInvalida
		}
	}
	busca := strings.ToLower(strings.TrimSpace(q.Get("busca")))
	todos, err := m.usuarios.consultarIndice(ctx, particao)
	if err != nil {
		return err
	}
	var filtrados []Usuario
	for _, u := range todos {
		if situacao != "" && u.Situacao != situacao {
			continue
		}
		if busca != "" && !strings.Contains(strings.ToLower(u.Nome), busca) && !strings.Contains(u.Email, busca) {
			continue
		}
		filtrados = append(filtrados, u)
	}
	nomes := map[string]string{}
	if !ch.operador() {
		if nomes, err = m.nomesDaConta(ctx, ch.empresa); err != nil {
			return err
		}
	}
	return web.JSON(w, http.StatusOK, paginar(filtrados, p, chaveDeOrdemDoUsuario,
		func(u Usuario) string { return u.ID }, func(u Usuario) respostaDoUsuario {
			r := doUsuario(u)
			if r.EmpresaDeOrigemID != nil {
				if nome, ok := nomes[*r.EmpresaDeOrigemID]; ok {
					r.EmpresaDeOrigemNome = &nome
				}
			}
			return r
		}))
}

func chaveDeOrdemDoUsuario(u Usuario, campo string) string {
	switch campo {
	case "email":
		return u.Email
	case "situacao":
		return u.Situacao
	case "criadoEm":
		return strconv.FormatInt(u.CriadoEm+1e15, 10) // mesmo número de dígitos: ordem de texto = de número
	}
	return chaveDeTexto(u.Nome)
}

type pedidoDeCriarUsuario struct {
	EmpresaID *string `json:"empresaId" validate:"omitnil,uuid" msg:"uuid:empresaId inválido"`
	Nome      string  `json:"nome" validate:"naovazio" msg:"naovazio:nome é obrigatório"`
	// Usuario é o login antigo (ex.: joao.silva); vazio = gerado do nome.
	Usuario string `json:"usuario"`
	// Email é com o que a pessoa entra. As telas exigem; vazio só para o front antigo (a pessoa entra pelo usuário).
	Email string `json:"email" validate:"omitempty,email" msg:"email:e-mail inválido"`
	// Senha vazia = o sistema gera uma provisória e manda para o e-mail (que passa a ser obrigatório); a pessoa troca
	// no primeiro acesso. Preenchida = senha definitiva escolhida por quem cria (o caminho antigo).
	Senha   string   `json:"senha" validate:"omitempty,min=8,max=72" msg:"min,max:senha deve ter de 8 a 72 caracteres"`
	Acessos []string `json:"acessos"`
}

// novoUsuario é o que se pede para criar (CriarUsuarioCommand do Java).
type novoUsuario struct {
	nome, login, email, senha string
	acessos                   []string
	senhaProvisoria           bool
	emailConfirmado           bool
}

// montarUsuario aplica as regras da criação (CriarUsuarioUseCase): quem pode criar onde, o que pode conceder,
// empresa ativa, e-mail livre, acessos do catálogo. empresa vazia = operador. Não grava: o chamador põe os itens
// (usuarios.itensParaCriar) na transação dele.
// O limite de usuários do plano é conferido na gravação (gravarUsuarioNovo, gravarDecisao).
func (m *Modulo) montarUsuario(ctx context.Context, ch chamador, empresa string, n novoUsuario) (Usuario, error) {
	if err := ch.exigirPodeCriarEm(empresa); err != nil {
		return Usuario{}, err
	}
	if err := ch.exigirPodeConceder(n.acessos); err != nil {
		return Usuario{}, err
	}
	operador := empresa == ""
	if !operador {
		ativa, err := m.empresas.ativa(ctx, idDaEmpresa(empresa))
		if err != nil {
			return Usuario{}, err
		}
		if !ativa {
			return Usuario{}, errDadosInvalidos("EMPRESA_INATIVA", "Empresa inexistente ou inativa.")
		}
	}
	email := ""
	if strings.TrimSpace(n.email) != "" {
		var err error
		if email, err = NormalizarEmail(n.email); err != nil {
			return Usuario{}, err
		}
		if _, existe, err := m.usuarios.buscarPorEmail(ctx, email); err != nil || existe {
			if err != nil {
				return Usuario{}, err
			}
			return Usuario{}, errUsuarioJaExisteCom(email)
		}
	}
	if strings.TrimSpace(n.nome) == "" {
		return Usuario{}, errDadosInvalidos("DADOS_INVALIDOS", "Nome é obrigatório.")
	}
	login, err := m.usuarios.loginDoPedido(ctx, n.login, n.nome)
	if err != nil {
		return Usuario{}, err
	}
	acessos, err := acessosValidados(n.acessos, operador)
	if err != nil {
		return Usuario{}, err
	}
	if err := exigirTamanhoMaximoDaSenha(n.senha); err != nil {
		return Usuario{}, err
	}
	hash, err := m.senhas.codificar(n.senha)
	if err != nil {
		return Usuario{}, err
	}
	agora := m.relogio.Agora().UnixMilli()
	u := Usuario{
		ID: uuid.NewString(), Tipo: auth.TipoMembro, EmpresaID: empresa, Nome: strings.TrimSpace(n.nome), Login: login, Email: email,
		SenhaHash: hash, Acessos: acessos, Situacao: UsuarioAtivo, CriadoEm: agora, SenhaProvisoria: n.senhaProvisoria,
		// Nasce com senha provisória = nunca definiu a própria senha = primeiro acesso pendente (como no Java).
		PrimeiroAcessoPendente: n.senhaProvisoria,
	}
	if operador {
		u.Tipo = auth.TipoOperador
	}
	if n.emailConfirmado {
		u.EmailConfirmadoEm = agora
	}
	return u, nil
}

// gravarUsuarioNovo grava o usuário (e os extras) numa transação, ocupando uma vaga do plano da empresa (422
// IDENTIDADE_ACESSO.LIMITE_DE_USUARIOS sem vaga); e-mail tomado no meio = 409.
func (m *Modulo) gravarUsuarioNovo(ctx context.Context, u Usuario, extras ...types.TransactWriteItem) error {
	itens, err := m.usuarios.itensParaCriar(u)
	if err != nil {
		return err
	}
	trilha, err := m.itensDaTrilha(m.registroDoUsuario(ctx, nil, &u))
	if err != nil {
		return err
	}
	itens = append(itens, extras...)
	return m.comVaga(ctx, u.EmpresaID, func(vaga []types.TransactWriteItem) error {
		// A trilha vai no fim: as posições do usuário (0 e 1) e da vaga não mudam.
		todos := append(append(slices.Clip(itens), vaga...), trilha...)
		_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: todos})
		if vagaDisputada(err, todos) {
			return errVagaDisputada
		}
		if i := indiceRecusado(err); i >= 0 && i < len(itens) {
			return errDeUnicidade(todos, i, u)
		}
		return err
	})
}

// criarUsuario: na empresa do token; empresaId no corpo só vale para o operador (EMPRESAS_EDITAR); o operador sem
// empresaId cria outro operador. Sem senha: provisória gerada e mandada ao e-mail, na mesma transação (troca no
// primeiro acesso). Com senha: definitiva, e-mail opcional e sem confirmar. Login pedido ou gerado do nome.
func (m *Modulo) criarUsuario(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeCriarUsuario
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	ch := chamadorDe(quem)
	alvo := ch.empresa
	if pedido.EmpresaID != nil {
		alvo = uuid.MustParse(*pedido.EmpresaID).String()
	}
	porEmail := pedido.Senha == ""
	if porEmail && strings.TrimSpace(pedido.Email) == "" {
		return errDadosInvalidos("DADOS_INVALIDOS", "Informe o e-mail: a senha de acesso vai para ele.")
	}
	senha := pedido.Senha
	if porEmail {
		senha = gerarSenhaProvisoria()
	}
	u, err := m.montarUsuario(ctx, ch, alvo, novoUsuario{nome: pedido.Nome, login: pedido.Usuario, email: pedido.Email,
		senha: senha, acessos: pedido.Acessos, senhaProvisoria: porEmail})
	if err != nil {
		return err
	}
	var extras []types.TransactWriteItem
	if porEmail {
		// Quem troca a senha que só foi para o e-mail confirma o e-mail (o "esqueci a senha" passa a valer).
		u.SenhaPeloEmail = true
		criador, _, err := m.usuarios.buscar(ctx, quem.ID.String())
		if err != nil {
			return err
		}
		aviso, err := m.emailDoUsuarioAdicionado(ctx, criador.Nome, u, senha)
		if err != nil {
			return err
		}
		extras = append(extras, aviso)
	}
	if err := m.gravarUsuarioNovo(ctx, u, extras...); err != nil {
		return err
	}
	w.Header().Set("Location", "/usuarios/"+u.ID)
	return web.JSON(w, http.StatusCreated, doUsuario(u))
}

// emailDoUsuarioAdicionado monta o aviso "você foi adicionado" com a senha provisória, para a fila na transação.
func (m *Modulo) emailDoUsuarioAdicionado(ctx context.Context, quemAdicionou string, u Usuario, senha string) (types.TransactWriteItem, error) {
	nomeDaEmpresa := "Operação ModuLIA"
	if u.EmpresaID != "" {
		empresa, _, err := m.empresas.buscar(ctx, u.EmpresaID)
		if err != nil {
			return types.TransactWriteItem{}, err
		}
		nomeDaEmpresa = empresa.nomeDeExibicao()
	}
	assunto, html := emailUsuarioAdicionado(u.Nome, quemAdicionou, nomeDaEmpresa, u.ComoEntra(), senha, m.cfg.URLDoApp+"/login")
	return m.emailNaFila(u.Email, assunto, html)
}

type pedidoDeEditarUsuario struct {
	Nome    string   `json:"nome" validate:"naovazio" msg:"naovazio:nome é obrigatório"`
	Acessos []string `json:"acessos"`
	Versao  *int64   `json:"versao"`
	// Usuario troca o login (ausente = mantém).
	Usuario *string `json:"usuario"`
	// Email troca o e-mail de contato (ausente = mantém; "" = tira); o novo fica sem confirmar.
	Email *string `json:"email" validate:"omitnil,omitempty,email" msg:"email:e-mail inválido"`
}

// editarUsuario: nome, acessos e, quando vierem, o usuário e o e-mail; versao = trava otimista. Trocar o usuário não
// derruba as sessões (o token leva o id, não o login). O e-mail e o usuário só mudam pela empresa de origem da pessoa, e
// ninguém tira da empresa o último que gerencia usuários (protecoes.go).
func (m *Modulo) editarUsuario(w http.ResponseWriter, r *http.Request) error {
	var pedido pedidoDeEditarUsuario
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	u, ch, err := m.usuarioAlvo(r)
	if err != nil {
		return err
	}
	if err := ch.exigirPodeGerenciar(u); err != nil {
		return err
	}
	if err := ch.exigirPodeConceder(pedido.Acessos); err != nil {
		return err
	}
	if pedido.Versao != nil && *pedido.Versao != u.Versao {
		return erros.VersaoDesatualizada
	}
	acessos, err := acessosValidados(pedido.Acessos, u.Operador())
	if err != nil {
		return err
	}
	if len(acessos) == 0 && u.DeOutraEmpresa() {
		return errVinculoSemAcessosNaEdicao
	}
	depois := u
	depois.Nome, depois.Acessos = strings.TrimSpace(pedido.Nome), acessos
	if pedido.Usuario != nil {
		if depois.Login, err = NormalizarLogin(*pedido.Usuario); err != nil {
			return err
		}
	}
	if pedido.Email != nil {
		if err := trocarEmail(&depois, *pedido.Email); err != nil {
			return err
		}
	}
	if depois.Email != u.Email || depois.Login != u.Login {
		if err := m.exigirPodeMudarOLogin(r.Context(), ch, u); err != nil {
			return err
		}
	}
	conferencia, err := m.garantirQuemGerencie(r.Context(), ch, u, &depois)
	if err != nil {
		return err
	}
	salvo, err := m.salvarUsuario(r.Context(), u, depois, conferencia...)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, m.comEmpresaDeOrigem(r.Context(), salvo))
}

// inativarUsuario: não entra mais e todas as sessões caem. Ninguém inativa a si mesmo, nem o último que gerencia os
// usuários da empresa (protecoes.go).
func (m *Modulo) inativarUsuario(w http.ResponseWriter, r *http.Request) error {
	u, ch, err := m.usuarioAlvo(r)
	if err != nil {
		return err
	}
	if err := ch.exigirPodeGerenciar(u); err != nil {
		return err
	}
	if u.ID == ch.id {
		return errInativarASiMesmo
	}
	depois := u
	depois.Situacao = UsuarioInativo
	if !u.DeOutraEmpresa() {
		// Inativo na origem não entra em nenhuma empresa: todas as sessões caem. Noutra empresa, só o vínculo fica
		// inativo (a versão nova derruba o token de lá; as sessões das outras empresas seguem).
		depois.GeracaoDeSessoes++
	}
	conferencia, err := m.garantirQuemGerencie(r.Context(), ch, u, &depois)
	if err != nil {
		return err
	}
	salvo, err := m.salvarUsuario(r.Context(), u, depois, conferencia...)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, doUsuario(salvo))
}

// ativarUsuario: o membro inativo que volta ocupa uma vaga do plano da empresa (422
// IDENTIDADE_ACESSO.LIMITE_DE_USUARIOS sem vaga).
func (m *Modulo) ativarUsuario(w http.ResponseWriter, r *http.Request) error {
	u, ch, err := m.usuarioAlvo(r)
	if err != nil {
		return err
	}
	if err := ch.exigirPodeGerenciar(u); err != nil {
		return err
	}
	depois := u
	depois.Situacao = UsuarioAtivo
	var salvo Usuario
	// Quem veio de outra empresa da conta já ocupa a vaga dela (o limite conta pessoas, não vínculos).
	if u.Ativo() || u.Operador() || u.DeOutraEmpresa() {
		salvo, err = m.salvarUsuario(r.Context(), u, depois)
	} else {
		err = m.comVaga(r.Context(), u.EmpresaID, func(vaga []types.TransactWriteItem) error {
			salvo, err = m.salvarUsuario(r.Context(), u, depois, vaga...)
			return err
		})
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, doUsuario(salvo))
}

type respostaDoReset struct {
	UsuarioID       string `json:"usuarioId"`
	Email           string `json:"email"`
	SenhaProvisoria string `json:"senhaProvisoria"`
}

// resetarSenha gera uma senha provisória (9 bytes em base64url, como o Java), devolvida uma vez; as sessões caem e
// o usuário troca a senha no próximo login. A senha vale em todas as empresas da pessoa: ver exigirPodeMudarOLogin.
func (m *Modulo) resetarSenha(w http.ResponseWriter, r *http.Request) error {
	u, ch, err := m.usuarioAlvo(r)
	if err != nil {
		return err
	}
	if err := ch.exigirPodeGerenciar(u); err != nil {
		return err
	}
	if err := m.exigirPodeMudarOLogin(r.Context(), ch, u); err != nil {
		return err
	}
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	senha := base64.RawURLEncoding.EncodeToString(b)
	hash, err := m.senhas.codificar(senha)
	if err != nil {
		return err
	}
	depois := u
	depois.SenhaHash, depois.SenhaProvisoria, depois.SenhaPeloEmail = hash, true, false
	depois.GeracaoDeSessoes++
	salvo, err := m.salvarUsuario(r.Context(), u, depois)
	if err != nil {
		return err
	}
	idempotencia.MarcarSensivel(r.Context())
	return web.JSON(w, http.StatusOK, respostaDoReset{UsuarioID: salvo.ID, Email: salvo.Email, SenhaProvisoria: senha})
}

type administradoresDaEmpresa struct {
	EmpresaID             string `json:"empresaId"`
	AdministradoresAtivos int64  `json:"administradoresAtivos"`
	SemAdministrador      bool   `json:"semAdministrador"`
}

const maximoDeEmpresas = 100

// administradoresPorEmpresa: quantos usuários ATIVOS com USUARIOS_EDITAR cada empresa tem, na ordem pedida (o
// "sem administrador" da lista de Empresas do operador). empresaIds separados por vírgula ou repetidos.
func (m *Modulo) administradoresPorEmpresa(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	quem, _ := auth.UsuarioDoContexto(ctx)
	if !chamadorDe(quem).operadorPlataforma() {
		return errAcessoNegado("ACESSO_NEGADO", "Apenas o operador da plataforma consulta outras empresas.")
	}
	valores, informado := r.URL.Query()["empresaIds"]
	if !informado {
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "Parâmetro obrigatório ausente: empresaIds.")
	}
	var ids []string
	vistos := map[string]bool{}
	for _, valor := range valores {
		for _, parte := range strings.Split(valor, ",") {
			if strings.TrimSpace(parte) == "" {
				continue
			}
			id, err := uuidDoTexto("empresaIds", parte)
			if err != nil {
				return err
			}
			if !vistos[id] {
				vistos[id] = true
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 || len(ids) > maximoDeEmpresas {
		return errDadosInvalidos("DADOS_INVALIDOS", "Informe de 1 a 100 empresas (empresaIds).")
	}
	resposta := make([]administradoresDaEmpresa, 0, len(ids))
	for _, id := range ids {
		usuarios, err := m.usuarios.daEmpresa(ctx, tenant.ParaOperador(uuid.MustParse(id)))
		if err != nil {
			return err
		}
		var ativos int64
		for _, u := range usuarios {
			if gerenciaUsuarios(u) {
				ativos++
			}
		}
		resposta = append(resposta, administradoresDaEmpresa{EmpresaID: id, AdministradoresAtivos: ativos,
			SemAdministrador: ativos == 0})
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// trocarEmail põe o e-mail novo (normalizado; "" tira) e, se mudou, desfaz a confirmação e o link vigente.
func trocarEmail(u *Usuario, novo string) error {
	email := ""
	if strings.TrimSpace(novo) != "" {
		var err error
		if email, err = NormalizarEmail(novo); err != nil {
			return err
		}
	}
	if email != u.Email {
		u.Email, u.EmailConfirmadoEm, u.ConfirmacaoAtual, u.SenhaPeloEmail = email, 0, "", false
	}
	return nil
}
