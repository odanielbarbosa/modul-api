package plataforma

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"sort"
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
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Link de convite e pedidos de acesso (ConviteController, ConvitePublicoController e PedidoDeAcessoController do
// Java). Na tabela plataforma:
//   - EMPRESA#<id> / CONVITE: o link ativo da empresa (hash do token, quando e quem criou); um por empresa;
//   - CONVITE#<hash> / META: aponta para a empresa (abrir o link pelo token);
//   - EMPRESA#<id> / PEDIDO#<id>: o pedido de acesso; decidido, some depois de 90 dias (TTL);
//   - PEDIDO_EMAIL#<email> / <id da empresa>: o pedido pendente daquele e-mail naquela empresa (pedir de novo devolve
//     o mesmo; o "Entrar com o Google" responde "acesso pendente"). Some quando o pedido é decidido.
const (
	situacaoPendente       = "PENDENTE"
	situacaoAprovado       = "APROVADO"
	situacaoRecusado       = "RECUSADO"
	tamanhoMaximoDoConvite = 128
	retencaoDoPedido       = 90 * 24 * time.Hour
	rotaDeUsuariosDoFront  = "/configuracoes/usuarios"
)

var (
	limiteDoConvite    = regraDeLimite{"convite", 30, 10 * time.Minute}
	errConviteInvalido = erros.Novo(erros.NaoEncontrado, "IDENTIDADE_ACESSO.CONVITE_INVALIDO",
		"Link de convite inválido ou desativado. Peça um link novo ao gestor da empresa.")
	errPedidoNaoEncontrado = erros.Novo(erros.NaoEncontrado, "IDENTIDADE_ACESSO.PEDIDO_NAO_ENCONTRADO",
		"Pedido de acesso não encontrado.")
)

func errPedidoJaDecidido(situacao string) error {
	decisao := "recusado"
	if situacao == situacaoAprovado {
		decisao = "aprovado"
	}
	return erros.Novo(erros.Conflito, "IDENTIDADE_ACESSO.PEDIDO_JA_DECIDIDO", "Este pedido de acesso já foi "+decisao+".")
}

func (m *Modulo) rotasDeConvites(rt *web.Roteador, ver, editar web.Middleware) {
	daEmpresa := func(acesso web.Middleware, h web.Handler) http.Handler { return acesso(auth.ExigirEmpresa(h)) }
	rt.Handle("GET /usuarios/convite", daEmpresa(ver, m.consultarConvite))
	rt.Handle("POST /usuarios/convite", daEmpresa(editar, m.gerarConvite))
	rt.Handle("DELETE /usuarios/convite", daEmpresa(editar, m.desativarConvite))
	rt.HandleFunc("GET /convites/{token}", m.abrirConvite)
	rt.HandleFunc("POST /convites/{token}/pedidos", m.pedirAcesso)
	rt.Handle("GET /usuarios/pedidos", daEmpresa(ver, m.listarPedidos))
	rt.Handle("POST /usuarios/pedidos/{id}/aprovar", daEmpresa(editar, m.aprovarPedido))
	rt.Handle("POST /usuarios/pedidos/{id}/recusar", daEmpresa(editar, m.recusarPedido))
}

type convite struct {
	TokenHash string `dynamodbav:"tokenHash"`
	CriadoEm  int64  `dynamodbav:"criadoEm"`
	CriadoPor string `dynamodbav:"criadoPor"`
}

func chaveDoConvite(e tenant.EmpresaID) map[string]types.AttributeValue {
	return chave(dynamo.DaEmpresa(e), "CONVITE")
}

func chaveDoLinkDoConvite(hash string) map[string]types.AttributeValue {
	return chave(dynamo.Global("CONVITE", hash), "META")
}

func (m *Modulo) conviteAtivo(ctx context.Context, e tenant.EmpresaID) (convite, bool, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: chaveDoConvite(e), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return convite{}, false, err
	}
	var c convite
	err = attributevalue.UnmarshalMap(out.Item, &c)
	return c, err == nil, err
}

type respostaDoConvite struct {
	Ativo    bool       `json:"ativo"`
	CriadoEm *time.Time `json:"criadoEm"`
}

func instante(ms int64) time.Time { return time.UnixMilli(ms).UTC() }

