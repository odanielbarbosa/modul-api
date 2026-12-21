package cobranca

import (
	"context"
	"slices"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Itens da tabela "cobranca":
//
//   - EMPRESA#<e> / ASSINATURA: o cliente do Asaas da empresa, a assinatura vigente (paga) e a pendente (esperando o
//     primeiro pagamento), com versão.
//   - EMPRESA#<e> / COBRANCA#<id>: cada cobrança do Asaas da empresa (a última notícia do webhook).
//   - ASAAS_CLIENTE#<cus> / ASAAS_CLIENTE: a empresa do cliente do Asaas.
//   - ASAAS_ASSINATURA#<sub> / ASAAS_ASSINATURA e ASAAS_CHECKOUT#<id> / ASAAS_CHECKOUT: a empresa, o plano e o ciclo
//     de uma assinatura ou checkout que criamos (o webhook chega com o id do Asaas).
//   - ASAAS_EVENTO#<evt> / ASAAS_EVENTO: evento do webhook já tratado (expira em 90 dias).
const (
	skDaAssinatura  = "ASSINATURA"
	prefixoCobranca = "COBRANCA#"
	tipoCliente     = "ASAAS_CLIENTE"
	tipoAssinatura  = "ASAAS_ASSINATURA"
	tipoCheckout    = "ASAAS_CHECKOUT"
	tipoEvento      = "ASAAS_EVENTO"
	diasDoEvento    = 90
)

// Ciclos e formas de pagamento da assinatura.
const (
	CicloMensal    = "MENSAL"
	CicloAnual     = "ANUAL"
	FormaCartao    = "CARTAO"
	FormaPixBoleto = "PIX_BOLETO"
)

// Situações da assinatura vigente.
const (
	AssinaturaAtiva     = "ATIVA"
	AssinaturaCancelada = "CANCELADA"
)

// assinaturaDaEmpresa é o item EMPRESA#<e> / ASSINATURA.
type assinaturaDaEmpresa struct {
	ClienteAsaas string    `dynamodbav:"clienteAsaas,omitempty"`
	Vigente      *assinado `dynamodbav:"vigente,omitempty"`
	Pendente     *assinado `dynamodbav:"pendente,omitempty"`
	// ACancelar guarda as assinaturas trocadas que ainda precisam sair do Asaas: só saem da lista quando o
	// cancelamento passa, para a falha de um webhook não deixar o cliente pagando duas.
	ACancelar []string `dynamodbav:"aCancelar,omitempty"`
	Versao    int64    `dynamodbav:"versao"`
}

// assinado é uma assinatura que a empresa pediu: a do Asaas (sub_...) e, no cartão, o checkout que a cria.
type assinado struct {
	AssinaturaAsaas string `dynamodbav:"assinaturaAsaas,omitempty"`
	Checkout        string `dynamodbav:"checkout,omitempty"`
	PlanoID         string `dynamodbav:"planoId"`
	PlanoNome       string `dynamodbav:"planoNome"`
	Ciclo           string `dynamodbav:"ciclo"`
	Forma           string `dynamodbav:"forma"`
	Valor           int64  `dynamodbav:"valor"`
	// Link: onde pagar (a fatura da primeira cobrança ou o checkout); só na pendente.
	Link     string `dynamodbav:"link,omitempty"`
	Situacao string `dynamodbav:"situacao,omitempty"`
	CriadaEm int64  `dynamodbav:"criadaEm"`
}

// mesma diz se a assinatura (ou o checkout) do Asaas é esta.
func (a *assinado) mesma(assinatura, checkout string) bool {
	if a == nil {
		return false
	}
	return (assinatura != "" && a.AssinaturaAsaas == assinatura) || (checkout != "" && a.Checkout == checkout)
}

// vinculo é o item ASAAS_ASSINATURA ou ASAAS_CHECKOUT: de quem é e o que foi assinado.
type vinculo struct {
	EmpresaID string `dynamodbav:"empresaId"`
	PlanoID   string `dynamodbav:"planoId"`
	PlanoNome string `dynamodbav:"planoNome"`
	Ciclo     string `dynamodbav:"ciclo"`
	Forma     string `dynamodbav:"forma"`
	Valor     int64  `dynamodbav:"valor"`
	Checkout  string `dynamodbav:"checkout,omitempty"`
}

// cobranca é o item EMPRESA#<e> / COBRANCA#<id>.
type cobranca struct {
	ID           string `dynamodbav:"id"`
	Assinatura   string `dynamodbav:"assinatura,omitempty"`
	Vencimento   string `dynamodbav:"vencimento"`
	Valor        int64  `dynamodbav:"valor"`
	Forma        string `dynamodbav:"forma"`
	Situacao     string `dynamodbav:"situacao"`
	Link         string `dynamodbav:"link,omitempty"`
	PlanoNome    string `dynamodbav:"planoNome,omitempty"`
	PagaEm       int64  `dynamodbav:"pagaEm,omitempty"`
	AtualizadaEm int64  `dynamodbav:"atualizadaEm"`
}

type store struct {
	c      *dynamo.Cliente
	tabela string
}

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

func chaveDaEmpresa(e tenant.EmpresaID, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.DaEmpresa(e)), dynamo.SK: s(sk)}
}

