// Package estoque é o módulo Estoque (no Java: estoque, código ESTOQUE): materiais, locais (depósito, obra,
// loja, veículo) e o saldo de cada material em cada local, mudado só pelos movimentos (entrada, saída, transferência e
// ajuste de contagem). Movimento não se edita: cancela (o saldo volta) e registra de novo. Sem rotina (o "abaixo do
// mínimo" é calculado na leitura, como no Java).
//
// A entrada com nota (entradas.go) registra vários materiais de uma vez, com o custo de cada um (que muda o custo médio
// do material, custo.go) e, se pedido, gera a conta a pagar no Financeiro pela porta internal/financeiro/api. A
// requisição da obra (requisicoes.go) é o pedido de material para um local; aprovada, vira transferências. O XML da
// NF-e (nfe.go) só é lido para pré-preencher a entrada, sem gravar nada. A saída pode levar a obra (centro de custo
// do Financeiro) com o valor congelado (obra.go); a ficha do material (ficha.go) é o kardex com o saldo linha a linha;
// o inventário (inventario.go) conta um local inteiro e grava os ajustes.
//
// Modelagem (docs/MODELAGEM.md), tudo na partição da empresa (PK = EMPRESA#<id>):
//
//	SK = MATERIAL#<id>                  o material
//	SK = LOCAL#<id>                     o local
//	SK = NOME_MATERIAL#<nome>           o material com esse nome em minúsculas (o índice único do Java)
//	SK = NOME_LOCAL#<nome>              o local com esse nome em minúsculas
//	SK = SALDO#<material>#<local>       o saldo do material no local (item de resumo: muda na transação do movimento)
//	SK = MOVIMENTO#<id>                 um movimento
//	SK = USO#MATERIAL#<id>              marca de que o material tem movimento (não se exclui mais)
//	SK = USO#LOCAL#<id>                 marca de que o local tem movimento
//	SK = ENTRADA#<id>                   a entrada com nota (itens, frete, desconto, contas geradas)
//	SK = REQUISICAO#<id>                a requisição da obra (itens dentro do item)
//	SK = SEQ#REQUISICAO                 o último número de requisição da empresa
//	SK = SAIDA_DA_OBRA#<centro>#<data>#<movimento>  a saída consumida por uma obra (obra.go)
//	SK = CONSUMO#<centro>#<material>    o resumo do consumo do material na obra (na transação da saída)
//	SK = INVENTARIO#<data>#<criadoEm>#<id>  o inventário de um local, com as contagens (inventario.go)
//
// Cada movimento grava, numa transação só: o movimento, o saldo de cada local que ele toca (a retirada com a condição
// "quantidade >= pedido", que garante o saldo nunca negativo, como o UPDATE ... WHERE do Java), as marcas de uso e a
// conferência de que o material e os locais existem e estão ativos.
//
// Materiais e locais de uma empresa são poucos (dezenas a centenas) e os saldos são materiais × locais: as listas leem
// esses itens da partição e filtram, juntam os nomes e paginam aqui. Os nomes que as listas de saldos e de movimentos
// mostram vêm do cadastro na hora da leitura (como a junção do Java), não de cópia: renomear vale na hora.
package estoque

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// Codigo do módulo (licença e acessos).
const Codigo = "ESTOQUE"

// Acessos do recurso ESTOQUE.
const (
	AcessoVisualizar = Codigo + "_VISUALIZAR"
	AcessoEditar     = Codigo + "_EDITAR"
)

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "estoque"}

// Licencas diz se a empresa tem licença vigente do módulo. O main liga um adaptador de internal/licencas/api; sem
// ele, LiberaTudo.
type Licencas interface {
	Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
}

// LiberaTudo é a licença que sempre vale.
type LiberaTudo struct{}

// Vigente sempre libera.
func (LiberaTudo) Vigente(context.Context, tenant.EmpresaID, string) (bool, error) { return true, nil }

// Usuarios dá o nome de quem pede ou atende uma requisição (o main liga a plataforma).
type Usuarios interface {
	Nome(ctx context.Context, usuarioID string) (string, bool, error)
}

// SemUsuarios não conhece ninguém (o nome fica vazio).
type SemUsuarios struct{}

// Nome nunca acha.
func (SemUsuarios) Nome(context.Context, string) (string, bool, error) { return "", false, nil }

// ModuloFinanceiro é o código da licença do Financeiro (a entrada que gera conta a pagar exige).
const ModuloFinanceiro = "FINANCEIRO"

// Deps do módulo.
type Deps struct {
	Dynamo   *dynamo.Cliente
	Relogio  relogio.Relogio
	Licencas Licencas
	// Financeiro é a porta do Financeiro (internal/financeiro/api); nil = a entrada não gera conta.
	Financeiro financeiroapi.ContasDoEstoque
	Usuarios   Usuarios
}

// Modulo Estoque.
type Modulo struct {
	c          *dynamo.Cliente
	tabela     string
	relogio    relogio.Relogio
	licencas   Licencas
	financeiro financeiroapi.ContasDoEstoque
	usuarios   Usuarios
}

