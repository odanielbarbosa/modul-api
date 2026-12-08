// Package trava garante que só uma cópia da API rode uma rotina por vez (aviso de vencimento, limpezas...). É o
// que permite rodar várias cópias sem mandar o mesmo e-mail três vezes. A trava tem prazo: se a cópia que a pegou
// cair, outra pega depois que o prazo vence.
package trava

import (
	"context"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tarefas"
)

// Travas pega e solta travas na tabela comum.
type Travas struct {
	cliente *dynamo.Cliente
	tabela  string
	relogio relogio.Relogio
	// dono identifica esta cópia da API.
	dono string
}

// Novas cria as travas desta cópia da API.
func Novas(c *dynamo.Cliente, r relogio.Relogio) *Travas {
	return &Travas{cliente: c, tabela: c.Tabela(comum.Tabela.Nome), relogio: r, dono: uuid.NewString()}
}

// Pegar tenta pegar a trava pelo prazo. Devolve falso (sem erro) se outra cópia está com ela.
func (t *Travas) Pegar(ctx context.Context, nome string, prazo time.Duration) (bool, error) {
	agora := t.relogio.Agora()
	_, err := t.cliente.API.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(t.tabela),
		Item: map[string]types.AttributeValue{
			"PK":       s(dynamo.Global("TRAVA", nome)),
			"SK":       s("TRAVA"),
			"dono":     s(t.dono),
			"ate":      n(agora.Add(prazo).UnixMilli()),
			"expiraEm": n(agora.Add(prazo).Add(24 * time.Hour).Unix()),
		},
		ConditionExpression:       aws.String("attribute_not_exists(PK) OR ate < :agora OR dono = :dono"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":agora": n(agora.UnixMilli()), ":dono": s(t.dono)},
	})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

// Soltar devolve a trava, se ainda for desta cópia.
func (t *Travas) Soltar(ctx context.Context, nome string) error {
	_, err := t.cliente.API.DeleteItem(ctx, &dynamodb.DeleteItemInput{
		TableName:                 aws.String(t.tabela),
		Key:                       map[string]types.AttributeValue{"PK": s(dynamo.Global("TRAVA", nome)), "SK": s("TRAVA")},
		ConditionExpression:       aws.String("dono = :dono"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":dono": s(t.dono)},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// Executar roda a rotina só se pegar a trava, e solta no fim. Devolve falso se outra cópia está rodando.
func (t *Travas) Executar(ctx context.Context, nome string, prazo time.Duration, rotina func(context.Context) error) (bool, error) {
	ok, err := t.Pegar(ctx, nome, prazo)
	if err != nil || !ok {
		return false, err
	}
	ctxRotina, cancelar := context.WithTimeout(ctx, prazo)
	defer cancelar()
	inicio := t.relogio.Agora()
	errRotina := rotina(ctxRotina)
	execucao := tarefas.Execucao{Nome: nome, Inicio: inicio, Duracao: t.relogio.Agora().Sub(inicio), Sucesso: errRotina == nil}
	if errRotina != nil {
		execucao.Falhas, execucao.Detalhe = 1, errRotina.Error()
	}
	tarefas.Registrar(execucao)
	ctxSoltar, cancelarSoltar := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelarSoltar()
	if err := t.Soltar(ctxSoltar, nome); err != nil && errRotina == nil {
		return true, err
	}
	return true, errRotina
}

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}
