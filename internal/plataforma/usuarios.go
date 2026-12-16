package plataforma

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Situações do usuário.
const (
	UsuarioAtivo   = "ATIVO"
	UsuarioInativo = "INATIVO"
)

// IntervaloDoUltimoAcesso é o mínimo entre duas gravações do último acesso (senão seria uma escrita a cada login e
// refresh).
const IntervaloDoUltimoAcesso = time.Hour

// Usuario é o cadastro de quem entra no sistema. Um MEMBRO pertence a uma empresa (a de origem) e pode ser membro de
// outras da mesma conta (OutrasEmpresas); o OPERADOR da plataforma, a nenhuma (EmpresaID vazio).
//
// Versao sobe a cada mudança do cadastro (senha, acessos, situação, nome, e-mail) e vai no token: token com versão
// antiga não vale (a conferência a cada requisição). GeracaoDeSessoes sobe quando todas as sessões do usuário são
// encerradas (sair de todos, troca de senha): sessão de geração antiga não renova.
type Usuario struct {
	ID        string `dynamodbav:"id"`
	Tipo      string `dynamodbav:"tipo"`
	EmpresaID string `dynamodbav:"empresaId,omitempty"`
	Nome      string `dynamodbav:"nome"`
	// Login é o usuário (ex.: joao.silva), o login antigo, único no sistema todo: segue aceito, para quem não tem
	// e-mail (logins.go).
	Login string `dynamodbav:"login,omitempty"`
	// Email é com o que a pessoa entra, único no sistema todo, e para onde vai o link de redefinir a senha (só depois
	// de confirmado). Vazio só em conta criada sem e-mail, que entra pelo Login.
	Email                  string   `dynamodbav:"email"`
	SenhaHash              string   `dynamodbav:"senhaHash"`
	Acessos                []string `dynamodbav:"acessos"`
	Situacao               string   `dynamodbav:"situacao"`
	CriadoEm               int64    `dynamodbav:"criadoEm"`
	SenhaProvisoria        bool     `dynamodbav:"senhaProvisoria"`
	PrimeiroAcessoPendente bool     `dynamodbav:"primeiroAcessoPendente"`
	EmailConfirmadoEm      int64    `dynamodbav:"emailConfirmadoEm,omitempty"`
	UltimoAcessoEm         int64    `dynamodbav:"ultimoAcessoEm,omitempty"`
	Versao                 int64    `dynamodbav:"versao"`
	GeracaoDeSessoes       int64    `dynamodbav:"geracaoDeSessoes"`
	// Hash do link de redefinição de senha e do de confirmação de e-mail vigentes (links.go).
	RedefinicaoAtual string `dynamodbav:"redefinicaoAtual,omitempty"`
	ConfirmacaoAtual string `dynamodbav:"confirmacaoAtual,omitempty"`
	// SenhaPeloEmail: a senha provisória foi só para o e-mail (cadastro do teste grátis). Quem a troca provou que lê
	// o e-mail: ele fica confirmado (trocouASenhaDoEmail). Qualquer outra troca de senha ou de e-mail desliga.
	SenhaPeloEmail bool `dynamodbav:"senhaPeloEmail,omitempty"`
	// OutrasEmpresas: as empresas da conta, além da de origem (EmpresaID), em que a pessoa é membro (um vínculo
	// MEMBRO# em cada uma; ver multiempresa.go). Vazio = só a de origem.
	OutrasEmpresas []string `dynamodbav:"outrasEmpresas,stringset,omitempty"`
	// UltimaEmpresaID: a empresa em que a pessoa entrou por último (o login volta para ela).
	UltimaEmpresaID string `dynamodbav:"ultimaEmpresaId,omitempty"`

	// origem: preenchida quando este Usuario é a visão da pessoa noutra empresa (projetar); nil = o cadastro.
	origem *origemDoMembro
}

// trocouASenhaDoEmail: o dono trocou a senha provisória que só foi para o e-mail; o e-mail fica confirmado.
func (u *Usuario) trocouASenhaDoEmail(agora int64) {
	if u.SenhaPeloEmail && u.EmailConfirmadoEm == 0 {
		u.EmailConfirmadoEm = agora
	}
	u.SenhaPeloEmail = false
}

// ComoEntra é o que a pessoa digita para entrar: o e-mail ou, sem ele, o usuário.
func (u Usuario) ComoEntra() string {
	if u.Email != "" {
		return u.Email
	}
	return u.Login
}

// Operador diz se é o operador da plataforma.
func (u Usuario) Operador() bool { return u.Tipo == auth.TipoOperador }