func (m *Modulo) consultarConvite(w http.ResponseWriter, r *http.Request) error {
	e, _ := tenant.DoContexto(r.Context())
	c, ativo, err := m.conviteAtivo(r.Context(), e)
	if err != nil {
		return err
	}
	resposta := respostaDoConvite{Ativo: ativo}
	if ativo {
		criado := instante(c.CriadoEm)
		resposta.CriadoEm = &criado
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type respostaDoConviteGerado struct {
	Token    string    `json:"token"`
	CriadoEm time.Time `json:"criadoEm"`
}

// itensParaDesativar tiram o link ativo, com a condição de que ainda seja ele.
func (m *Modulo) itensParaDesativar(e tenant.EmpresaID, atual convite) []types.TransactWriteItem {
	return []types.TransactWriteItem{
		{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chaveDoConvite(e),
			ConditionExpression:       aws.String("tokenHash = :h"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":h": texto(atual.TokenHash)}}},
		{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chaveDoLinkDoConvite(atual.TokenHash)}},
	}
}

// gerarConvite: link novo (o anterior deixa de valer); o token vai na resposta uma vez só.
func (m *Modulo) gerarConvite(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	e, _ := tenant.DoContexto(ctx)
	quem, _ := auth.UsuarioDoContexto(ctx)
	atual, ativo, err := m.conviteAtivo(ctx, e)
	if err != nil {
		return err
	}
	token := gerarTokenOpaco()
	novo := convite{TokenHash: hashDoToken(token), CriadoEm: m.relogio.Agora().UnixMilli(), CriadoPor: quem.ID.String()}
	item, err := attributevalue.MarshalMap(novo)
	if err != nil {
		return err
	}
	for k, v := range chaveDoConvite(e) {
		item[k] = v
	}
	link := chaveDoLinkDoConvite(novo.TokenHash)
	link["empresaId"] = texto(e.String())
	// O link novo substitui o da empresa (condição: ainda é o que foi lido) e o apontador do antigo sai.
	put := &types.Put{TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)")}
	var itens []types.TransactWriteItem
	if ativo {
		put.ConditionExpression = aws.String("tokenHash = :h")
		put.ExpressionAttributeValues = map[string]types.AttributeValue{":h": texto(atual.TokenHash)}
		itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela),
			Key: chaveDoLinkDoConvite(atual.TokenHash)}})
	}
	itens = append(itens, types.TransactWriteItem{Put: put},
		types.TransactWriteItem{Put: &types.Put{TableName: aws.String(m.tabela), Item: link}})
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	if indiceRecusado(err) >= 0 {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, respostaDoConviteGerado{Token: token, CriadoEm: instante(novo.CriadoEm)})
}

// desativarConvite (idempotente). Os pedidos já feitos continuam pendentes.
func (m *Modulo) desativarConvite(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	e, _ := tenant.DoContexto(ctx)
	atual, ativo, err := m.conviteAtivo(ctx, e)
	if err != nil {
		return err
	}
	if ativo {
		_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: m.itensParaDesativar(e, atual)})
		if err != nil && indiceRecusado(err) < 0 {
			return err
		}
	}
	return semConteudo(w)
}

// empresaDoConvite abre o link: a empresa (ativa) dele. Inexistente, desativado ou empresa inativa = 404.
func (m *Modulo) empresaDoConvite(ctx context.Context, token string) (Empresa, error) {
	if strings.TrimSpace(token) == "" || len(token) > tamanhoMaximoDoConvite {
		return Empresa{}, errConviteInvalido
	}
	hash := hashDoToken(token)
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: chaveDoLinkDoConvite(hash), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return Empresa{}, err
	}
	if out.Item == nil {
		return Empresa{}, errConviteInvalido
	}
	var ref struct {
		EmpresaID string `dynamodbav:"empresaId"`
	}
	if err := attributevalue.UnmarshalMap(out.Item, &ref); err != nil {
		return Empresa{}, err
	}
	ativo, existe, err := m.conviteAtivo(ctx, idDaEmpresa(ref.EmpresaID))
	if err != nil {
		return Empresa{}, err
	}
	if !existe || ativo.TokenHash != hash {
		return Empresa{}, errConviteInvalido
	}
	e, existe, err := m.empresas.buscar(ctx, ref.EmpresaID)
	if err != nil {
		return Empresa{}, err
	}
	if !existe || e.Situacao != EmpresaAtiva {
		return Empresa{}, errConviteInvalido
	}
	return e, nil
}

