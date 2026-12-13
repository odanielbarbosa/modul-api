package licencas

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Situações da licença e do contrato (os enums do Java).
const (
	LicencaAtiva    = "ATIVA"
	LicencaSuspensa = "SUSPENSA"
	ContratoAtivo   = "ATIVO"
)

// Licenca dá à empresa o acesso a um módulo enquanto vigente. Uma por módulo (ver o roteiro, fase 2).
type Licenca struct {
	Modulo string `dynamodbav:"modulo"`
	// ContratoID vazio = avulsa (concedida direto pelo operador).
	ContratoID string `dynamodbav:"contratoId,omitempty"`
	Status     string `dynamodbav:"status"`
	// Validade AAAA-MM-DD; vazia = sem expiração.
	Validade string `dynamodbav:"validade,omitempty"`
	CriadaEm int64  `dynamodbav:"criadaEm"`
}

// Vigente = ATIVA e dentro da validade (o dia da validade ainda vale).
func (l Licenca) Vigente(hoje string) bool {
	return l.Status == LicencaAtiva && (l.Validade == "" || hoje <= l.Validade)
}

// contratacao é o item EMPRESA#<e> / CONTRATACAO: as licenças e o plano da empresa.
type contratacao struct {
	Licencas         map[string]Licenca `dynamodbav:"licencas"`
	PlanoID          string             `dynamodbav:"planoId,omitempty"`
	PlanoAtribuidoEm int64              `dynamodbav:"planoAtribuidoEm,omitempty"`
	// PlanoValidoAte (AAAA-MM-DD, inclusive) é até quando o plano pago vale; vazio = sem prazo (o plano que o operador
	// atribui e o padrão). A cobrança estende a cada pagamento e encerra no estorno.
	PlanoValidoAte string `dynamodbav:"planoValidoAte,omitempty"`
	Versao         int64  `dynamodbav:"versao"`
}

// contrato é o item EMPRESA#<e> / CONTRATO#<id>.
type contrato struct {
	ID             string `dynamodbav:"id"`
	Status         string `dynamodbav:"status"`
	InicioVigencia string `dynamodbav:"inicioVigencia"`
	FimVigencia    string `dynamodbav:"fimVigencia,omitempty"`
	CriadoEm       int64  `dynamodbav:"criadoEm"`
	Versao         int64  `dynamodbav:"versao"`
}