// Novo cria o módulo.
func Novo(d Deps) *Modulo {
	if d.Licencas == nil {
		d.Licencas = LiberaTudo{}
	}
	if d.Usuarios == nil {
		d.Usuarios = SemUsuarios{}
	}
	m := &Modulo{c: d.Dynamo, relogio: d.Relogio, licencas: d.Licencas, financeiro: d.Financeiro, usuarios: d.Usuarios}
	if d.Dynamo != nil {
		m.tabela = d.Dynamo.Tabela(Tabela.Nome)
	}
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

const raiz = "/estoque"

// Rotas do módulo. GET exige ESTOQUE_VISUALIZAR e o resto _EDITAR (a regra padrão do Java), menos pedir e cancelar
// uma requisição da obra, que só pedem _VISUALIZAR (pedir não mexe no saldo: o mestre de obra pede, o escritório
// atende); toda rota exige empresa e licença do módulo.
func (m *Modulo) Rotas(rt *web.Roteador) {
	com := func(acesso, metodo, caminho string, h web.Handler) {
		rt.Handle(metodo+" "+raiz+caminho, auth.ExigirAcesso(acesso)(auth.ExigirEmpresa(m.licenciado(h))))
	}
	r := func(metodo, caminho string, h web.Handler) {
		acesso := AcessoEditar
		if metodo == http.MethodGet {
			acesso = AcessoVisualizar
		}
		com(acesso, metodo, caminho, h)
	}
	r("GET", "/materiais", m.listarMateriais)
	r("POST", "/materiais", m.criarMaterial)
	r("GET", "/materiais/{id}", m.buscarMaterial)
	r("GET", "/materiais/{id}/ficha", m.fichaDoMaterial)
	r("PUT", "/materiais/{id}", m.editarMaterial)
	r("DELETE", "/materiais/{id}", m.excluirMaterial)

	r("GET", "/locais", m.listarLocais)
	r("POST", "/locais", m.criarLocal)
	r("GET", "/locais/{id}", m.buscarLocal)
	r("PUT", "/locais/{id}", m.editarLocal)
	r("DELETE", "/locais/{id}", m.excluirLocal)

	r("GET", "/movimentos", m.listarMovimentos)
	r("POST", "/movimentos/entrada", m.registrarEntrada)
	r("POST", "/movimentos/saida", m.registrarSaida)
	r("POST", "/movimentos/transferencia", m.registrarTransferencia)
	r("POST", "/movimentos/ajuste", m.registrarAjuste)
	r("POST", "/movimentos/{id}/cancelar", m.cancelarMovimento)

	r("GET", "/saldos", m.listarSaldos)
	r("GET", "/consumo", m.consumoDaObra)

	r("GET", "/inventarios", m.listarInventarios)
	r("POST", "/inventarios", m.registrarInventario)

	r("POST", "/entradas", m.registrarEntradaComNota)
	r("GET", "/entradas/{id}", m.buscarEntrada)
	r("POST", "/entradas/{id}/cancelar", m.cancelarEntrada)
	r("POST", "/entradas/xml", m.lerXMLDaNota)

	r("GET", "/requisicoes", m.listarRequisicoes)
	com(AcessoVisualizar, "POST", "/requisicoes", m.criarRequisicao)
	r("GET", "/requisicoes/{id}", m.buscarRequisicao)
	r("POST", "/requisicoes/{id}/aprovar", m.aprovarRequisicao)
	r("POST", "/requisicoes/{id}/recusar", m.recusarRequisicao)
	com(AcessoVisualizar, "POST", "/requisicoes/{id}/cancelar", m.cancelarRequisicao)
}

// licenciado recusa empresa sem licença vigente: 403 COMUM.MODULO_NAO_LICENCIADO, como o interceptor do Java.
func (m *Modulo) licenciado(h web.Handler) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		e, _ := tenant.DoContexto(r.Context())
		ok, err := m.licencas.Vigente(r.Context(), e, Codigo)
		if err != nil {
			return err
		}
		if !ok {
			return erros.Novo(erros.AcessoNegado, "COMUM.MODULO_NAO_LICENCIADO",
				"Empresa sem licença ativa para o módulo "+Codigo+".")
		}
		return h(w, r)
	}
}

// empresa da requisição (as rotas passam pelo ExigirEmpresa).
func empresa(r *http.Request) tenant.EmpresaID {
	e, _ := tenant.DoContexto(r.Context())
	return e
}

func (m *Modulo) agora() time.Time { return m.relogio.Agora() }

func (m *Modulo) hoje() Data { return hojeEm(m.relogio.Agora()) }

// LimparEmpresa apaga um lote dos itens da empresa (a exclusão de empresa em etapas da plataforma); devolve quantos
// apagou (zero = acabou).
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	lote = min(max(lote, 1), itensPorTransacao)
	out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(dynamo.DaEmpresa(e))},
		ProjectionExpression:      aws.String("PK, SK"),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(int32(lote)),
	})
	if err != nil || len(out.Items) == 0 {
		return 0, err
	}
	t := m.novaTransacao()
	for _, item := range out.Items {
		t.excluir(map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]}, "", nil)
	}
	return len(out.Items), m.executar(ctx, t)
}

