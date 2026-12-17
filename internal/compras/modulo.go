// Package compras é o módulo Compras: as cotações de preço com vários fornecedores e os pedidos de compra, do rascunho
// à aprovação e ao recebimento. Receber o pedido, com o Estoque, grava a entrada com nota (e a conta a pagar no
// Financeiro) pela porta internal/estoque/api.
//
// Modelagem (docs/MODELAGEM.md), tudo na partição da empresa (PK = EMPRESA#<id>):
//
//	SK = PEDIDO#<id>    o pedido de compra: fornecedor, itens e o histórico dentro do item (limitados)
//	SK = SEQ#PEDIDO     o último número de pedido da empresa
//	SK = COTACAO#<id>   a cotação: itens e as propostas dos fornecedores (até 6) dentro do item
//	SK = SEQ#COTACAO    o último número de cotação da empresa
//
// Os pedidos de uma empresa pequena são centenas por ano: a lista e o resumo leem a partição e filtram aqui, como os
// Orçamentos.
package compras

import (
	"context"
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
	estoqueapi "github.com/odanielbarbosa/modul-api/internal/estoque/api"
)

// Codigo do módulo (licença e acessos).
const Codigo = "COMPRAS"

// Acessos do recurso COMPRAS.
const (
	AcessoVisualizar = Codigo + "_VISUALIZAR"
	AcessoEditar     = Codigo + "_EDITAR"
)

// ModuloEstoque é o código do Estoque: receber no estoque exige a licença dele e o acesso de editar o estoque.
const (
	ModuloEstoque       = "ESTOQUE"
	AcessoEditarEstoque = ModuloEstoque + "_EDITAR"
)

// AcessoEditarFinanceiro é o acesso que gerar a conta a pagar ao receber exige: editar o Financeiro.
const AcessoEditarFinanceiro = "FINANCEIRO_EDITAR"

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "compras"}

// Licencas diz se a empresa tem licença vigente de um módulo. O main liga um adaptador de internal/licencas/api; sem
// ele, LiberaTudo.
type Licencas interface {
	Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
}

// LiberaTudo é a licença que sempre vale.
type LiberaTudo struct{}

// Vigente sempre libera.
func (LiberaTudo) Vigente(context.Context, tenant.EmpresaID, string) (bool, error) { return true, nil }

// Pessoa é um usuário da empresa (quem aprovou, quem recebeu).
type Pessoa struct {
	ID   string
	Nome string
}

// Usuarios é o que o módulo precisa saber dos usuários (dono: módulo plataforma).
type Usuarios interface {
	// Ativo é o usuário ativo da empresa; falso = não existe, é de outra empresa ou está inativo.
	Ativo(ctx context.Context, empresa tenant.EmpresaID, usuarioID string) (Pessoa, bool, error)
}

// SemUsuarios não conhece ninguém.
type SemUsuarios struct{}

// Ativo nunca acha.
func (SemUsuarios) Ativo(context.Context, tenant.EmpresaID, string) (Pessoa, bool, error) {
	return Pessoa{}, false, nil
}

// DadosDaEmpresa são os dados da empresa que vão no pedido impresso.
type DadosDaEmpresa struct {
	RazaoSocial  string
	NomeFantasia string
	// Cnpj só com os dígitos (vazio = ainda não informado).
	Cnpj     string
	Telefone string
	// Endereco numa linha (vazio = sem endereço).
	Endereco string
	// LogoAtualizadoEm: quando o logo da empresa mudou (nil = sem logo).
	LogoAtualizadoEm *time.Time
}

// Empresas dá os dados da empresa (dono: módulo plataforma).
type Empresas interface {
	Dados(ctx context.Context, empresa tenant.EmpresaID) (DadosDaEmpresa, bool, error)
}

// Deps do módulo.
type Deps struct {
	Dynamo   *dynamo.Cliente
	Relogio  relogio.Relogio
	Licencas Licencas
	Usuarios Usuarios
	Empresas Empresas
	// Estoque é a porta do Estoque (internal/estoque/api); nil = receber só marca o pedido como recebido.
	Estoque estoqueapi.EntradasDeCompra
}

// Modulo Compras.
type Modulo struct {
	c        *dynamo.Cliente
	tabela   string
	relogio  relogio.Relogio
	licencas Licencas
	usuarios Usuarios
	empresas Empresas
	estoque  estoqueapi.EntradasDeCompra
}