// Plano é um pacote de módulos da plataforma (sem empresa).
type Plano struct {
	ID               string   `dynamodbav:"id"`
	Codigo           string   `dynamodbav:"codigo"`
	Nome             string   `dynamodbav:"nome"`
	Descricao        string   `dynamodbav:"descricao,omitempty"`
	Modulos          []string `dynamodbav:"modulos"`
	LimiteDeUsuarios *int     `dynamodbav:"limiteDeUsuarios,omitempty"`
	// LimiteDeEmpresas: quantas empresas a conta do plano pode ter (multiempresa); nil = 1 (os planos de antes).
	LimiteDeEmpresas *int  `dynamodbav:"limiteDeEmpresas,omitempty"`
	Ativo            bool  `dynamodbav:"ativo"`
	Padrao           bool  `dynamodbav:"padrao"`
	CriadoEm         int64 `dynamodbav:"criadoEm"`
	Versao           int64 `dynamodbav:"versao"`
	// PedidosDaLiaPorMes é o saldo de pedidos da Lia que o plano dá por mês; nil = o padrão do ambiente.
	PedidosDaLiaPorMes *int `dynamodbav:"pedidosDaLiaPorMes,omitempty"`
	// PrecoMensal e PrecoAnual em centavos; nil = o plano não é vendido nesse ciclo (a tela Assinatura só mostra plano
	// ativo com preço).
	PrecoMensal *int64 `dynamodbav:"precoMensal,omitempty"`
	PrecoAnual  *int64 `dynamodbav:"precoAnual,omitempty"`
	// PrecoMensalDepois é o preço mensal do 2º ano em diante (o PrecoMensal vira o preço do 1º ano, na landing); nil =
	// o mesmo de sempre.
	PrecoMensalDepois *int64 `dynamodbav:"precoMensalDepois,omitempty"`
	// Destaque: o plano em evidência na landing ("Mais escolhido").
	Destaque bool `dynamodbav:"destaque,omitempty"`
	// Itens: o que mais vem no plano, como a landing lista ("1h de consultoria inclusa", "Empresa adicional" com
	// preço). Pequeno e limitado (até maxItensDoPlano), por isso dentro do item do plano.
	Itens []ItemDoPlano `dynamodbav:"itens,omitempty"`
	// OrdemNoSite: a posição do card na landing (1 = o primeiro), definida pelo operador; nil = depois dos
	// numerados, pelo preço.
	OrdemNoSite *int `dynamodbav:"ordemNoSite,omitempty"`
	// PedidosDoPacoteDaLia e PrecoDoPacoteDaLia (centavos): o pacote extra de pedidos da Lia à venda com o plano, como
	// a landing mostra ("+ 100 pedidos por R$ 10,90"); os dois juntos ou nenhum.
	PedidosDoPacoteDaLia *int   `dynamodbav:"pedidosDoPacoteDaLia,omitempty"`
	PrecoDoPacoteDaLia   *int64 `dynamodbav:"precoDoPacoteDaLia,omitempty"`
	// PrecoDaEmpresaExtra (centavos, por mês): o preço de cada empresa além das do plano, como o pacote da Lia; nil =
	// o plano não vende empresa extra. Quem libera é o operador (EMPRESA#<titular> / EMPRESA_EXTRA#<id>).
	PrecoDaEmpresaExtra *int64 `dynamodbav:"precoDaEmpresaExtra,omitempty"`
}

// ItemDoPlano é um benefício do plano; com PrecoMensal, é um adicional cobrado à parte ("+ R$ 99/mês").
type ItemDoPlano struct {
	Texto       string `dynamodbav:"texto"`
	PrecoMensal *int64 `dynamodbav:"precoMensal,omitempty"`
}

func (p Plano) incluiModulo(codigo string) bool { return slices.Contains(p.Modulos, codigo) }

// desligado é o item MODULOS_DESLIGADOS / <codigo>.
type desligado struct {
	Codigo       string `dynamodbav:"codigo"`
	DesligadoEm  int64  `dynamodbav:"desligadoEm"`
	DesligadoPor string `dynamodbav:"desligadoPor,omitempty"`
}

type store struct {
	c      *dynamo.Cliente
	tabela string
	// auditar devolve os itens da trilha de auditoria para a mudança na contratação (ver auditoria.go); nil = não
	// audita.
	auditar func(ctx context.Context, e tenant.EmpresaID, antes, depois contratacao) ([]types.TransactWriteItem, error)
}

func texto(s string) types.AttributeValue { return &types.AttributeValueMemberS{Value: s} }

func numero(n int64) types.AttributeValue {
	v, _ := attributevalue.Marshal(n)
	return v
}

func chave(pk, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: texto(pk), dynamo.SK: texto(sk)}
}

const skDaContratacao = "CONTRATACAO"

func chaveDaContratacao(e tenant.EmpresaID) map[string]types.AttributeValue {
	return chave(dynamo.DaEmpresa(e), skDaContratacao)
}

var (
	pkDosPlanos     = dynamo.Global("PLANOS")
	pkDosDesligados = dynamo.Global("MODULOS_DESLIGADOS")
)

func chaveDoPlano(id string) map[string]types.AttributeValue { return chave(pkDosPlanos, "PLANO#"+id) }

func chaveDoCodigo(codigo string) map[string]types.AttributeValue {
	return chave(pkDosPlanos, "CODIGO#"+codigo)
}

// ---- contratação ----