// Ativo diz se o usuário pode entrar.
func (u Usuario) Ativo() bool { return u.Situacao == UsuarioAtivo }

// Empresa do membro (inválida para o operador).
func (u Usuario) Empresa() tenant.EmpresaID {
	id, err := uuid.Parse(u.EmpresaID)
	if err != nil {
		return tenant.EmpresaID{}
	}
	return tenant.DoCadastro(id)
}

// DadosDoToken monta o token de acesso do estado atual do usuário.
func (u Usuario) DadosDoToken() auth.DadosDoToken {
	versao := u.Versao
	d := auth.DadosDoToken{
		UsuarioID: uuid.MustParse(u.ID), Acessos: u.Acessos, Versao: &versao, SenhaProvisoria: u.SenhaProvisoria,
	}
	if !u.Operador() {
		d.EmpresaID = uuid.MustParse(u.EmpresaID)
	}
	return d
}

// padraoDeEmail é o do Java (Email.java): algo@algo.algo, sem espaços.
var padraoDeEmail = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// NormalizarEmail deixa o e-mail como o Java guarda (minúsculo, sem espaços nas pontas) e confere o formato.
func NormalizarEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if !padraoDeEmail.MatchString(email) {
		return "", erros.Novo(erros.RegraDeNegocio, "IDENTIDADE_ACESSO.EMAIL_INVALIDO", "E-mail inválido: "+email)
	}
	return email, nil
}

// NormalizarAcessos aplica as regras do Java: maiúsculo, sem espaços, sem repetição, em ordem, e EDITAR implica
// VISUALIZAR do mesmo recurso.
func NormalizarAcessos(acessos []string) []string {
	conjunto := map[string]bool{}
	for _, a := range acessos {
		if a = strings.ToUpper(strings.TrimSpace(a)); a != "" {
			conjunto[a] = true
		}
	}
	for a := range conjunto {
		if recurso, ok := strings.CutSuffix(a, "_EDITAR"); ok {
			conjunto[recurso+"_VISUALIZAR"] = true
		}
	}
	lista := make([]string, 0, len(conjunto))
	for a := range conjunto {
		lista = append(lista, a)
	}
	sort.Strings(lista)
	return lista
}

// usuarios guarda os usuários na tabela plataforma:
//   - USUARIO#<id> / META: o cadastro; GSI1 = usuários da empresa (ou os operadores), por nome;
//   - LOGIN#<usuário> / META: aponta para o usuário; garante o login único;
//   - EMAIL#<email> / META: aponta para o usuário (quando tem e-mail); garante o e-mail único, o
//     login. Os dois são gravados na mesma transação do usuário.
type usuarios struct {
	c      *dynamo.Cliente
	tabela string
}

func chaveDoUsuario(id string) map[string]types.AttributeValue {
	return chave(dynamo.Global("USUARIO", id), "META")
}

func chaveDoEmail(email string) map[string]types.AttributeValue {
	return chave(dynamo.Global("EMAIL", email), "META")
}

func chaveDoLogin(login string) map[string]types.AttributeValue {
	return chave(dynamo.Global(prefixoDoLogin, login), "META")
}

// itemDoUsuario monta o item com as chaves e o índice da lista de usuários.
func itemDoUsuario(u Usuario) (map[string]types.AttributeValue, error) {
	item, err := attributevalue.MarshalMap(u)
	if err != nil {
		return nil, err
	}
	for k, v := range chaveDoUsuario(u.ID) {
		item[k] = v
	}
	_, pk, sk := dynamo.Indice(1)
	if u.Operador() {
		item[pk] = texto(dynamo.Global("OPERADORES"))
	} else {
		item[pk] = texto(dynamo.DaEmpresa(u.Empresa(), "USUARIOS"))
	}
	item[sk] = texto(strings.ToLower(u.Nome) + "#" + u.ID)
	return item, nil
}

// itensParaCriar são o usuário, o login único e o e-mail único (se houver), com as condições "não existe", para
// entrar numa transação. Recusa num deles: errDeUnicidade diz qual.
func (s usuarios) itensParaCriar(u Usuario) ([]types.TransactWriteItem, error) {
	item, err := itemDoUsuario(u)
	if err != nil {
		return nil, err
	}
	itens := []types.TransactWriteItem{}
	if u.Email != "" {
		itens = append(itens, s.apontador(chaveDoEmail(u.Email), u.ID))
	}
	itens = append(itens, types.TransactWriteItem{Put: &types.Put{TableName: aws.String(s.tabela), Item: item,
		ConditionExpression: aws.String("attribute_not_exists(PK)")}})
	if u.Login != "" {
		itens = append(itens, s.apontador(chaveDoLogin(u.Login), u.ID))
	}
	return itens, nil
}