// nomeDeExibicao: o nome fantasia, ou a razão social.
func (e Empresa) nomeDeExibicao() string {
	if strings.TrimSpace(e.NomeFantasia) != "" {
		return e.NomeFantasia
	}
	return e.RazaoSocial
}

func (m *Modulo) abrirConvite(w http.ResponseWriter, r *http.Request) error {
	if err := m.consumir(r.Context(), limiteDoConvite, "GET /convites/*|"+web.IPDoCliente(r)); err != nil {
		return err
	}
	e, err := m.empresaDoConvite(r.Context(), r.PathValue("token"))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, map[string]string{"empresa": e.nomeDeExibicao()})
}

// pedidoDeAcesso é o pedido gravado.
type pedidoDeAcesso struct {
	ID          string `dynamodbav:"id"`
	EmpresaID   string `dynamodbav:"empresaId"`
	Nome        string `dynamodbav:"nome"`
	Email       string `dynamodbav:"email"`
	ViaGoogle   bool   `dynamodbav:"viaGoogle"`
	Situacao    string `dynamodbav:"situacao"`
	CriadoEm    int64  `dynamodbav:"criadoEm"`
	DecididoPor string `dynamodbav:"decididoPor,omitempty"`
	DecididoEm  int64  `dynamodbav:"decididoEm,omitempty"`
}

func chaveDoPedido(e tenant.EmpresaID, id string) map[string]types.AttributeValue {
	return chave(dynamo.DaEmpresa(e), "PEDIDO#"+id)
}

func chaveDoPedidoPendente(email, empresaID string) map[string]types.AttributeValue {
	return chave(dynamo.Global("PEDIDO_EMAIL", email), empresaID)
}

type respostaDoPedido struct {
	ID         string     `json:"id"`
	Nome       string     `json:"nome"`
	Email      string     `json:"email"`
	ViaGoogle  bool       `json:"viaGoogle"`
	Situacao   string     `json:"situacao"`
	CriadoEm   time.Time  `json:"criadoEm"`
	DecididoEm *time.Time `json:"decididoEm"`
}

func doPedido(p pedidoDeAcesso) respostaDoPedido {
	r := respostaDoPedido{ID: p.ID, Nome: p.Nome, Email: p.Email, ViaGoogle: p.ViaGoogle, Situacao: p.Situacao,
		CriadoEm: instante(p.CriadoEm)}
	if p.DecididoEm != 0 {
		d := instante(p.DecididoEm)
		r.DecididoEm = &d
	}
	return r
}

type pedidoDePedirAcesso struct {
	Nome             string `json:"nome" validate:"max=150" msg:"max:nome deve ter no máximo 150 caracteres"`
	Email            string `json:"email" validate:"omitempty,email,max=255" msg:"email:e-mail inválido|max:e-mail grande demais"`
	CredencialGoogle string `json:"credencialGoogle" validate:"max=4096" msg:"max:credencial grande demais"`
}