func (s store) lerContratacao(ctx context.Context, e tenant.EmpresaID, consistente bool) (contratacao, bool, error) {
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDaContratacao(e), ConsistentRead: aws.Bool(consistente),
	})
	if err != nil || out.Item == nil {
		return contratacao{Licencas: map[string]Licenca{}}, false, err
	}
	var c contratacao
	if err := attributevalue.UnmarshalMap(out.Item, &c); err != nil {
		return contratacao{}, false, err
	}
	if c.Licencas == nil {
		c.Licencas = map[string]Licenca{}
	}
	return c, true, nil
}

// itemDaContratacao monta o item; com plano, entra no GSI1 do plano.
func itemDaContratacao(e tenant.EmpresaID, c contratacao) (map[string]types.AttributeValue, error) {
	item, err := attributevalue.MarshalMap(c)
	if err != nil {
		return nil, err
	}
	for k, v := range chaveDaContratacao(e) {
		item[k] = v
	}
	if c.PlanoID != "" {
		_, pk, sk := dynamo.Indice(1)
		item[pk] = texto(dynamo.Global("PLANO", c.PlanoID))
		item[sk] = texto(e.String())
	}
	return item, nil
}

// putDaContratacao grava a contratação na versão seguinte à lida (existia = havia item com a versão de c).
func (s store) putDaContratacao(e tenant.EmpresaID, c contratacao, existia bool) (*types.Put, error) {
	lida := c.Versao
	if existia {
		c.Versao++
	}
	item, err := itemDaContratacao(e, c)
	if err != nil {
		return nil, err
	}
	put := &types.Put{TableName: aws.String(s.tabela), Item: item}
	if existia {
		put.ConditionExpression = aws.String("versao = :v")
		put.ExpressionAttributeValues = map[string]types.AttributeValue{":v": numero(lida)}
	} else {
		put.ConditionExpression = aws.String("attribute_not_exists(PK)")
	}
	return put, nil
}

// alterarContratacao lê, aplica a mudança e grava com a condição da versão; tenta de novo se outra gravação
// passou na frente. extras entram na mesma transação (ex.: o contrato, a conferência do plano), e depois deles os
// itens da trilha de auditoria (no fim, para errExtraRecusado continuar apontando o extra).
func (s store) alterarContratacao(ctx context.Context, e tenant.EmpresaID,
	mudar func(c *contratacao) ([]types.TransactWriteItem, error)) (contratacao, error) {
	for tentativa := 0; ; tentativa++ {
		c, existia, err := s.lerContratacao(ctx, e, true)
		if err != nil {
			return contratacao{}, err
		}
		antes := c.copiar()
		extras, err := mudar(&c)
		if err != nil {
			return contratacao{}, err
		}
		var auditoria []types.TransactWriteItem
		if s.auditar != nil {
			if auditoria, err = s.auditar(ctx, e, antes, c); err != nil {
				return contratacao{}, err
			}
		}
		put, err := s.putDaContratacao(e, c, existia)
		if err != nil {
			return contratacao{}, err
		}
		if len(extras) == 0 && len(auditoria) == 0 {
			_, err = s.c.Gravar(ctx, &dynamodb.PutItemInput{
				TableName: put.TableName, Item: put.Item, ConditionExpression: put.ConditionExpression,
				ExpressionAttributeValues: put.ExpressionAttributeValues,
			})
		} else {
			itens := append([]types.TransactWriteItem{{Put: put}}, extras...)
			itens = append(itens, auditoria...)
			_, err = s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
			if i := indiceRecusado(err); i > 0 && i <= len(extras) {
				return contratacao{}, errExtraRecusado{indice: i - 1}
			}
		}
		if err == nil {
			if existia {
				c.Versao++
			}
			return c, nil
		}
		if !dynamo.CondicaoFalhou(err) || tentativa == 3 {
			if dynamo.CondicaoFalhou(err) {
				return contratacao{}, erros.VersaoDesatualizada
			}
			return contratacao{}, err
		}
	}
}

