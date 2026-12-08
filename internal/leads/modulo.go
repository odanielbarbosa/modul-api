// Package leads é o módulo Gestão de Clientes (antes "Rastreador de Clientes"; no Java: leads, código LEADS):
// prospecção. Busca empresas ativas na base pública do CNPJ da Receita Federal (o Minha Receita) por ramo (CNAE), local
// (estado e município) e tempo de mercado, guarda as escolhidas como leads e acompanha cada uma num funil (Novo →
// Contatado → Interessado → Cliente / Descartado), com o próximo contato, o histórico de interações e a exportação em
// CSV. Sócios (pessoas físicas) nunca são guardados (LGPD).
//
// Modelagem (docs/MODELAGEM.md), tudo na partição da empresa (PK = EMPRESA#<id>):
//
//	SK = LEAD#<id>                      o lead: a foto da empresa na base e o acompanhamento do funil
//	SK = CNPJ#<cnpj>                    o lead daquele CNPJ (a chave única do Java: a mesma empresa entra uma vez)
//	SK = INTERACAO#<lead>#<id>          uma interação da linha do tempo do lead
//	SK = USO#<dia>                      quantas buscas a empresa fez na base pública no dia (a cota; TTL de 90 dias)
//
// Os leads de uma empresa são poucos (centenas, o front lê até 1.000 no quadro): a lista, o funil e o "para contatar"
// leem a partição e filtram aqui, como a Gestão de Contratos.
package leads

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/limite"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Codigo do módulo (licença e acessos).
const Codigo = "LEADS"

// Acessos do recurso LEADS.
const (
	AcessoVisualizar = Codigo + "_VISUALIZAR"
	AcessoEditar     = Codigo + "_EDITAR"
)

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "leads"}

// diasDeUso é quanto tempo o uso da busca fica guardado (a cota só olha o dia; o resto é histórico), como o Java.
const diasDeUso = 90

// Licencas diz se a empresa tem licença vigente do módulo. O main liga um adaptador de internal/licencas/api; sem
// ele, LiberaTudo.
type Licencas interface {
	Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
}

// LiberaTudo é a licença que sempre vale.
type LiberaTudo struct{}

// Vigente sempre libera.
func (LiberaTudo) Vigente(context.Context, tenant.EmpresaID, string) (bool, error) { return true, nil }

// Usuarios dá o nome de quem registra uma interação (dono: módulo plataforma).
type Usuarios interface {
	Nome(ctx context.Context, usuarioID string) (string, bool, error)
}

// SemUsuarios não conhece ninguém (o autor fica "Usuário").
type SemUsuarios struct{}

// Nome nunca acha.
func (SemUsuarios) Nome(context.Context, string) (string, bool, error) { return "", false, nil }

// Deps do módulo.
type Deps struct {
	Dynamo   *dynamo.Cliente
	Relogio  relogio.Relogio
	Licencas Licencas
	Usuarios Usuarios
	// Base é a base pública de empresas; nil = a da Config (Minha Receita ou a de exemplo).
	Base BaseDeEmpresas
	// Auditoria é a trilha de auditoria (internal/auditoria/api); nil = Desligada.
	Auditoria auditoriaapi.Trilha
	// Limites conta os leads adicionados por empresa (a base pública tem um teto por minuto somado de todas as
	// empresas: sem isto, uma só gastaria tudo). nil = sem limite (testes).
	Limites *limite.Limites
}

// Config do módulo (modul.leads do Java).
type Config struct {
	// Fonte: "minha-receita" (padrão) ou "exemplo" (empresas fictícias, sem rede), o MODUL_LEADS_FONTE.
	Fonte string
	// URLDaFonte é a instância do Minha Receita (padrão https://minhareceita.org), o MODUL_LEADS_FONTE_URL.
	URLDaFonte string
	// ChamadasPorMinuto é o teto NOSSO de chamadas à fonte, somando todas as empresas (padrão 30).
	ChamadasPorMinuto int
	// BuscasPorDia é a cota diária de buscas de cada empresa (padrão 300), o MODUL_LEADS_COTA_DIARIA.
	BuscasPorDia int
	// EmpresasPorPagina da busca (padrão 20).
	EmpresasPorPagina int
}