func chaveGlobal(tipo, id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.Global(tipo, id)), dynamo.SK: s(tipo)}
}

func (st store) ler(ctx context.Context, chave map[string]types.AttributeValue, destino any) (bool, error) {
	out, err := st.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(st.tabela), Key: chave, ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return false, err
	}
	return true, attributevalue.UnmarshalMap(out.Item, destino)
}

func (st store) lerAssinatura(ctx context.Context, e tenant.EmpresaID) (assinaturaDaEmpresa, bool, error) {
	var a assinaturaDaEmpresa
	ok, err := st.ler(ctx, chaveDaEmpresa(e, skDaAssinatura), &a)
	return a, ok, err
}

// alterarAssinatura lê, aplica a mudança e grava com a condição da versão; tenta de novo se outra gravação passou na
// frente. extras entram na mesma transação (os vínculos globais).
func (st store) alterarAssinatura(ctx context.Context, e tenant.EmpresaID,
	mudar func(a *assinaturaDaEmpresa) ([]types.TransactWriteItem, error)) (assinaturaDaEmpresa, error) {
	for tentativa := 0; ; tentativa++ {
		a, existia, err := st.lerAssinatura(ctx, e)
		if err != nil {
			return assinaturaDaEmpresa{}, err
		}
		lida := a.Versao
		extras, err := mudar(&a)
		if err != nil {
			return assinaturaDaEmpresa{}, err
		}
		a.Versao = lida + 1
		item, err := attributevalue.MarshalMap(a)
		if err != nil {
			return assinaturaDaEmpresa{}, err
		}
		for k, v := range chaveDaEmpresa(e, skDaAssinatura) {
			item[k] = v
		}
		put := &types.Put{TableName: aws.String(st.tabela), Item: item}
		if existia {
			put.ConditionExpression = aws.String("versao = :v")
			put.ExpressionAttributeValues = map[string]types.AttributeValue{":v": n(lida)}
		} else {
			put.ConditionExpression = aws.String("attribute_not_exists(PK)")
		}
		itens := append([]types.TransactWriteItem{{Put: put}}, extras...)
		_, err = st.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
		if err == nil {
			return a, nil
		}
		if !dynamo.CondicaoFalhou(err) || tentativa >= 4 {
			return assinaturaDaEmpresa{}, err
		}
	}
}

// putGlobal grava (ou sobrescreve) um item global: os vínculos com o Asaas.
func (st store) putGlobal(tipo, id string, valor any) (types.TransactWriteItem, error) {
	item, err := attributevalue.MarshalMap(valor)
	if err != nil {
		return types.TransactWriteItem{}, err
	}
	for k, v := range chaveGlobal(tipo, id) {
		item[k] = v
	}
	return types.TransactWriteItem{Put: &types.Put{TableName: aws.String(st.tabela), Item: item}}, nil
}

func (st store) gravarGlobal(ctx context.Context, tipo, id string, valor any) error {
	item, err := st.putGlobal(tipo, id, valor)
	if err != nil {
		return err
	}
	_, err = st.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: item.Put.TableName, Item: item.Put.Item})
	return err
}

func (st store) lerVinculo(ctx context.Context, tipo, id string) (vinculo, bool, error) {
	var v vinculo
	if id == "" {
		return v, false, nil
	}
	ok, err := st.ler(ctx, chaveGlobal(tipo, id), &v)
	return v, ok, err
}

func (st store) empresaDoCliente(ctx context.Context, cliente string) (tenant.EmpresaID, bool, error) {
	var v struct {
		EmpresaID string `dynamodbav:"empresaId"`
	}
	if cliente == "" {
		return tenant.EmpresaID{}, false, nil
	}
	ok, err := st.ler(ctx, chaveGlobal(tipoCliente, cliente), &v)
	if err != nil || !ok {
		return tenant.EmpresaID{}, false, err
	}
	e, ok := empresaGravada(v.EmpresaID)
	return e, ok, nil
}