// errExtraRecusado: a condição de um dos itens extras da transação falhou.
type errExtraRecusado struct{ indice int }

func (e errExtraRecusado) Error() string { return "condição recusada no item extra" }

// indiceRecusado é a posição do item cuja condição recusou a transação; -1 se não foi isso.
func indiceRecusado(err error) int {
	var cancelada *types.TransactionCanceledException
	if errors.As(err, &cancelada) {
		for i, motivo := range cancelada.CancellationReasons {
			if aws.ToString(motivo.Code) == "ConditionalCheckFailed" {
				return i
			}
		}
	}
	return -1
}

func (s store) putDoContrato(e tenant.EmpresaID, c contrato) (types.TransactWriteItem, error) {
	item, err := attributevalue.MarshalMap(c)
	if err != nil {
		return types.TransactWriteItem{}, err
	}
	for k, v := range chave(dynamo.DaEmpresa(e), "CONTRATO#"+c.ID) {
		item[k] = v
	}
	return types.TransactWriteItem{Put: &types.Put{
		TableName: aws.String(s.tabela), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)"),
	}}, nil
}

// conferirPlanoAtivo entra na transação que põe a empresa num plano: ele ainda existe e está ativo.
func (s store) conferirPlanoAtivo(id string) types.TransactWriteItem {
	return types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
		TableName: aws.String(s.tabela), Key: chaveDoPlano(id),
		ConditionExpression:       aws.String("attribute_exists(PK) AND ativo = :sim"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":sim": &types.AttributeValueMemberBOOL{Value: true}},
	}}
}

// contarEmpresasDoPlano conta, pelo GSI1, as empresas que estão no plano.
func (s store) contarEmpresasDoPlano(ctx context.Context, id string) (int64, error) {
	indice, pk, _ := dynamo.Indice(1)
	var total int64
	p := dynamodb.NewQueryPaginator(s.c.API, &dynamodb.QueryInput{
		TableName: aws.String(s.tabela), IndexName: aws.String(indice),
		KeyConditionExpression:    aws.String(pk + " = :p"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":p": texto(dynamo.Global("PLANO", id))},
		Select:                    types.SelectCount,
	})
	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		if err != nil {
			return 0, err
		}
		total += int64(out.Count)
	}
	return total, nil
}

// ---- planos ----

// listarPlanos devolve todos os planos, por nome.
func (s store) listarPlanos(ctx context.Context) ([]Plano, error) {
	var planos []Plano
	p := dynamodb.NewQueryPaginator(s.c.API, &dynamodb.QueryInput{
		TableName:              aws.String(s.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :sk)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": texto(pkDosPlanos), ":sk": texto("PLANO#"),
		},
		ConsistentRead: aws.Bool(true),
	})
	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		var pagina []Plano
		if err := attributevalue.UnmarshalListOfMaps(out.Items, &pagina); err != nil {
			return nil, err
		}
		planos = append(planos, pagina...)
	}
	slices.SortStableFunc(planos, func(a, b Plano) int {
		if c := strings.Compare(strings.ToLower(a.Nome), strings.ToLower(b.Nome)); c != 0 {
			return c
		}
		return strings.Compare(a.Nome, b.Nome)
	})
	return planos, nil
}

func (s store) buscarPlano(ctx context.Context, id string) (Plano, bool, error) {
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDoPlano(id), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return Plano{}, false, err
	}
	var p Plano
	err = attributevalue.UnmarshalMap(out.Item, &p)
	return p, err == nil, err
}

// buscarPadrao é o plano padrão (o das empresas novas), se houver.
func (s store) buscarPadrao(ctx context.Context) (Plano, bool, error) {
	planos, err := s.listarPlanos(ctx)
	if err != nil {
		return Plano{}, false, err
	}
	for _, p := range planos {
		if p.Padrao {
			return p, true, nil
		}
	}
	return Plano{}, false, nil
}

