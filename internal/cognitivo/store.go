package cognitivo

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Acesso ao DynamoDB. Gastar (cota do dia, franquia do mês, pacote) é sempre uma gravação condicional: dois pedidos
// simultâneos com 1 de saldo não passam os dois (o upsert com WHERE do Java).

const (
	prefixoDoUso      = "USO#"
	prefixoDaFranquia = "FRANQUIA#"
	prefixoDoPacote   = "PACOTE#"
	// tipoDoUso é a partição global do GSI1 com o uso de todas as empresas (o Console lê por período).
	tipoDoUso = "USO"
	// diasDeUso guardados (o Console e a cota só olham o dia; o resto é histórico de custo).
	diasDeUso = 400
)

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

func (m *Modulo) chave(e tenant.EmpresaID, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.DaEmpresa(e)), dynamo.SK: s(sk)}
}

// ---------------------------------------------------------------------------------------------------------------
// Uso por empresa e dia

// usoDoDia é o item USO#<dia>: pedidos e tokens de entrada e saída (o texto do pedido nunca é guardado).
type usoDoDia struct {
	EmpresaID     string `dynamodbav:"empresaId"`
	Dia           string `dynamodbav:"dia"`
	Pedidos       int64  `dynamodbav:"pedidos"`
	TokensEntrada int64  `dynamodbav:"tokensEntrada"`
	TokensSaida   int64  `dynamodbav:"tokensSaida"`
}

// chavesDoUso: o índice global por dia e o TTL de 400 dias.
func chavesDoUso(e tenant.EmpresaID, dia time.Time) (string, map[string]types.AttributeValue) {
	_, gsiPK, gsiSK := dynamo.Indice(1)
	texto := dia.Format(formatoDeDia)
	return "SET empresaId = :empresa, dia = :dia, " + gsiPK + " = :gpk, " + gsiSK + " = :gsk, " + dynamo.ExpiraEm + " = :expira",
		map[string]types.AttributeValue{
			":empresa": s(e.String()), ":dia": s(texto),
			":gpk": s(dynamo.Global(tipoDoUso)), ":gsk": s(texto + "#" + e.String()),
			":expira": n(dia.AddDate(0, 0, diasDeUso+1).Unix()),
		}
}

// reservarPedido conta 1 pedido no dia se ainda cabe no limite; falso = cota esgotada.
func (m *Modulo) reservarPedido(ctx context.Context, e tenant.EmpresaID, dia time.Time, limite int) (bool, error) {
	if limite <= 0 {
		return false, nil
	}
	set, valores := chavesDoUso(e, dia)
	valores[":um"] = n(1)
	valores[":limite"] = n(int64(limite))
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, prefixoDoUso+dia.Format(formatoDeDia)),
		UpdateExpression:          aws.String(set + " ADD pedidos :um"),
		ConditionExpression:       aws.String("attribute_not_exists(pedidos) OR pedidos < :limite"),
		ExpressionAttributeValues: valores,
	})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

// devolverPedido tira 1 pedido do dia (o provedor não respondeu).
func (m *Modulo) devolverPedido(ctx context.Context, e tenant.EmpresaID, dia time.Time) error {
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, prefixoDoUso+dia.Format(formatoDeDia)),
		UpdateExpression:          aws.String("ADD pedidos :menosUm"),
		ConditionExpression:       aws.String("pedidos > :zero"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":menosUm": n(-1), ":zero": n(0)},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// tipoDoTeto: o item global (fora de qualquer empresa) que conta os pedidos de todas as empresas no dia.
const tipoDoTeto = "COGNITIVO_TETO"

func chaveDoTeto(dia time.Time) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.Global(tipoDoTeto, dia.Format(formatoDeDia))), dynamo.SK: s(tipoDoTeto)}
}

// reservarPedidoGlobal conta 1 pedido no teto do dia se ainda cabe; teto 0 = sem teto (sempre cabe, nada é gravado).
func (m *Modulo) reservarPedidoGlobal(ctx context.Context, dia time.Time, teto int) (bool, error) {
	if teto <= 0 {
		return true, nil
	}
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: chaveDoTeto(dia),
		UpdateExpression:    aws.String("SET " + dynamo.ExpiraEm + " = :expira ADD pedidos :um"),
		ConditionExpression: aws.String("attribute_not_exists(pedidos) OR pedidos < :teto"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":um": n(1), ":teto": n(int64(teto)), ":expira": n(dia.AddDate(0, 0, 7).Unix()),
		},
	})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

