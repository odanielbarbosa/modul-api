package plataforma

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
)

// Links de uso único que vão por e-mail (redefinição de senha e confirmação de e-mail), como RedefinicaoSenha e
// ConfirmacaoDeEmail do Java: o token aleatório (256 bits) só vai no link; o banco guarda o hash (SHA-256).
//   - <TIPO>#<hash> / META: o link, com o usuário, o vencimento e TTL;
//   - no usuário, o atributo do tipo (redefinicaoAtual, confirmacaoAtual) guarda o hash do link vigente: um link novo
//     invalida os anteriores e usar o link apaga o atributo (uso único).
type tipoDeLink struct {
	prefixo  string
	atributo string
}

var (
	linkDeRedefinicao  = tipoDeLink{"REDEFINICAO", "redefinicaoAtual"}
	linkDeConfirmacao  = tipoDeLink{"CONFIRMACAO", "confirmacaoAtual"}
	validadeRedefinir  = 30 * time.Minute
	validadeDoPrimeiro = 7 * 24 * time.Hour // "defina a sua senha" do pedido aprovado
	validadeConfirmar  = 7 * 24 * time.Hour
)

type linkGravado struct {
	UsuarioID string `dynamodbav:"usuarioId"`
	VenceEm   int64  `dynamodbav:"venceEm"`
}

// emitirLink gera o token e o item do link, para entrar numa transação; o hash vai no atributo do usuário.
func (m *Modulo) emitirLink(t tipoDeLink, usuarioID string, validade time.Duration) (token, hash string, item types.TransactWriteItem) {
	token = gerarTokenOpaco()
	hash = hashDoToken(token)
	vence := m.relogio.Agora().Add(validade)
	av := chave(dynamo.Global(t.prefixo, hash), "META")
	av["usuarioId"] = texto(usuarioID)
	av["venceEm"] = numero(vence.UnixMilli())
	av[dynamo.ExpiraEm] = numero(vence.Unix() + 1)
	return token, hash, types.TransactWriteItem{Put: &types.Put{TableName: aws.String(m.tabela), Item: av}}
}

// marcarLinkVigente grava no usuário o hash do link novo (sem mexer na versão: não muda nada do token).
func (m *Modulo) marcarLinkVigente(t tipoDeLink, usuarioID, hash string) types.TransactWriteItem {
	return types.TransactWriteItem{Update: &types.Update{
		TableName: aws.String(m.tabela), Key: chaveDoUsuario(usuarioID),
		UpdateExpression:          aws.String("SET #a = :h"),
		ConditionExpression:       aws.String("attribute_exists(PK)"),
		ExpressionAttributeNames:  map[string]string{"#a": t.atributo},
		ExpressionAttributeValues: map[string]types.AttributeValue{":h": texto(hash)},
	}}
}

// lerLink devolve o usuário ATIVO dono do link vigente e não vencido. Falso para inexistente, vencido, já usado ou
// substituído por um mais novo (o chamador responde igual nos quatro casos).
func (m *Modulo) lerLink(ctx context.Context, t tipoDeLink, token string) (Usuario, string, bool, error) {
	if token == "" {
		return Usuario{}, "", false, nil
	}
	hash := hashDoToken(token)
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: chave(dynamo.Global(t.prefixo, hash), "META"), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return Usuario{}, "", false, err
	}
	var l linkGravado
	if err := attributevalue.UnmarshalMap(out.Item, &l); err != nil {
		return Usuario{}, "", false, err
	}
	if m.relogio.Agora().UnixMilli() >= l.VenceEm {
		return Usuario{}, "", false, nil
	}
	u, existe, err := m.usuarios.buscar(ctx, l.UsuarioID)
	if err != nil || !existe || !u.Ativo() {
		return Usuario{}, "", false, err
	}
	vigente := u.RedefinicaoAtual
	if t == linkDeConfirmacao {
		vigente = u.ConfirmacaoAtual
	}
	if vigente != hash {
		return Usuario{}, "", false, nil
	}
	return u, hash, true, nil
}

// apagarLink tira o link usado (para a transação do uso).
func (m *Modulo) apagarLink(t tipoDeLink, hash string) types.TransactWriteItem {
	return types.TransactWriteItem{Delete: &types.Delete{
		TableName: aws.String(m.tabela), Key: chave(dynamo.Global(t.prefixo, hash), "META"),
	}}
}

// pedidoPendenteComEmail diz se há pedido de acesso (convite) esperando o gestor com este e-mail, em qualquer
// empresa. Os marcadores PEDIDO_EMAIL#<email> / <id da empresa> (convites.go) existem enquanto o pedido está pendente.
func (m *Modulo) pedidoPendenteComEmail(ctx context.Context, email string) (bool, error) {
	out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:              aws.String(m.tabela),
		KeyConditionExpression: aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": texto(dynamo.Global("PEDIDO_EMAIL", email)),
		},
		Limit: aws.Int32(1), ConsistentRead: aws.Bool(true),
	})
	return err == nil && len(out.Items) > 0, err
}
