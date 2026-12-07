package dynamo_test

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
)

func TestGarantirTabelasCriaUmaVez(t *testing.T) {
	def := dynamo.DefinicaoDeTabela{Nome: "negocio", Indices: 2}
	c := dynamotest.Cliente(t, def)
	ctx := context.Background()
	if err := c.GarantirTabelas(ctx, def); err != nil {
		t.Fatalf("segunda vez: %v", err)
	}
	out, err := c.API.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(c.Tabela("negocio"))})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Table.GlobalSecondaryIndexes) != 2 || out.Table.BillingModeSummary.BillingMode != types.BillingModePayPerRequest {
		t.Fatalf("tabela errada: %+v", out.Table)
	}
}

func TestCondicaoFalhou(t *testing.T) {
	c := dynamotest.Cliente(t, dynamo.DefinicaoDeTabela{Nome: "x"})
	ctx := context.Background()
	item := map[string]types.AttributeValue{
		"PK": &types.AttributeValueMemberS{Value: "A"}, "SK": &types.AttributeValueMemberS{Value: "B"},
	}
	gravar := &dynamodb.PutItemInput{TableName: aws.String(c.Tabela("x")), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)")}
	if _, err := c.Gravar(ctx, gravar); err != nil {
		t.Fatal(err)
	}
	_, err := c.Gravar(ctx, gravar)
	if !dynamo.CondicaoFalhou(err) || dynamo.Temporaria(err) {
		t.Fatalf("simples: %v", err)
	}
	_, err = c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Put: &types.Put{TableName: gravar.TableName, Item: item, ConditionExpression: gravar.ConditionExpression}},
	}})
	if !dynamo.CondicaoFalhou(err) {
		t.Fatalf("transação: %v", err)
	}
	if dynamo.CondicaoFalhou(errors.New("outro")) {
		t.Fatal("erro qualquer não é condição")
	}
}

func TestBancoForaETemporario(t *testing.T) {
	c, err := dynamo.Novo(context.Background(), dynamo.Opcoes{Endereco: "http://127.0.0.1:1", Regiao: "sa-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.API.ListTables(context.Background(), &dynamodb.ListTablesInput{})
	if !dynamo.Temporaria(err) {
		t.Fatalf("banco fora deveria ser falha temporária: %v", err)
	}
}