// devolverAoTeto tira 1 pedido do teto do dia (o provedor não respondeu); sem teto, não há o que devolver.
func (m *Modulo) devolverAoTeto(ctx context.Context, dia time.Time) error {
	if m.cfg.PedidosGlobaisPorDia <= 0 {
		return nil
	}
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: chaveDoTeto(dia),
		UpdateExpression:          aws.String("ADD pedidos :menosUm"),
		ConditionExpression:       aws.String("pedidos > :zero"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":menosUm": n(-1), ":zero": n(0)},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// somarTokens soma os tokens do pedido no dia.
func (m *Modulo) somarTokens(ctx context.Context, e tenant.EmpresaID, dia time.Time, entrada, saida int64) error {
	set, valores := chavesDoUso(e, dia)
	valores[":entrada"] = n(entrada)
	valores[":saida"] = n(saida)
	valores[":zero"] = n(0)
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, prefixoDoUso+dia.Format(formatoDeDia)),
		UpdateExpression: aws.String(set + ", pedidos = if_not_exists(pedidos, :zero)" +
			" ADD tokensEntrada :entrada, tokensSaida :saida"),
		ExpressionAttributeValues: valores,
	})
	return err
}

// UsoDoAssistente é o uso de uma empresa num dia: pedidos e tokens de entrada e saída.
type UsoDoAssistente struct {
	EmpresaID     string
	Dia           string
	Pedidos       int64
	TokensEntrada int64
	TokensSaida   int64
}

// UsoEntre é o uso por empresa e dia, de de a ate (AAAA-MM-DD, inclusive), em ordem de dia e empresa: para o
// Console de Operação calcular o custo (todas as empresas).
func (m *Modulo) UsoEntre(ctx context.Context, de, ate string) ([]UsoDoAssistente, error) {
	nome, gsiPK, gsiSK := dynamo.Indice(1)
	in := &dynamodb.QueryInput{
		TableName: aws.String(m.tabela), IndexName: aws.String(nome),
		KeyConditionExpression: aws.String(gsiPK + " = :pk AND " + gsiSK + " BETWEEN :de AND :ate"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.Global(tipoDoUso)), ":de": s(de), ":ate": s(ate + "#~"),
		},
	}
	var lista []UsoDoAssistente
	for {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			var u usoDoDia
			if err := attributevalue.UnmarshalMap(item, &u); err != nil {
				return nil, err
			}
			lista = append(lista, UsoDoAssistente(u))
		}
		if len(out.LastEvaluatedKey) == 0 {
			return lista, nil
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Franquia do mês (só o que foi gasto; o tamanho vem do plano)

func skDaFranquia(mes time.Time) string { return prefixoDaFranquia + mes.Format("2006-01") }

// gastarDaFranquia gasta 1 da franquia do mês se ainda há; falso = esgotada.
func (m *Modulo) gastarDaFranquia(ctx context.Context, e tenant.EmpresaID, mes time.Time, franquia int) (bool, error) {
	if franquia <= 0 {
		return false, nil
	}
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, skDaFranquia(mes)),
		UpdateExpression:    aws.String("SET mes = :mes ADD usados :um"),
		ConditionExpression: aws.String("attribute_not_exists(usados) OR usados < :franquia"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":mes": s(mes.Format("2006-01")), ":um": n(1), ":franquia": n(int64(franquia)),
		},
	})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

// devolverAFranquia devolve 1 à franquia do mês.
func (m *Modulo) devolverAFranquia(ctx context.Context, e tenant.EmpresaID, mes time.Time) error {
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, skDaFranquia(mes)),
		UpdateExpression:          aws.String("ADD usados :menosUm"),
		ConditionExpression:       aws.String("usados > :zero"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":menosUm": n(-1), ":zero": n(0)},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// usadosDaFranquia: quanto da franquia do mês já foi gasto.
func (m *Modulo) usadosDaFranquia(ctx context.Context, e tenant.EmpresaID, mes time.Time) (int, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, skDaFranquia(mes)), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return 0, err
	}
	var f struct {
		Usados int `dynamodbav:"usados"`
	}
	return f.Usados, attributevalue.UnmarshalMap(out.Item, &f)
}

// ---------------------------------------------------------------------------------------------------------------
// Pacotes extras

// pacote é o item PACOTE#<id>. Valor em centavos (nil = cortesia); ValidoAte AAAA-MM-DD, inclusive.
type pacote struct {
	ID         string  `dynamodbav:"id"`
	Quantidade int     `dynamodbav:"quantidade"`
	Restante   int     `dynamodbav:"restante"`
	ValidoAte  string  `dynamodbav:"validoAte"`
	Valor      *int64  `dynamodbav:"valor,omitempty"`
	Cortesia   bool    `dynamodbav:"cortesia"`
	Observacao *string `dynamodbav:"observacao,omitempty"`
	LancadoPor string  `dynamodbav:"lancadoPor,omitempty"`
	CriadoEm   int64   `dynamodbav:"criadoEm"`
}