// empresaGravada é a empresa de um vínculo nosso (do item global, gravado por nós quando a empresa assinou), para o
// webhook, que chega sem token: rotina de máquina, a empresa nunca vem do corpo do Asaas.
func empresaGravada(id string) (tenant.EmpresaID, bool) {
	u, err := uuid.Parse(id)
	if err != nil {
		return tenant.EmpresaID{}, false
	}
	e := tenant.DaRotina(u)
	return e, e.Valida()
}

// eventoTratado diz se o evento do webhook já foi tratado.
func (st store) eventoTratado(ctx context.Context, id string) (bool, error) {
	var v struct{}
	return st.ler(ctx, chaveGlobal(tipoEvento, id), &v)
}

// marcarEvento guarda o evento tratado por 90 dias (TTL).
func (st store) marcarEvento(ctx context.Context, id, tipo string, agoraMs int64) error {
	item := chaveGlobal(tipoEvento, id)
	item["evento"] = s(tipo)
	item["recebidoEm"] = n(agoraMs)
	item[dynamo.ExpiraEm] = n(agoraMs/1000 + diasDoEvento*24*3600)
	_, err := st.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(st.tabela), Item: item})
	return err
}

// gravarCobranca grava a última notícia da cobrança.
func (st store) gravarCobranca(ctx context.Context, e tenant.EmpresaID, c cobranca) error {
	item, err := attributevalue.MarshalMap(c)
	if err != nil {
		return err
	}
	for k, v := range chaveDaEmpresa(e, prefixoCobranca+c.ID) {
		item[k] = v
	}
	_, err = st.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(st.tabela), Item: item})
	return err
}

func (st store) lerCobranca(ctx context.Context, e tenant.EmpresaID, id string) (cobranca, bool, error) {
	var c cobranca
	ok, err := st.ler(ctx, chaveDaEmpresa(e, prefixoCobranca+id), &c)
	return c, ok, err
}

// cobrancas lista as cobranças da empresa, da de vencimento mais recente para a mais antiga.
func (st store) cobrancas(ctx context.Context, e tenant.EmpresaID) ([]cobranca, error) {
	lista := []cobranca{}
	p := dynamodb.NewQueryPaginator(st.c.API, &dynamodb.QueryInput{
		TableName:              aws.String(st.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :sk)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":sk": s(prefixoCobranca),
		},
		ConsistentRead: aws.Bool(true),
	})
	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		var pagina []cobranca
		if err := attributevalue.UnmarshalListOfMaps(out.Items, &pagina); err != nil {
			return nil, err
		}
		lista = append(lista, pagina...)
	}
	slices.SortStableFunc(lista, func(a, b cobranca) int {
		switch {
		case a.Vencimento > b.Vencimento:
			return -1
		case a.Vencimento < b.Vencimento:
			return 1
		}
		return 0
	})
	return lista, nil
}

// situacoesPagas são as situações do Asaas em que o dinheiro entrou (a estornada ou contestada sai delas).
var situacoesPagas = []string{"RECEIVED", "CONFIRMED", "RECEIVED_IN_CASH", "DUNNING_RECEIVED"}

// Recebido é quanto a empresa já pagou de assinatura, em centavos, sem o que foi estornado (para o Console).
func (m *Modulo) Recebido(ctx context.Context, e tenant.EmpresaID) (int64, error) {
	lista, err := m.s.cobrancas(ctx, e)
	total := int64(0)
	for _, c := range lista {
		if slices.Contains(situacoesPagas, c.Situacao) {
			total += c.Valor
		}
	}
	return total, err
}

// limparEmpresa apaga um lote dos itens da empresa; os vínculos globais ficam (o webhook de uma empresa excluída é
// ignorado).
func (st store) limparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	lote = min(max(lote, 1), 100)
	out, err := st.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(st.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(dynamo.DaEmpresa(e))},
		ProjectionExpression:      aws.String("PK, SK"),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(int32(lote)),
	})
	if err != nil || len(out.Items) == 0 {
		return 0, err
	}
	itens := make([]types.TransactWriteItem, 0, len(out.Items))
	for _, item := range out.Items {
		itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(st.tabela),
			Key: map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]}}})
	}
	_, err = st.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	return len(out.Items), err
}
