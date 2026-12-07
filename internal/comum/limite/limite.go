// Package limite conta tentativas por janela de tempo (login, esqueci a senha, cadastro...), guardado no banco:
// vale igual para todas as cópias da API, ao contrário de um contador em memória.
package limite

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

// CodigoMuitasTentativas é o código da resposta 429.
const CodigoMuitasTentativas = "COMUM.MUITAS_TENTATIVAS"

// Limites conta tentativas.
type Limites struct {
	cliente *dynamo.Cliente
	tabela  string
	relogio relogio.Relogio
}

// Novos cria os limites.
func Novos(c *dynamo.Cliente, r relogio.Relogio) *Limites {
	return &Limites{cliente: c, tabela: c.Tabela(comum.Tabela.Nome), relogio: r}
}

// Consumir conta uma tentativa de chave na janela atual. Passou do máximo: devolve o erro 429
// COMUM.MUITAS_TENTATIVAS, com o Retry-After até a janela virar.
func (l *Limites) Consumir(ctx context.Context, chave string, maximo int, janela time.Duration) error {
	agora := l.relogio.Agora()
	inicio := agora.Truncate(janela)
	fim := inicio.Add(janela)
	out, err := l.cliente.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:        aws.String(l.tabela),
		Key:              chaveDoItem(chave, inicio),
		UpdateExpression: aws.String("ADD tentativas :um SET expiraEm = :expira"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":um":     &types.AttributeValueMemberN{Value: "1"},
			":expira": &types.AttributeValueMemberN{Value: strconv.FormatInt(fim.Add(time.Hour).Unix(), 10)},
		},
		ReturnValues: types.ReturnValueUpdatedNew,
	})
	if err != nil {
		return err
	}
	tentativas := 0
	if v, ok := out.Attributes["tentativas"].(*types.AttributeValueMemberN); ok {
		tentativas, _ = strconv.Atoi(v.Value)
	}
	if tentativas <= maximo {
		return nil
	}
	// Recusada não conta: o contador para no máximo e a janela seguinte começa do zero.
	if err := l.Devolver(ctx, chave, janela); err != nil {
		return err
	}
	espera := int(fim.Sub(agora).Seconds()) + 1
	return &erros.Erro{
		Tipo: erros.MuitasTentativas, Codigo: CodigoMuitasTentativas, TentarDeNovoEm: espera,
		Mensagem: "Muitas tentativas. Aguarde " + strconv.Itoa(espera) + " segundos e tente de novo.",
	}
}

// Devolver desconta uma tentativa que não deve contar (ex.: o login deu certo). Contar antes e devolver depois, em
// vez de só conferir antes, impede que pedidos simultâneos passem todos pela conferência. Nunca fica negativo.
func (l *Limites) Devolver(ctx context.Context, chave string, janela time.Duration) error {
	inicio := l.relogio.Agora().Truncate(janela)
	_, err := l.cliente.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(l.tabela),
		Key:                 chaveDoItem(chave, inicio),
		UpdateExpression:    aws.String("ADD tentativas :menosUm"),
		ConditionExpression: aws.String("tentativas > :zero"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":menosUm": &types.AttributeValueMemberN{Value: "-1"},
			":zero":    &types.AttributeValueMemberN{Value: "0"},
		},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// Intacto diz se ninguém gastou tentativa da chave na janela atual.
func (l *Limites) Intacto(ctx context.Context, chave string, janela time.Duration) (bool, error) {
	inicio := l.relogio.Agora().Truncate(janela)
	out, err := l.cliente.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(l.tabela), Key: chaveDoItem(chave, inicio), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return false, err
	}
	v, ok := out.Item["tentativas"].(*types.AttributeValueMemberN)
	return !ok || v.Value == "0", nil
}

func chaveDoItem(chave string, inicio time.Time) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"PK": &types.AttributeValueMemberS{Value: dynamo.Global("LIMITE", strings.ToLower(chave), strconv.FormatInt(inicio.Unix(), 10))},
		"SK": &types.AttributeValueMemberS{Value: "LIMITE"},
	}
}
