package dynamo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

// DefinicaoDeTabela descreve uma tabela: todas têm PK e SK (texto), os índices GSI1..GSIn (com GSInPK e GSInSK,
// projeção completa) e o TTL no atributo expiraEm. Cobrança sob demanda.
type DefinicaoDeTabela struct {
	Nome    string
	Indices int
}

// GarantirTabelas cria as tabelas que faltam e liga o TTL. Usado na subida com o DynamoDB Local e nos testes; na
// AWS as tabelas podem ser criadas do mesmo jeito.
func (c *Cliente) GarantirTabelas(ctx context.Context, definicoes ...DefinicaoDeTabela) error {
	for _, d := range definicoes {
		if err := c.garantir(ctx, d); err != nil {
			return fmt.Errorf("tabela %s: %w", d.Nome, err)
		}
	}
	return nil
}

func (c *Cliente) garantir(ctx context.Context, d DefinicaoDeTabela) error {
	nome := c.Tabela(d.Nome)
	_, err := c.API.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(nome)})
	var naoExiste *types.ResourceNotFoundException
	switch {
	case err == nil:
		return nil
	case !errors.As(err, &naoExiste):
		return err
	}

	atributos := []types.AttributeDefinition{
		{AttributeName: aws.String(PK), AttributeType: types.ScalarAttributeTypeS},
		{AttributeName: aws.String(SK), AttributeType: types.ScalarAttributeTypeS},
	}
	var indices []types.GlobalSecondaryIndex
	for i := 1; i <= d.Indices; i++ {
		indice, pk, sk := Indice(i)
		atributos = append(atributos,
			types.AttributeDefinition{AttributeName: aws.String(pk), AttributeType: types.ScalarAttributeTypeS},
			types.AttributeDefinition{AttributeName: aws.String(sk), AttributeType: types.ScalarAttributeTypeS})
		indices = append(indices, types.GlobalSecondaryIndex{
			IndexName: aws.String(indice),
			KeySchema: []types.KeySchemaElement{
				{AttributeName: aws.String(pk), KeyType: types.KeyTypeHash},
				{AttributeName: aws.String(sk), KeyType: types.KeyTypeRange},
			},
			Projection: &types.Projection{ProjectionType: types.ProjectionTypeAll},
		})
	}
	_, err = c.API.CreateTable(ctx, &dynamodb.CreateTableInput{
		TableName:            aws.String(nome),
		BillingMode:          types.BillingModePayPerRequest,
		AttributeDefinitions: atributos,
		KeySchema: []types.KeySchemaElement{
			{AttributeName: aws.String(PK), KeyType: types.KeyTypeHash},
			{AttributeName: aws.String(SK), KeyType: types.KeyTypeRange},
		},
		GlobalSecondaryIndexes: indices,
	})
	var emUso *types.ResourceInUseException
	if err != nil && !errors.As(err, &emUso) { // outra cópia da API criou ao mesmo tempo
		return err
	}
	espera := dynamodb.NewTableExistsWaiter(c.API)
	if err := espera.Wait(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(nome)}, 2*time.Minute); err != nil {
		return err
	}
	_, err = c.API.UpdateTimeToLive(ctx, &dynamodb.UpdateTimeToLiveInput{
		TableName: aws.String(nome),
		TimeToLiveSpecification: &types.TimeToLiveSpecification{
			AttributeName: aws.String(ExpiraEm),
			Enabled:       aws.Bool(true),
		},
	})
	return err
}