func (p pacote) valeEm(hoje string) bool { return p.ValidoAte >= hoje }

func (m *Modulo) salvarPacote(ctx context.Context, e tenant.EmpresaID, p pacote) error {
	item, err := attributevalue.MarshalMap(p)
	if err != nil {
		return err
	}
	for k, v := range m.chave(e, prefixoDoPacote+p.ID) {
		item[k] = v
	}
	_, err = m.c.Gravar(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)"),
	})
	return err
}

// pacotes da empresa, do mais novo ao mais antigo.
func (m *Modulo) pacotes(ctx context.Context, e tenant.EmpresaID) ([]pacote, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(m.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :p)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":p": s(prefixoDoPacote),
		},
		ConsistentRead: aws.Bool(true),
	}
	var lista []pacote
	for {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			var p pacote
			if err := attributevalue.UnmarshalMap(item, &p); err != nil {
				return nil, err
			}
			lista = append(lista, p)
		}
		if len(out.LastEvaluatedKey) == 0 {
			break
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
	sort.SliceStable(lista, func(i, j int) bool {
		if lista[i].CriadoEm != lista[j].CriadoEm {
			return lista[i].CriadoEm > lista[j].CriadoEm
		}
		return lista[i].ID > lista[j].ID
	})
	return lista, nil
}

// restanteEmPacotes: a soma do que resta nos pacotes válidos hoje.
func restanteEmPacotes(lista []pacote, hoje string) int {
	soma := 0
	for _, p := range lista {
		if p.Restante > 0 && p.valeEm(hoje) {
			soma += p.Restante
		}
	}
	return soma
}

// gastarDePacote gasta 1 do pacote válido hoje que vence antes (empate: o mais antigo). Se outro pedido levou o
// último do pacote no meio, tenta o seguinte. Vazio = nenhum pacote com saldo.
func (m *Modulo) gastarDePacote(ctx context.Context, e tenant.EmpresaID, hoje string) (string, error) {
	lista, err := m.pacotes(ctx, e)
	if err != nil {
		return "", err
	}
	var validos []pacote
	for _, p := range lista {
		if p.Restante > 0 && p.valeEm(hoje) {
			validos = append(validos, p)
		}
	}
	sort.SliceStable(validos, func(i, j int) bool {
		if validos[i].ValidoAte != validos[j].ValidoAte {
			return validos[i].ValidoAte < validos[j].ValidoAte
		}
		return validos[i].CriadoEm < validos[j].CriadoEm
	})
	for _, p := range validos {
		_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String(m.tabela), Key: m.chave(e, prefixoDoPacote+p.ID),
			UpdateExpression:          aws.String("ADD restante :menosUm"),
			ConditionExpression:       aws.String("restante > :zero AND validoAte >= :hoje"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":menosUm": n(-1), ":zero": n(0), ":hoje": s(hoje)},
		})
		if dynamo.CondicaoFalhou(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		return p.ID, nil
	}
	return "", nil
}

// devolverAoPacote devolve 1 ao pacote (sem passar da quantidade).
func (m *Modulo) devolverAoPacote(ctx context.Context, e tenant.EmpresaID, id string) error {
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, prefixoDoPacote+id),
		UpdateExpression:          aws.String("ADD restante :um"),
		ConditionExpression:       aws.String("restante < quantidade"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":um": n(1)},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// ---------------------------------------------------------------------------------------------------------------
// Limpeza da empresa excluída

// LimparEmpresa apaga um lote dos dados da empresa no módulo (uso, franquia e pacotes) e diz quantos itens apagou
// (0 = acabou). Idempotente: pode ser interrompida e rodar de novo.
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	if lote <= 0 || lote > 25 {
		lote = 25
	}
	out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(dynamo.DaEmpresa(e))},
		ProjectionExpression:      aws.String("PK, SK"),
		Limit:                     aws.Int32(int32(lote)),
		ConsistentRead:            aws.Bool(true),
	})
	if err != nil || len(out.Items) == 0 {
		return 0, err
	}
	itens := make([]types.TransactWriteItem, 0, len(out.Items))
	for _, item := range out.Items {
		itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{
			TableName: aws.String(m.tabela), Key: map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]},
		}})
	}
	if _, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens}); err != nil {
		return 0, err
	}
	return len(itens), nil
}
