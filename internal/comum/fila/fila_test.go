package fila_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

type email struct {
	Para string `json:"para"`
}

func TestPublicaEProcessaUmaVez(t *testing.T) {
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	recebidos := 0
	tratar := func(_ context.Context, m fila.Mensagem) error {
		var e email
		if err := json.Unmarshal(m.Dados, &e); err != nil || e.Para != "ana@x.com" {
			t.Errorf("dados errados: %s", m.Dados)
		}
		recebidos++
		return nil
	}
	a, b := fila.Nova(c, r), fila.Nova(c, r)
	a.Tratar("EMAIL", tratar)
	b.Tratar("EMAIL", tratar)

	if err := a.Publicar(ctx, "EMAIL", email{Para: "ana@x.com"}); err != nil {
		t.Fatal(err)
	}
	na, _ := a.ProcessarVencidas(ctx)
	nb, _ := b.ProcessarVencidas(ctx)
	if na+nb != 1 || recebidos != 1 {
		t.Fatalf("processadas %d+%d, recebidos %d", na, nb, recebidos)
	}
	if n, _ := a.ProcessarVencidas(ctx); n != 0 {
		t.Fatalf("processou de novo uma mensagem concluída: %d", n)
	}
}

func TestPublicaNaTransacao(t *testing.T) {
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	f := fila.Nova(c, r)
	recebidos := 0
	f.Tratar("EVENTO", func(context.Context, fila.Mensagem) error { recebidos++; return nil })

	msg, err := f.ItemDaTransacao("EVENTO", map[string]string{"x": "1"})
	if err != nil {
		t.Fatal(err)
	}
	negocio := types.TransactWriteItem{Put: &types.Put{
		TableName: aws.String(c.Tabela(comum.Tabela.Nome)),
		Item: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: "NEGOCIO#1"}, "SK": &types.AttributeValueMemberS{Value: "X"},
		},
		ConditionExpression: aws.String("attribute_not_exists(PK)"),
	}}
	if _, err := c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{negocio, msg}}); err != nil {
		t.Fatal(err)
	}
	// A segunda transação falha pela condição do negócio: a mensagem dela não pode entrar.
	msg2, _ := f.ItemDaTransacao("EVENTO", map[string]string{"x": "2"})
	if _, err := c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{negocio, msg2}}); err == nil {
		t.Fatal("a transação deveria falhar")
	}
	_, _ = f.ProcessarVencidas(ctx)
	if recebidos != 1 {
		t.Fatalf("recebidos %d", recebidos)
	}
}

func TestFalhaReagendaEDepoisDesiste(t *testing.T) {
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	f := fila.Nova(c, r)
	chamadas := 0
	f.Tratar("EMAIL", func(context.Context, fila.Mensagem) error { chamadas++; return errors.New("smtp fora") })
	if err := f.Publicar(ctx, "EMAIL", email{Para: "x"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.ProcessarVencidas(ctx); n != 1 {
		t.Fatal("não processou")
	}
	if n, _ := f.ProcessarVencidas(ctx); n != 0 {
		t.Fatal("tentou de novo antes da espera")
	}
	for range 10 {
		r.Avancar(2 * time.Hour)
		_, _ = f.ProcessarVencidas(ctx)
	}
	if chamadas != 8 {
		t.Fatalf("chamadas %d, esperado o máximo de 8", chamadas)
	}
}

func TestTratadorQueEntraEmPanicoNaoDerrubaAFila(t *testing.T) {
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	f := fila.Nova(c, r)
	f.Tratar("X", func(context.Context, fila.Mensagem) error { panic("boom") })
	_ = f.Publicar(ctx, "X", nil)
	if n, err := f.ProcessarVencidas(ctx); n != 1 || err != nil {
		t.Fatalf("%d %v", n, err)
	}
}

func TestMensagemLargadaVoltaParaAFila(t *testing.T) {
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	f := fila.Nova(c, r)
	recebidos := 0
	f.Tratar("X", func(context.Context, fila.Mensagem) error { recebidos++; return nil })
	_ = f.Publicar(ctx, "X", nil)

	// Simula a cópia que pegou a mensagem e caiu: marca como PROCESSANDO com prazo.
	out, _ := c.API.Scan(ctx, &dynamodb.ScanInput{TableName: aws.String(c.Tabela(comum.Tabela.Nome))})
	pk := out.Items[0]["PK"]
	_, err := c.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:        aws.String(c.Tabela(comum.Tabela.Nome)),
		Key:              map[string]types.AttributeValue{"PK": pk, "SK": &types.AttributeValueMemberS{Value: "FILA"}},
		UpdateExpression: aws.String("SET GSI1PK = :p, GSI1SK = :s"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":p": &types.AttributeValueMemberS{Value: fila.Processando},
			":s": &types.AttributeValueMemberS{Value: "001796500000000#x"}, // prazo no passado do relógio daqui a pouco
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ProcessarVencidas(ctx); err != nil {
		t.Fatal(err)
	}
	if recebidos != 1 {
		t.Fatalf("recebidos %d", recebidos)
	}
}