// ---------------------------------------------------------------------------------------------------------------
// Acesso ao DynamoDB

// itensPorTransacao é o máximo do TransactWriteItems.
const itensPorTransacao = 100

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

func verdadeiro() types.AttributeValue { return &types.AttributeValueMemberBOOL{Value: true} }

func (m *Modulo) chave(e tenant.EmpresaID, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.DaEmpresa(e)), dynamo.SK: s(sk)}
}

// item monta o item gravado: o valor e a chave.
func (m *Modulo) item(e tenant.EmpresaID, sk string, v any) (map[string]types.AttributeValue, error) {
	av, err := attributevalue.MarshalMap(v)
	if err != nil {
		return nil, err
	}
	for k, val := range m.chave(e, sk) {
		av[k] = val
	}
	return av, nil
}

// obter lê um item (leitura consistente). Falso se não existe.
func (m *Modulo) obter(ctx context.Context, e tenant.EmpresaID, sk string, destino any) (bool, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, sk), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return false, err
	}
	return true, attributevalue.UnmarshalMap(out.Item, destino)
}

// doTipo lê todos os itens da partição da empresa cuja SK começa com o prefixo, já convertidos.
func doTipo[T any](ctx context.Context, m *Modulo, e tenant.EmpresaID, prefixo string) ([]T, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(m.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :p)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":p": s(prefixo),
		},
		ConsistentRead: aws.Bool(true),
	}
	var lidos []T
	for {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			var v T
			if err := attributevalue.UnmarshalMap(item, &v); err != nil {
				return nil, err
			}
			lidos = append(lidos, v)
		}
		if len(out.LastEvaluatedKey) == 0 {
			return lidos, nil
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
}

// transacao junta as gravações de uma operação (tudo ou nada).
type transacao struct {
	tabela string
	itens  []types.TransactWriteItem
}

func (m *Modulo) novaTransacao() *transacao { return &transacao{tabela: m.tabela} }

// proximo é a posição que o próximo item terá (para saber qual condição recusou a transação).
func (t *transacao) proximo() int { return len(t.itens) }

func (t *transacao) gravar(item map[string]types.AttributeValue, condicao string, valores map[string]types.AttributeValue) {
	p := &types.Put{TableName: aws.String(t.tabela), Item: item}
	if condicao != "" {
		p.ConditionExpression = aws.String(condicao)
		if len(valores) > 0 {
			p.ExpressionAttributeValues = valores
		}
	}
	t.itens = append(t.itens, types.TransactWriteItem{Put: p})
}

func (t *transacao) atualizar(chave map[string]types.AttributeValue, expressao, condicao string, valores map[string]types.AttributeValue) {
	u := &types.Update{TableName: aws.String(t.tabela), Key: chave, UpdateExpression: aws.String(expressao),
		ExpressionAttributeValues: valores}
	if condicao != "" {
		u.ConditionExpression = aws.String(condicao)
	}
	t.itens = append(t.itens, types.TransactWriteItem{Update: u})
}

func (t *transacao) excluir(chave map[string]types.AttributeValue, condicao string, valores map[string]types.AttributeValue) {
	d := &types.Delete{TableName: aws.String(t.tabela), Key: chave}
	if condicao != "" {
		d.ConditionExpression = aws.String(condicao)
		if len(valores) > 0 {
			d.ExpressionAttributeValues = valores
		}
	}
	t.itens = append(t.itens, types.TransactWriteItem{Delete: d})
}

// conferir põe na transação uma condição sobre um item que ela não grava.
func (t *transacao) conferir(chave map[string]types.AttributeValue, condicao string, valores map[string]types.AttributeValue) {
	c := &types.ConditionCheck{TableName: aws.String(t.tabela), Key: chave, ConditionExpression: aws.String(condicao)}
	if len(valores) > 0 {
		c.ExpressionAttributeValues = valores
	}
	t.itens = append(t.itens, types.TransactWriteItem{ConditionCheck: c})
}

func (m *Modulo) executar(ctx context.Context, t *transacao) error {
	if len(t.itens) == 0 {
		return nil
	}
	_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: t.itens})
	return err
}

// recusados são as posições dos itens cuja condição recusou a transação (vazio se a falha foi outra).
func recusados(err error) map[int]bool {
	var cancelada *types.TransactionCanceledException
	if !errors.As(err, &cancelada) {
		return nil
	}
	r := map[int]bool{}
	for i, motivo := range cancelada.CancellationReasons {
		if aws.ToString(motivo.Code) == "ConditionalCheckFailed" {
			r[i] = true
		}
	}
	return r
}

const (
	naoExiste = "attribute_not_exists(PK)"
	existe    = "attribute_exists(PK)"
)

// versaoIgual é a condição do controle otimista: o item ainda está na versão lida.
func versaoIgual(v int64) (string, map[string]types.AttributeValue) {
	return "versao = :versaoLida", map[string]types.AttributeValue{":versaoLida": n(v)}
}