// apontador é o item que aponta para o usuário (login ou e-mail), gravado só se ainda não existe.
func (s usuarios) apontador(chave map[string]types.AttributeValue, usuarioID string) types.TransactWriteItem {
	chave["usuarioId"] = texto(usuarioID)
	return types.TransactWriteItem{Put: &types.Put{TableName: aws.String(s.tabela), Item: chave,
		ConditionExpression: aws.String("attribute_not_exists(PK)")}}
}

// errDeUnicidade é o 409 do item recusado na posição i: login ou e-mail já usados (outro tipo de item: o genérico).
func errDeUnicidade(itens []types.TransactWriteItem, i int, u Usuario) error {
	if i >= 0 && i < len(itens) && itens[i].Put != nil {
		if pk, ok := itens[i].Put.Item[dynamo.PK].(*types.AttributeValueMemberS); ok &&
			strings.HasPrefix(pk.Value, prefixoDoLogin+"#") {
			return errLoginEmUso(u.Login)
		}
	}
	if u.Email == "" {
		return errLoginEmUso(u.Login)
	}
	return errUsuarioJaExisteCom(u.Email)
}

// buscar lê o usuário pelo id. Falso se não existe.
func (s usuarios) buscar(ctx context.Context, id string) (Usuario, bool, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Usuario{}, false, nil
	}
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDoUsuario(id), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return Usuario{}, false, err
	}
	var u Usuario
	err = attributevalue.UnmarshalMap(out.Item, &u)
	return u, err == nil, err
}

// buscarPorEmail lê o usuário pelo e-mail (já normalizado).
func (s usuarios) buscarPorEmail(ctx context.Context, email string) (Usuario, bool, error) {
	return s.buscarPeloApontador(ctx, chaveDoEmail(email))
}

// buscarPorLogin lê o usuário pelo login (já normalizado).
func (s usuarios) buscarPorLogin(ctx context.Context, login string) (Usuario, bool, error) {
	return s.buscarPeloApontador(ctx, chaveDoLogin(login))
}

// buscarPorIdentificacao lê o usuário pelo que a pessoa digitou no login: com @, o e-mail; sem, o usuário
// (o login antigo).
func (s usuarios) buscarPorIdentificacao(ctx context.Context, identificacao string) (Usuario, bool, error) {
	identificacao = strings.ToLower(strings.TrimSpace(identificacao))
	if strings.Contains(identificacao, "@") {
		email, err := NormalizarEmail(identificacao)
		if err != nil {
			return Usuario{}, false, nil
		}
		return s.buscarPorEmail(ctx, email)
	}
	login, err := NormalizarLogin(identificacao)
	if err != nil {
		return Usuario{}, false, nil
	}
	return s.buscarPorLogin(ctx, login)
}

func (s usuarios) buscarPeloApontador(ctx context.Context, chave map[string]types.AttributeValue) (Usuario, bool, error) {
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chave, ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return Usuario{}, false, err
	}
	var ref struct {
		UsuarioID string `dynamodbav:"usuarioId"`
	}
	if err := attributevalue.UnmarshalMap(out.Item, &ref); err != nil {
		return Usuario{}, false, err
	}
	return s.buscar(ctx, ref.UsuarioID)
}

// encerrarSessoes faz todas as sessões do usuário deixarem de renovar (sobe a geração delas).
func (s usuarios) encerrarSessoes(ctx context.Context, id string) error {
	_, err := s.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(s.tabela),
		Key:                       chaveDoUsuario(id),
		UpdateExpression:          aws.String("ADD geracaoDeSessoes :um"),
		ConditionExpression:       aws.String("attribute_exists(PK)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":um": numero(1)},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// registrarAcesso grava o último acesso, no máximo uma vez por IntervaloDoUltimoAcesso. Não mexe na versão.
func (s usuarios) registrarAcesso(ctx context.Context, id string, agora time.Time) error {
	_, err := s.c.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:        aws.String(s.tabela),
		Key:              chaveDoUsuario(id),
		UpdateExpression: aws.String("SET ultimoAcessoEm = :agora"),
		ConditionExpression: aws.String("attribute_exists(PK) AND " +
			"(attribute_not_exists(ultimoAcessoEm) OR ultimoAcessoEm < :limite)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":agora":  numero(agora.UnixMilli()),
			":limite": numero(agora.Add(-IntervaloDoUltimoAcesso).UnixMilli()),
		},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

func chave(pk, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: texto(pk), dynamo.SK: texto(sk)}
}

func texto(s string) types.AttributeValue { return &types.AttributeValueMemberS{Value: s} }

func numero(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}