// Modulo Gestão de Clientes.
type Modulo struct {
	c        *dynamo.Cliente
	tabela   string
	relogio  relogio.Relogio
	licencas Licencas
	usuarios Usuarios
	base     BaseDeEmpresas
	trilha   auditoriaapi.Trilha
	limites  *limite.Limites
	cfg      Config
}

// Novo cria o módulo.
func Novo(d Deps, cfg Config) *Modulo {
	if cfg.BuscasPorDia <= 0 {
		cfg.BuscasPorDia = 300
	}
	if cfg.EmpresasPorPagina <= 0 {
		cfg.EmpresasPorPagina = 20
	}
	if d.Licencas == nil {
		d.Licencas = LiberaTudo{}
	}
	if d.Usuarios == nil {
		d.Usuarios = SemUsuarios{}
	}
	if d.Auditoria == nil {
		d.Auditoria = auditoriaapi.Desligada{}
	}
	if d.Base == nil {
		if cfg.Fonte == "exemplo" {
			d.Base = BaseDeExemplo{}
		} else {
			d.Base = NovaMinhaReceita(cfg.URLDaFonte, cfg.ChamadasPorMinuto, d.Relogio)
		}
	}
	m := &Modulo{licencas: d.Licencas, usuarios: d.Usuarios, base: d.Base, trilha: d.Auditoria, limites: d.Limites, relogio: d.Relogio, cfg: cfg, c: d.Dynamo}
	if d.Dynamo != nil {
		m.tabela = d.Dynamo.Tabela(Tabela.Nome)
	}
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

const raiz = "/rastreador-clientes"

// Rotas do módulo. GET exige LEADS_VISUALIZAR e o resto _EDITAR (a regra padrão do Java); toda rota exige empresa e
// licença do módulo.
func (m *Modulo) Rotas(rt *web.Roteador) {
	r := func(metodo, caminho string, h web.Handler) {
		acesso := AcessoEditar
		if metodo == http.MethodGet {
			acesso = AcessoVisualizar
		}
		rt.Handle(metodo+" "+raiz+caminho, auth.ExigirAcesso(acesso)(auth.ExigirEmpresa(m.licenciado(h))))
	}
	r("GET", "/busca", m.buscarEmpresas)
	r("GET", "/catalogo/cnaes", m.cnaes)
	r("GET", "/catalogo/municipios", m.municipios)
	r("GET", "/funil", m.funil)

	r("GET", "/empresas", m.listar)
	r("POST", "/empresas", m.adicionar)
	r("GET", "/empresas/para-contatar", m.paraContatar)
	r("GET", "/empresas/exportar", m.exportar)
	r("GET", "/empresas/{id}", m.buscar)
	r("PUT", "/empresas/{id}", m.acompanhar)
	r("DELETE", "/empresas/{id}", m.excluir)

	r("GET", "/empresas/{id}/interacoes", m.listarInteracoes)
	r("POST", "/empresas/{id}/interacoes", m.registrarInteracao)
	r("DELETE", "/empresas/{id}/interacoes/{interacaoId}", m.excluirInteracao)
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

// usuarioDaRequisicao é o id do usuário do token.
func usuarioDaRequisicao(r *http.Request) string {
	u, _ := auth.UsuarioDoContexto(r.Context())
	return u.ID.String()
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

// transacao junta as gravações de uma operação (tudo ou nada). Os registros da trilha de auditoria vão separados e
// entram no fim, depois das gravações do módulo.
type transacao struct {
	tabela    string
	itens     []types.TransactWriteItem
	auditoria []types.TransactWriteItem
}

func (m *Modulo) novaTransacao() *transacao { return &transacao{tabela: m.tabela} }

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
	itens := append(append(make([]types.TransactWriteItem, 0, len(t.itens)+len(t.auditoria)), t.itens...), t.auditoria...)
	_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	return err
}

const (
	naoExiste = "attribute_not_exists(PK)"
	existe    = "attribute_exists(PK)"
)

// versaoIgual é a condição do controle otimista: o item ainda está na versão lida.
func versaoIgual(v int64) (string, map[string]types.AttributeValue) {
	return "versao = :versaoLida", map[string]types.AttributeValue{":versaoLida": n(v)}
}
