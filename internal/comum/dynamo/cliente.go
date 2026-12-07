// Package dynamo é a camada de acesso ao DynamoDB: cliente (AWS ou DynamoDB Local pelo endereço), chaves seguras
// por empresa, criação das tabelas e classificação das falhas. Os stores dos módulos gravam pelos métodos do
// Cliente (Gravar, Atualizar, Excluir, Transacao), que marcam o efeito da requisição para a idempotência.
package dynamo

import (
	"context"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/odanielbarbosa/modul-api/internal/comum/efeito"
)

// Cliente fala com o DynamoDB.
type Cliente struct {
	// API é o cliente do SDK, para leituras e para o que os métodos abaixo não cobrem.
	API     *dynamodb.Client
	prefixo string
}

// Opcoes do cliente.
type Opcoes struct {
	// Endereco do DynamoDB; vazio = AWS. Com endereço e sem credenciais no ambiente, usa credenciais fictícias
	// (o DynamoDB Local aceita qualquer uma).
	Endereco string
	Regiao   string
	// PrefixoDasTabelas vai na frente do nome de cada tabela (ex.: "modul-" → "modul-comum").
	PrefixoDasTabelas string
}

// Novo cria o cliente.
func Novo(ctx context.Context, o Opcoes) (*Cliente, error) {
	carregar := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(o.Regiao)}
	if o.Endereco != "" && os.Getenv("AWS_ACCESS_KEY_ID") == "" {
		carregar = append(carregar, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("local", "local", "")))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, carregar...)
	if err != nil {
		return nil, fmt.Errorf("configuração da AWS: %w", err)
	}
	api := dynamodb.NewFromConfig(cfg, func(opcoes *dynamodb.Options) {
		if o.Endereco != "" {
			opcoes.BaseEndpoint = aws.String(o.Endereco)
		}
	})
	return &Cliente{API: api, prefixo: o.PrefixoDasTabelas}, nil
}

// Tabela devolve o nome completo de uma tabela.
func (c *Cliente) Tabela(nome string) string { return c.prefixo + nome }

// Gravar grava um item e marca o efeito da requisição.
func (c *Cliente) Gravar(ctx context.Context, in *dynamodb.PutItemInput) (*dynamodb.PutItemOutput, error) {
	out, err := c.API.PutItem(ctx, in)
	if err == nil {
		efeito.Registrar(ctx)
	}
	return out, err
}

// Atualizar atualiza um item e marca o efeito da requisição.
func (c *Cliente) Atualizar(ctx context.Context, in *dynamodb.UpdateItemInput) (*dynamodb.UpdateItemOutput, error) {
	out, err := c.API.UpdateItem(ctx, in)
	if err == nil {
		efeito.Registrar(ctx)
	}
	return out, err
}

// Excluir apaga um item e marca o efeito da requisição.
func (c *Cliente) Excluir(ctx context.Context, in *dynamodb.DeleteItemInput) (*dynamodb.DeleteItemOutput, error) {
	out, err := c.API.DeleteItem(ctx, in)
	if err == nil {
		efeito.Registrar(ctx)
	}
	return out, err
}

// Transacao grava vários itens de uma vez (tudo ou nada, até 100 itens) e marca o efeito da requisição.
func (c *Cliente) Transacao(ctx context.Context, in *dynamodb.TransactWriteItemsInput) (*dynamodb.TransactWriteItemsOutput, error) {
	out, err := c.API.TransactWriteItems(ctx, in)
	if err == nil {
		efeito.Registrar(ctx)
	}
	return out, err
}
