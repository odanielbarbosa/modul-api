// Package comunicacao é a conversa do ModulAI com quem usa o sistema: as **novidades** (o operador da plataforma
// cadastra no app de gestão; o sistema dos clientes mostra, ao entrar, as que a pessoa ainda não viu) e as
// **sugestões de melhoria** (a pessoa manda pelo "Sugerir melhoria"; o operador lê todas, de todas as empresas, muda a
// situação e anota).
//
// Modelagem (docs/MODELAGEM.md), na tabela comunicacao (GSI1):
//
//	NOVIDADE#<id>      / NOVIDADE                   a novidade (global); GSI1 = NOVIDADES / <publicadaEm>#<id>
//	EMPRESA#<e>        / NOVIDADES_VISTAS#<usuário> os ids das novidades que o usuário já viu (um conjunto, ADD)
//	EMPRESA#<e>        / SUGESTAO#<id>              a sugestão, na partição da empresa (sai com a exclusão da
//	                                                empresa); GSI1 = SUGESTOES / <criadoEm>#<id>, a lista do operador
//
// Novidades são poucas (algumas por mês): a lista lê o GSI inteiro. As vistas cabem num item por usuário (dezenas a
// centenas de ids na vida da conta). A lista de sugestões do operador lê o GSI (mais novas primeiro) e filtra situação
// e módulo aqui; a cópia do nome da empresa e da pessoa vai na sugestão (regra 3), lida da plataforma na gravação.
package comunicacao

import (
	"context"
	"net/http"
	"strconv"
	"time"
	_ "time/tzdata" // o fuso de São Paulo também na imagem sem tzdata

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "comunicacao", Indices: 1}

// Acessos das rotas do operador: a gestão do ModulAI (recurso GESTAO_DO_NEGOCIO do módulo OPERACAO), só para o
// operador da plataforma. As rotas do cliente pedem só um membro de empresa (sem acesso próprio).
const (
	AcessoGestaoVisualizar = "GESTAO_DO_NEGOCIO_VISUALIZAR"
	AcessoGestaoEditar     = "GESTAO_DO_NEGOCIO_EDITAR"
)

// Autor é o que a sugestão copia de quem a mandou (para o operador poder procurar a pessoa).
type Autor struct {
	Nome        string
	Login       string
	Email       string
	EmpresaNome string
}

// Pessoas é o que o módulo pergunta à plataforma (o main liga o adaptador).
type Pessoas interface {
	Autor(ctx context.Context, empresa tenant.EmpresaID, usuario string) (Autor, error)
}

// SemPessoas não acha ninguém (a sugestão vai sem os nomes).
type SemPessoas struct{}

// Autor vazio.
func (SemPessoas) Autor(context.Context, tenant.EmpresaID, string) (Autor, error) {
	return Autor{}, nil
}

// Deps do módulo.
type Deps struct {
	Dynamo  *dynamo.Cliente
	Relogio relogio.Relogio
	Pessoas Pessoas
}

// Modulo de comunicação (novidades e sugestões).
type Modulo struct {
	c       *dynamo.Cliente
	tabela  string
	relogio relogio.Relogio
	pessoas Pessoas
}

// Novo cria o módulo.
func Novo(d Deps) *Modulo {
	if d.Pessoas == nil {
		d.Pessoas = SemPessoas{}
	}
	m := &Modulo{c: d.Dynamo, relogio: d.Relogio, pessoas: d.Pessoas}
	if d.Dynamo != nil {
		m.tabela = d.Dynamo.Tabela(Tabela.Nome)
	}
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

// Rotas do módulo.
func (m *Modulo) Rotas(rt *web.Roteador) {
	membro := func(h web.Handler) http.Handler { return auth.ExigirEmpresa(h) }
	rt.Handle("GET /novidades", membro(m.novidadesDoCliente))
	rt.Handle("POST /novidades/vistas", membro(m.marcarVistas))
	rt.Handle("POST /sugestoes", membro(m.criarSugestao))

	ver, editar := doOperador(AcessoGestaoVisualizar), doOperador(AcessoGestaoEditar)
	rt.Handle("GET /operacao/novidades", ver(m.listarNovidades))
	rt.Handle("POST /operacao/novidades", editar(m.criarNovidade))
	rt.Handle("PUT /operacao/novidades/{id}", editar(m.editarNovidade))
	rt.Handle("DELETE /operacao/novidades/{id}", editar(m.excluirNovidade))
	rt.Handle("GET /operacao/sugestoes", ver(m.listarSugestoes))
	rt.Handle("PUT /operacao/empresas/{empresaId}/sugestoes/{id}", editar(m.alterarSugestao))
}

var errSoOperador = erros.Novo(erros.AcessoNegado, "COMUM.ACESSO_NEGADO",
	"Seu usuário não tem permissão para esta operação.")

// doOperador exige o acesso e o operador da plataforma (um membro de empresa com o acesso recebe 403).
func doOperador(acesso string) func(web.Handler) http.Handler {
	return func(h web.Handler) http.Handler {
		return auth.ExigirAcesso(acesso)(web.Handler(func(w http.ResponseWriter, r *http.Request) error {
			if u, _ := auth.UsuarioDoContexto(r.Context()); !u.Operador() {
				return errSoOperador
			}
			return h(w, r)
		}))
	}
}

// LimparEmpresa apaga um lote dos itens da empresa (sugestões e novidades vistas), na exclusão de empresa em etapas
// da plataforma; devolve quantos apagou (zero = acabou).
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	lote = min(max(lote, 1), 25)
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
	if _, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens}); err != nil {
		return 0, err
	}
	return len(out.Items), nil
}

// ---------------------------------------------------------------------------------------------------------------
// apoio

var fuso = func() *time.Location {
	l, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		return time.FixedZone("America/Sao_Paulo", -3*60*60)
	}
	return l
}()

func (m *Modulo) agora() time.Time { return m.relogio.Agora() }

// hoje em São Paulo, "AAAA-MM-DD".
func (m *Modulo) hoje() string { return m.agora().In(fuso).Format(time.DateOnly) }

func instante(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

// empresa da requisição (as rotas do cliente passam pelo ExigirEmpresa).
func empresa(r *http.Request) tenant.EmpresaID {
	e, _ := tenant.DoContexto(r.Context())
	return e
}

func usuario(r *http.Request) string {
	u, _ := auth.UsuarioDoContexto(r.Context())
	return u.ID.String()
}

func dadosInvalidos(mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "COMUNICACAO.DADOS_INVALIDOS", mensagem)
}

func naoEncontrado(codigo, mensagem string) error {
	return erros.Novo(erros.NaoEncontrado, "COMUNICACAO."+codigo, mensagem)
}

// idDoCaminho lê um UUID do caminho; inválido = não encontrado.
func idDoCaminho(r *http.Request, nome string) (string, bool) {
	id, err := uuid.Parse(r.PathValue(nome))
	if err != nil {
		return "", false
	}
	return id.String(), true
}

// consultarTudo lê todas as páginas de uma consulta.
func (m *Modulo) consultarTudo(ctx context.Context, in *dynamodb.QueryInput) ([]map[string]types.AttributeValue, error) {
	var itens []map[string]types.AttributeValue
	p := dynamodb.NewQueryPaginator(m.c.API, in)
	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		itens = append(itens, out.Items...)
	}
	return itens, nil
}