// putDoPlano grava o plano. lida < 0 = plano novo (não pode existir); senão a versão que estava no banco.
func (s store) putDoPlano(p Plano, lida int64) (types.TransactWriteItem, error) {
	if p.Modulos == nil {
		p.Modulos = []string{}
	}
	item, err := attributevalue.MarshalMap(p)
	if err != nil {
		return types.TransactWriteItem{}, err
	}
	for k, v := range chaveDoPlano(p.ID) {
		item[k] = v
	}
	put := &types.Put{TableName: aws.String(s.tabela), Item: item}
	if lida < 0 {
		put.ConditionExpression = aws.String("attribute_not_exists(PK)")
	} else {
		put.ConditionExpression = aws.String("versao = :v")
		put.ExpressionAttributeValues = map[string]types.AttributeValue{":v": numero(lida)}
	}
	return types.TransactWriteItem{Put: put}, nil
}

// tirarPadrao é o item da transação que tira o padrão do plano anterior.
func (s store) tirarPadrao(anterior Plano) types.TransactWriteItem {
	return types.TransactWriteItem{Update: &types.Update{
		TableName: aws.String(s.tabela), Key: chaveDoPlano(anterior.ID),
		UpdateExpression:    aws.String("SET padrao = :nao, versao = versao + :um"),
		ConditionExpression: aws.String("versao = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":nao": &types.AttributeValueMemberBOOL{Value: false}, ":um": numero(1), ":v": numero(anterior.Versao),
		},
	}}
}

// ---- módulos desligados ----

func (s store) listarDesligados(ctx context.Context) (map[string]desligado, error) {
	out, err := s.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(s.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": texto(pkDosDesligados)},
		ConsistentRead:            aws.Bool(true),
	})
	if err != nil {
		return nil, err
	}
	var lista []desligado
	if err := attributevalue.UnmarshalListOfMaps(out.Items, &lista); err != nil {
		return nil, err
	}
	mapa := make(map[string]desligado, len(lista))
	for _, d := range lista {
		mapa[d.Codigo] = d
	}
	return mapa, nil
}

func (s store) desligar(ctx context.Context, d desligado) error {
	item, err := attributevalue.MarshalMap(d)
	if err != nil {
		return err
	}
	for k, v := range chave(pkDosDesligados, d.Codigo) {
		item[k] = v
	}
	_, err = s.c.Gravar(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(s.tabela), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)"),
	})
	if dynamo.CondicaoFalhou(err) {
		return nil // já estava desligado
	}
	return err
}

func (s store) ligar(ctx context.Context, codigo string) error {
	_, err := s.c.Excluir(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(s.tabela), Key: chave(pkDosDesligados, codigo)})
	return err
}

// ---- exclusão da empresa ----

// itensPorLimpeza é o teto de itens apagados por transação na limpeza.
const itensPorLimpeza = 25

// limparEmpresa apaga um lote da partição da empresa (a contratação e os contratos) e diz quantos itens apagou.
func (s store) limparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	out, err := s.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(s.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": texto(dynamo.DaEmpresa(e))},
		ProjectionExpression:      aws.String("PK, SK"),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(int32(min(max(lote, 1), itensPorLimpeza))),
	})
	if err != nil || len(out.Items) == 0 {
		return 0, err
	}
	itens := make([]types.TransactWriteItem, 0, len(out.Items))
	for _, item := range out.Items {
		itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{
			TableName: aws.String(s.tabela), Key: map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]},
		}})
	}
	if _, err := s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens}); err != nil {
		return 0, err
	}
	return len(itens), nil
}

// empresas é o limite de empresas da conta do plano (ausente = 1, o caso de antes do multiempresa).
func (p Plano) empresas() int {
	if p.LimiteDeEmpresas == nil || *p.LimiteDeEmpresas < 1 {
		return 1
	}
	return *p.LimiteDeEmpresas
}
