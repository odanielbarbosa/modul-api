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

// Usuario é o cadastro de quem entra no sistema. Um MEMBRO pertence a uma empresa; o OPERADOR da plataforma, a
// nenhuma (EmpresaID vazio).
//
// Versao sobe a cada mudança do cadastro (senha, acessos, situação, nome, e-mail) e vai no token: token com versão
// antiga não vale (a conferência a cada requisição). GeracaoDeSessoes sobe quando todas as sessões do usuário são
// encerradas (sair de todos, troca de senha): sessão de geração antiga não renova.
type Usuario struct {
	ID                     string   `dynamodbav:"id"`
	Tipo                   string   `dynamodbav:"tipo"`
	EmpresaID              string   `dynamodbav:"empresaId,omitempty"`
	Nome                   string   `dynamodbav:"nome"`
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

var errUsuarioJaExiste = erros.Novo(erros.Conflito, "IDENTIDADE_ACESSO.USUARIO_JA_EXISTE", "Já existe um usuário com este e-mail.")

// usuarios guarda os usuários na tabela plataforma:
//   - USUARIO#<id> / META: o cadastro; GSI1 = usuários da empresa (ou os operadores), por nome;
//   - EMAIL#<email> / META: aponta para o usuário; gravado na mesma transação, garante o e-mail único.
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

// itensParaCriar são o usuário e o e-mail único, com as condições "não existe", para entrar numa transação.
func (s usuarios) itensParaCriar(u Usuario) ([]types.TransactWriteItem, error) {
	item, err := itemDoUsuario(u)
	if err != nil {
		return nil, err
	}
	email := chaveDoEmail(u.Email)
	email["usuarioId"] = texto(u.ID)
	return []types.TransactWriteItem{
		{Put: &types.Put{TableName: aws.String(s.tabela), Item: email,
			ConditionExpression: aws.String("attribute_not_exists(PK)")}},
		{Put: &types.Put{TableName: aws.String(s.tabela), Item: item,
			ConditionExpression: aws.String("attribute_not_exists(PK)")}},
	}, nil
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
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDoEmail(email), ConsistentRead: aws.Bool(true),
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

// trocarSenha grava a senha nova, tira a senha provisória, sobe a versão (o token atual deixa de valer) e encerra
// todas as sessões. Condição na versão lida: duas trocas ao mesmo tempo não se sobrepõem.
func (s usuarios) trocarSenha(ctx context.Context, u Usuario, hash string) (Usuario, error) {
	out, err := s.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(s.tabela),
		Key:                 chaveDoUsuario(u.ID),
		UpdateExpression:    aws.String("SET senhaHash = :hash, senhaProvisoria = :falso ADD versao :um, geracaoDeSessoes :um"),
		ConditionExpression: aws.String("versao = :versao"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":hash": texto(hash), ":falso": &types.AttributeValueMemberBOOL{Value: false},
			":um": numero(1), ":versao": numero(u.Versao),
		},
		ReturnValues: types.ReturnValueAllNew,
	})
	if dynamo.CondicaoFalhou(err) {
		return Usuario{}, erros.VersaoDesatualizada
	}
	if err != nil {
		return Usuario{}, err
	}
	var novo Usuario
	err = attributevalue.UnmarshalMap(out.Attributes, &novo)
	return novo, err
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
