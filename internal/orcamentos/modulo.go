// Package orcamentos é o módulo Orçamentos: os orçamentos que a construtora dá aos clientes e a negociação de cada um
// num funil (Rascunho → Enviado → Em negociação → Ganho / Perdido), com temperatura, origem, motivo da perda, o
// próximo contato combinado com o cliente, a proposta para imprimir em PDF (com a marca da empresa), os textos padrão
// da empresa (o "modelo") e, quando ganha, o contrato criado no módulo Contratos (pela porta internal/contratos/api) e
// a obra aberta no Financeiro (pela porta internal/financeiro/api).
//
// Modelagem (docs/MODELAGEM.md), tudo na partição da empresa (PK = EMPRESA#<id>):
//
//	SK = ORCAMENTO#<id>      o orçamento: cliente, itens e o histórico das etapas dentro do item (limitados)
//	SK = SEQ#ORCAMENTO       o último número de orçamento da empresa
//	SK = MODELO              os textos padrão (condições, observações, rodapé, validade em dias)
//	SK = RETORNO#<data>#<id> a marca do orçamento aberto com próximo contato (o contador "para retornar" do Início),
//	                         gravada e apagada na mesma transação do orçamento
//
// Os orçamentos de uma empresa pequena são centenas por ano: a lista, o funil, os resultados e as sugestões de
// concorrente leem a partição e filtram aqui, como o Comercial e os Contratos.
package orcamentos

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
	contratosapi "github.com/odanielbarbosa/modul-api/internal/contratos/api"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// Codigo do módulo (licença e acessos).
const Codigo = "ORCAMENTOS"

// Acessos do recurso ORCAMENTOS.
const (
	AcessoVisualizar = Codigo + "_VISUALIZAR"
	AcessoEditar     = Codigo + "_EDITAR"
)

// ModuloContratos é o código dos Contratos: "Criar contrato" exige a licença dele e o acesso de editar contratos.
const (
	ModuloContratos       = "CONTRATOS"
	AcessoEditarContratos = ModuloContratos + "_EDITAR"
)

// ModuloFinanceiro é o código do Financeiro: abrir a obra exige a licença dele e que a pessoa veja o Financeiro.
const (
	ModuloFinanceiro           = "FINANCEIRO"
	AcessoVisualizarFinanceiro = ModuloFinanceiro + "_VISUALIZAR"
	AcessoEditarFinanceiro     = ModuloFinanceiro + "_EDITAR"
)

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "orcamentos"}

// Licencas diz se a empresa tem licença vigente de um módulo (ORCAMENTOS nas rotas; CONTRATOS no "Criar contrato").
// O main liga um adaptador de internal/licencas/api; sem ele, LiberaTudo.
type Licencas interface {
	Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
}

// LiberaTudo é a licença que sempre vale.
type LiberaTudo struct{}

// Vigente sempre libera.
func (LiberaTudo) Vigente(context.Context, tenant.EmpresaID, string) (bool, error) { return true, nil }

// Pessoa é um usuário da empresa (o responsável por um orçamento).
type Pessoa struct {
	ID   string
	Nome string
}

// Usuarios é o que o módulo precisa saber dos usuários (dono: módulo plataforma).
type Usuarios interface {
	// Ativo é o usuário ativo da empresa; falso = não existe, é de outra empresa ou está inativo.
	Ativo(ctx context.Context, empresa tenant.EmpresaID, usuarioID string) (Pessoa, bool, error)
	// AtivosComAcesso são os usuários ativos da empresa com o acesso, em ordem de nome.
	AtivosComAcesso(ctx context.Context, empresa tenant.EmpresaID, acesso string) ([]Pessoa, error)
}

// SemUsuarios não conhece ninguém.
type SemUsuarios struct{}

// Ativo nunca acha.
func (SemUsuarios) Ativo(context.Context, tenant.EmpresaID, string) (Pessoa, bool, error) {
	return Pessoa{}, false, nil
}

// AtivosComAcesso não tem ninguém.
func (SemUsuarios) AtivosComAcesso(context.Context, tenant.EmpresaID, string) ([]Pessoa, error) {
	return nil, nil
}

// DadosDaEmpresa são os dados da empresa que vão na proposta.
type DadosDaEmpresa struct {
	RazaoSocial  string
	NomeFantasia string
	// Cnpj só com os dígitos (vazio = ainda não informado).
	Cnpj     string
	Telefone string
	// Endereco numa linha (vazio = sem endereço).
	Endereco string
	// LogoAtualizadoEm: quando o logo da empresa mudou (nil = sem logo). O front busca a imagem em
	// GET /minha-empresa/logo?v=<isto>.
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
	// Contratos é a porta dos Contratos (internal/contratos/api); nil = "Criar contrato" indisponível.
	Contratos contratosapi.Contratos
	// Financeiro é a porta do Financeiro (internal/financeiro/api); nil = "Abrir a obra" indisponível.
	Financeiro financeiroapi.ObrasDoOrcamento
}

// Modulo Orçamentos.
type Modulo struct {
	c         *dynamo.Cliente
	tabela    string
	relogio   relogio.Relogio
	licencas  Licencas
	usuarios  Usuarios
	empresas  Empresas
	contratos contratosapi.Contratos
	obras     financeiroapi.ObrasDoOrcamento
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
		contratos: d.Contratos, obras: d.Financeiro}
	if d.Dynamo != nil {
		m.tabela = d.Dynamo.Tabela(Tabela.Nome)
	}
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

const raiz = "/orcamentos"

// Rotas do módulo. GET exige ORCAMENTOS_VISUALIZAR e o resto _EDITAR; toda rota exige empresa e licença do módulo.
func (m *Modulo) Rotas(rt *web.Roteador) {
	r := func(metodo, caminho string, h web.Handler) {
		acesso := AcessoEditar
		if metodo == http.MethodGet {
			acesso = AcessoVisualizar
		}
		rt.Handle(metodo+" "+raiz+caminho, auth.ExigirAcesso(acesso)(auth.ExigirEmpresa(m.licenciado(h))))
	}
	r("GET", "", m.listar)
	r("POST", "", m.criar)
	r("GET", "/funil", m.funil)
	r("GET", "/resultados", m.resultados)
	r("GET", "/concorrentes", m.concorrentes)
	r("GET", "/responsaveis", m.responsaveis)
	r("GET", "/para-retornar", m.paraRetornar)
	r("GET", "/modelo", m.lerModelo)
	r("PUT", "/modelo", m.salvarModelo)
	r("GET", "/{id}", m.buscar)
	r("PUT", "/{id}", m.editar)
	r("DELETE", "/{id}", m.excluir)
	r("POST", "/{id}/etapa", m.mudarEtapa)
	r("GET", "/{id}/proposta", m.proposta)
	r("POST", "/{id}/contrato", m.criarContrato)
	r("POST", "/{id}/obra", m.abrirObra)
	r("POST", "/{id}/proximo-contato", m.marcarProximoContato)
	r("POST", "/{id}/duplicar", m.duplicar)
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