// pedirAcesso pela página do link (público): 202 {"situacao":"PENDENTE"}. Pedir de novo devolve o mesmo; e-mail
// que já tem usuário = 409. Os gestores (USUARIOS_EDITAR, ativos) recebem um e-mail.
func (m *Modulo) pedirAcesso(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.consumir(ctx, limiteDoConvite, "POST /convites/*/pedidos|"+web.IPDoCliente(r)); err != nil {
		return err
	}
	var corpo pedidoDePedirAcesso
	if err := web.LerJSON(r, &corpo); err != nil {
		return err
	}
	empresa, err := m.empresaDoConvite(ctx, r.PathValue("token"))
	if err != nil {
		return err
	}
	viaGoogle := strings.TrimSpace(corpo.CredencialGoogle) != ""
	var nome, endereco string
	if viaGoogle {
		conta, err := m.google.verificar(ctx, corpo.CredencialGoogle)
		if err != nil {
			return err
		}
		endereco, nome = conta.Email, conta.Nome
		if strings.TrimSpace(nome) == "" {
			nome = corpo.Nome
		}
		if strings.TrimSpace(nome) == "" {
			nome, _, _ = strings.Cut(conta.Email, "@")
		}
	} else {
		if strings.TrimSpace(corpo.Email) == "" || strings.TrimSpace(corpo.Nome) == "" {
			return errDadosInvalidos("DADOS_INVALIDOS", "Informe nome e e-mail, ou entre com o Google.")
		}
		endereco, nome = corpo.Email, corpo.Nome
	}
	if endereco, err = NormalizarEmail(endereco); err != nil {
		return err
	}
	if _, existe, err := m.usuarios.buscarPorEmail(ctx, endereco); err != nil || existe {
		if err != nil {
			return err
		}
		return errUsuarioJaExisteCom(endereco)
	}
	pendente := map[string]string{"situacao": situacaoPendente}
	marcador := chaveDoPedidoPendente(endereco, empresa.ID)
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(m.tabela), Key: marcador,
		ConsistentRead: aws.Bool(true)})
	if err != nil {
		return err
	}
	if out.Item != nil {
		return web.JSON(w, http.StatusAccepted, pendente)
	}
	nome = strings.TrimSpace(nome)
	if nome == "" {
		return errDadosInvalidos("DADOS_INVALIDOS", "Nome é obrigatório.")
	}
	if len([]rune(nome)) > 150 {
		return errDadosInvalidos("DADOS_INVALIDOS", "Nome deve ter no máximo 150 caracteres.")
	}
	p := pedidoDeAcesso{ID: uuid.NewString(), EmpresaID: empresa.ID, Nome: nome, Email: endereco, ViaGoogle: viaGoogle,
		Situacao: situacaoPendente, CriadoEm: m.relogio.Agora().UnixMilli()}
	e := idDaEmpresa(empresa.ID)
	item, err := attributevalue.MarshalMap(p)
	if err != nil {
		return err
	}
	for k, v := range chaveDoPedido(e, p.ID) {
		item[k] = v
	}
	marcador["pedidoId"] = texto(p.ID)
	itens := []types.TransactWriteItem{
		{Put: &types.Put{TableName: aws.String(m.tabela), Item: marcador, ConditionExpression: aws.String("attribute_not_exists(PK)")}},
		{Put: &types.Put{TableName: aws.String(m.tabela), Item: item}},
	}
	gestores, err := m.usuarios.daEmpresa(ctx, e)
	if err != nil {
		return err
	}
	nomeDaEmpresa := empresa.nomeDeExibicao()
	assunto, html := emailPedidoDeAcesso(p.Nome, p.Email, nomeDaEmpresa, m.cfg.URLDoApp+rotaDeUsuariosDoFront)
	for _, g := range gestores {
		if !g.Ativo() || !contem(g.Acessos, acessoUsuariosEditar) {
			continue
		}
		aviso, err := m.emailNaFila(g.Email, assunto, html)
		if err != nil {
			return err
		}
		itens = append(itens, aviso)
	}
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	if indiceRecusado(err) == 0 {
		return web.JSON(w, http.StatusAccepted, pendente) // outro pedido igual chegou junto
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusAccepted, pendente)
}

