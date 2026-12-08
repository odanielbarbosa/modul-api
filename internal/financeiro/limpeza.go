package financeiro

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// itensPorLimpeza é o teto de itens apagados por transação na limpeza.
const itensPorLimpeza = 25

// LimparEmpresa apaga um lote dos itens da empresa no módulo (a exclusão definitiva de empresa da plataforma) e diz
// quantos apagou. Tudo do módulo fica na partição da empresa (os índices saem junto com o item). Quando não sobra
// item, apaga os comprovantes dela no serviço de arquivos e devolve 0. Pode rodar de novo depois de uma falha.
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	lote = min(max(lote, 1), itensPorLimpeza)
	out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(dynamo.DaEmpresa(e))},
		ProjectionExpression:      aws.String("PK, SK"),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(int32(lote)),
	})
	if err != nil {
		return 0, err
	}
	if len(out.Items) == 0 {
		if m.arquivos == nil {
			return 0, nil
		}
		return 0, m.arquivos.ApagarTodos(ctx, e, pastaDosArquivos)
	}
	t := m.novaTransacao()
	for _, item := range out.Items {
		t.excluir(map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]}, "")
	}
	return len(out.Items), m.executar(ctx, t)
}