// Novo cria o módulo.
func Novo(d Deps) *Modulo {
	if d.Licencas == nil {
		d.Licencas = LiberaTudo{}
	}
	if d.Usuarios == nil {
		d.Usuarios = SemUsuarios{}
	}
	m := &Modulo{c: d.Dynamo, relogio: d.Relogio, licencas: d.Licencas, usuarios: d.Usuarios, empresas: d.Empresas,
		estoque: d.Estoque}
	if d.Dynamo != nil {
		m.tabela = d.Dynamo.Tabela(Tabela.Nome)
	}
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

const raiz = "/compras"

// Rotas do módulo. GET exige COMPRAS_VISUALIZAR e o resto _EDITAR; toda rota exige empresa e licença do módulo.
func (m *Modulo) Rotas(rt *web.Roteador) {
	r := func(metodo, caminho string, h web.Handler) {
		acesso := AcessoEditar
		if metodo == http.MethodGet {
			acesso = AcessoVisualizar
		}
		rt.Handle(metodo+" "+raiz+caminho, auth.ExigirAcesso(acesso)(auth.ExigirEmpresa(m.licenciado(h))))
	}
	r("GET", "/resumo", m.resumoDasCompras)
	r("GET", "/fornecedores", m.fornecedores)
	r("GET", "/pedidos", m.listarPedidos)
	r("POST", "/pedidos", m.criarPedido)
	r("GET", "/pedidos/{id}", m.buscarPedido)
	r("PUT", "/pedidos/{id}", m.editarPedido)
	r("DELETE", "/pedidos/{id}", m.excluirPedido)
	r("POST", "/pedidos/{id}/aprovar", m.aprovarPedido)
	r("POST", "/pedidos/{id}/cancelar", m.cancelarPedido)
	r("POST", "/pedidos/{id}/receber", m.receberPedido)
	r("POST", "/pedidos/{id}/duplicar", m.duplicarPedido)
	r("GET", "/pedidos/{id}/documento", m.documentoDoPedido)
	r("GET", "/cotacoes", m.listarCotacoes)
	r("POST", "/cotacoes", m.criarCotacao)
	r("GET", "/cotacoes/{id}", m.buscarCotacao)
	r("PUT", "/cotacoes/{id}", m.editarCotacao)
	r("DELETE", "/cotacoes/{id}", m.excluirCotacao)
	r("POST", "/cotacoes/{id}/pedido", m.gerarPedidoDaCotacao)
	r("POST", "/cotacoes/{id}/cancelar", m.cancelarCotacao)
}

// licenciado recusa empresa sem licença vigente: 403 COMUM.MODULO_NAO_LICENCIADO.
func (m *Modulo) licenciado(h web.Handler) web.Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		ok, err := m.licencas.Vigente(r.Context(), empresa(r), Codigo)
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

// usuario do token.
func usuario(r *http.Request) auth.Usuario {
	u, _ := auth.UsuarioDoContexto(r.Context())
	return u
}

func (m *Modulo) agora() time.Time { return m.relogio.Agora() }

func (m *Modulo) hoje() string { return diaEm(m.relogio.Agora()) }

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
	itens := make([]types.TransactWriteItem, 0, len(out.Items))
	for _, item := range out.Items {
		itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela),
			Key: map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]}}})
	}
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	return len(out.Items), err
}

// ---------------------------------------------------------------------------------------------------------------
// Acesso ao DynamoDB

const (
	itensPorTransacao = 100
	naoExiste         = "attribute_not_exists(PK)"
	tentativas        = 5
)

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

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

// doTipo lê todos os itens da partição da empresa cuja SK começa com o prefixo.
func (m *Modulo) doTipo(ctx context.Context, e tenant.EmpresaID, prefixo string) ([]map[string]types.AttributeValue, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(m.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :p)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":p": s(prefixo),
		},
		ConsistentRead: aws.Bool(true),
	}
	var itens []map[string]types.AttributeValue
	for {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		itens = append(itens, out.Items...)
		if len(out.LastEvaluatedKey) == 0 {
			return itens, nil
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
}

// versaoIgual é a condição do controle otimista: o item ainda está na versão lida.
func versaoIgual(v int64) (string, map[string]types.AttributeValue) {
	return "versao = :versaoLida", map[string]types.AttributeValue{":versaoLida": n(v)}
}