// listarPedidos: os pendentes da empresa do token, os mais novos primeiro.
func (m *Modulo) listarPedidos(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	e, _ := tenant.DoContexto(ctx)
	var lista []pedidoDeAcesso
	var inicio map[string]types.AttributeValue
	for {
		out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
			TableName:              aws.String(m.tabela),
			KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :sk)"),
			FilterExpression:       aws.String("situacao = :s"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pk": texto(dynamo.DaEmpresa(e)), ":sk": texto("PEDIDO#"), ":s": texto(situacaoPendente),
			},
			ExclusiveStartKey: inicio, ConsistentRead: aws.Bool(true),
		})
		if err != nil {
			return err
		}
		var pagina []pedidoDeAcesso
		if err := attributevalue.UnmarshalListOfMaps(out.Items, &pagina); err != nil {
			return err
		}
		lista = append(lista, pagina...)
		if out.LastEvaluatedKey == nil {
			break
		}
		inicio = out.LastEvaluatedKey
	}
	sort.SliceStable(lista, func(i, j int) bool { return lista[i].CriadoEm > lista[j].CriadoEm })
	resposta := make([]respostaDoPedido, 0, len(lista))
	for _, p := range lista {
		resposta = append(resposta, doPedido(p))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// pedidoDaRota lê o pedido do caminho, na empresa do token (de outra empresa = 404).
func (m *Modulo) pedidoDaRota(r *http.Request) (pedidoDeAcesso, tenant.EmpresaID, error) {
	e, _ := tenant.DoContexto(r.Context())
	id, err := uuidDoTexto("id", r.PathValue("id"))
	if err != nil {
		return pedidoDeAcesso{}, e, err
	}
	out, err := m.c.API.GetItem(r.Context(), &dynamodb.GetItemInput{TableName: aws.String(m.tabela),
		Key: chaveDoPedido(e, id), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return pedidoDeAcesso{}, e, err
	}
	if out.Item == nil {
		return pedidoDeAcesso{}, e, errPedidoNaoEncontrado
	}
	var p pedidoDeAcesso
	if err := attributevalue.UnmarshalMap(out.Item, &p); err != nil {
		return pedidoDeAcesso{}, e, err
	}
	if p.Situacao != situacaoPendente {
		return pedidoDeAcesso{}, e, errPedidoJaDecidido(p.Situacao)
	}
	return p, e, nil
}

// itensDaDecisao gravam a decisão (só se ainda pendente; primeiro item) e tiram o marcador do pendente.
func (m *Modulo) itensDaDecisao(e tenant.EmpresaID, p pedidoDeAcesso) ([]types.TransactWriteItem, error) {
	item, err := attributevalue.MarshalMap(p)
	if err != nil {
		return nil, err
	}
	for k, v := range chaveDoPedido(e, p.ID) {
		item[k] = v
	}
	item[dynamo.ExpiraEm] = numero(instante(p.DecididoEm).Add(retencaoDoPedido).Unix())
	return []types.TransactWriteItem{
		{Put: &types.Put{TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String("situacao = :p"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":p": texto(situacaoPendente)}}},
		{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chaveDoPedidoPendente(p.Email, p.EmpresaID)}},
	}, nil
}

func (m *Modulo) decidir(p *pedidoDeAcesso, situacao, gestor string) {
	p.Situacao, p.DecididoPor, p.DecididoEm = situacao, gestor, m.relogio.Agora().UnixMilli()
}

type pedidoDeAprovacao struct {
	Acessos *[]string `json:"acessos"`
}

// aprovarPedido cria o usuário (acessos do corpo ou, sem eles, VISUALIZAR dos módulos de negócio que o gestor também
// tem e que estão liberados para a empresa hoje) e avisa a pessoa: pelo Google, entra direto; sem Google, recebe o
// link "defina a sua senha" (7 dias). Conta no limite de usuários do plano (422 IDENTIDADE_ACESSO.LIMITE_DE_USUARIOS).
func (m *Modulo) aprovarPedido(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var corpo pedidoDeAprovacao
	if r.ContentLength != 0 {
		if err := web.LerJSON(r, &corpo); err != nil {
			return err
		}
	}
	p, e, err := m.pedidoDaRota(r)
	if err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	ch := chamadorDe(quem)
	var acessos []string
	if corpo.Acessos != nil {
		acessos = *corpo.Acessos
	} else {
		if acessos, err = m.acessosPadraoDoAprovado(ctx, ch, e); err != nil {
			return err
		}
	}
	u, err := m.montarUsuario(ctx, ch, p.EmpresaID, novoUsuario{nome: p.Nome, email: p.Email, senha: gerarTokenOpaco(),
		acessos: acessos, emailConfirmado: p.ViaGoogle})
	if err != nil {
		return err
	}
	m.decidir(&p, situacaoAprovado, quem.ID.String())
	extras, err := m.itensDaDecisao(e, p)
	if err != nil {
		return err
	}
	linkDefinirSenha := ""
	if !p.ViaGoogle {
		token, hash, item := m.emitirLink(linkDeRedefinicao, u.ID, validadeDoPrimeiro)
		u.RedefinicaoAtual = hash
		extras = append(extras, item)
		linkDefinirSenha = m.cfg.URLDoApp + "/redefinir-senha?token=" + url.QueryEscape(token)
	}
	empresa, _, err := m.empresas.buscar(ctx, p.EmpresaID)
	if err != nil {
		return err
	}
	assunto, html := emailAprovado(u.Nome, u.Email, empresa.nomeDeExibicao(), m.cfg.URLDoApp+"/login", linkDefinirSenha,
		int(validadeDoPrimeiro.Hours()/24))
	aviso, err := m.emailNaFila(u.Email, assunto, html)
	if err != nil {
		return err
	}
	extras = append(extras, aviso)
	err = m.comVaga(ctx, p.EmpresaID, func(vaga []types.TransactWriteItem) error {
		return m.gravarDecisao(ctx, u, append(slices.Clip(extras), vaga...))
	})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, doPedido(p))
}

// gravarDecisao grava o usuário novo junto com a decisão: posições 0-1 são do usuário (e-mail tomado = 409), a 2 é
// o pedido (decidido no meio = 409 já decidido); a vaga do plano tomada no meio = errVagaDisputada.
func (m *Modulo) gravarDecisao(ctx context.Context, u Usuario, extras []types.TransactWriteItem) error {
	itens, err := m.usuarios.itensParaCriar(u)
	if err != nil {
		return err
	}
	trilha, err := m.itensDaTrilha(m.registroDoUsuario(ctx, nil, &u))
	if err != nil {
		return err
	}
	// A trilha vai no fim: as posições dos itens do usuário e da vaga não mudam.
	itens = append(append(itens, extras...), trilha...)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	if vagaDisputada(err, itens) {
		return errVagaDisputada
	}
	switch indiceRecusado(err) {
	case -1:
		return err
	case 0, 1:
		return errUsuarioJaExisteCom(u.Email)
	default:
		return erros.Novo(erros.Conflito, "IDENTIDADE_ACESSO.PEDIDO_JA_DECIDIDO", "Este pedido de acesso já foi decidido.")
	}
}

// acessosPadraoDoAprovado: VISUALIZAR dos recursos de negócio licenciáveis concedidos ao admin da empresa, ligados e
// liberados para a empresa hoje (plano ou licença vigente), que o gestor também tem. Sem o módulo de licenças
// (testes da plataforma), todos os licenciáveis.
func (m *Modulo) acessosPadraoDoAprovado(ctx context.Context, ch chamador, e tenant.EmpresaID) ([]string, error) {
	var acessos []string
	for _, codigo := range catalogo.Licenciaveis() {
		visualizar := codigo + "_VISUALIZAR"
		if !catalogo.AcessoValido(visualizar) || !ch.acessos[visualizar] {
			continue
		}
		liberado, err := m.moduloLiberado(ctx, e, codigo)
		if err != nil {
			return nil, err
		}
		if liberado {
			acessos = append(acessos, visualizar)
		}
	}
	return acessos, nil
}

// moduloLiberado: o módulo está ligado e a empresa tem acesso a ele hoje. Sem o módulo de licenças, sempre.
func (m *Modulo) moduloLiberado(ctx context.Context, e tenant.EmpresaID, codigo string) (bool, error) {
	if m.licencas == nil {
		return true, nil
	}
	ligado, err := m.licencas.ModuloLigado(ctx, codigo)
	if err != nil || !ligado {
		return false, err
	}
	return m.licencas.EmpresaTemAcessoAoModulo(ctx, e, codigo)
}

// recusarPedido e avisa a pessoa por e-mail.
func (m *Modulo) recusarPedido(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	p, e, err := m.pedidoDaRota(r)
	if err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	m.decidir(&p, situacaoRecusado, quem.ID.String())
	itens, err := m.itensDaDecisao(e, p)
	if err != nil {
		return err
	}
	empresa, _, err := m.empresas.buscar(ctx, p.EmpresaID)
	if err != nil {
		return err
	}
	assunto, html := emailRecusado(p.Nome, empresa.nomeDeExibicao())
	aviso, err := m.emailNaFila(p.Email, assunto, html)
	if err != nil {
		return err
	}
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: append(itens, aviso)})
	if indiceRecusado(err) == 0 {
		return erros.Novo(erros.Conflito, "IDENTIDADE_ACESSO.PEDIDO_JA_DECIDIDO", "Este pedido de acesso já foi decidido.")
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, doPedido(p))
}
