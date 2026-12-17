// Package contratos é o módulo Contratos (no Java: contratos): contratos da empresa com clientes, fornecedores e
// parceiros — vigência, renovação (à mão e automática), encerramento, reajuste anual com a sugestão do índice acumulado
// (série do Banco Central), aditivos e o histórico, PDFs anexados, a ligação com o Financeiro (centro de custo e
// contas das parcelas) e a rotina diária dos avisos de vencimento e de reajuste por e-mail.
//
// Modelagem (docs/MODELAGEM.md), tudo na partição da empresa (PK = EMPRESA#<id>):
//
//	SK = CONTRATO#<id>                                contrato (a parte vai dentro do item)
//	SK = ALTERACAO#<contrato>#<criadoEm>#<id>         histórico (aditivo, reajuste, renovação), em ordem de registro
//	SK = ANEXO#<contrato>#<id>                        metadados do PDF (o arquivo fica no S3, pasta "contratos")
//	SK = ANEXOS#<contrato>                            quantos anexos o contrato tem (o limite de 20 sem ler a lista)
//	SK = SEQ#CONTRATO                                 o último número de contrato da empresa
//	SK = MEDICAO#<contrato>#<id>                      medição (boletim) do contrato que cobra por medição
//	SK = MEDICOES#<contrato>                          resumo das medições do contrato (número, rascunhos, aprovado)
//
// Índice GSI1 (esparso, chave global): os contratos abertos que a rotina diária olha (com data de fim, ou com valor
// e índice de reajuste), GSI1PK = CONTRATOS#ROTINA e GSI1SK = <empresa>#<contrato>.
package contratos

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
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/trava"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// Codigo do módulo (licença e acessos).
const Codigo = "CONTRATOS"

// ModuloFinanceiro é o código do Financeiro: centro de custo e contas do contrato exigem a licença dele.
const ModuloFinanceiro = "FINANCEIRO"

// Acessos do recurso CONTRATOS.
const (
	AcessoVisualizar = Codigo + "_VISUALIZAR"
	AcessoEditar     = Codigo + "_EDITAR"
)

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "contratos", Indices: 1}

// pastaDosArquivos é a pasta do módulo no serviço de arquivos (a mesma do Java).
const pastaDosArquivos = "contratos"

// Licencas diz se a empresa tem licença vigente de um módulo (CONTRATOS nas rotas e na rotina; FINANCEIRO
// para centro de custo e contas). O main liga um adaptador de internal/licencas/api; sem ele, LiberaTudo.
type Licencas interface {
	Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
}

// LiberaTudo é a licença que sempre vale.
type LiberaTudo struct{}

// Vigente sempre libera.
func (LiberaTudo) Vigente(context.Context, tenant.EmpresaID, string) (bool, error) { return true, nil }

// Usuarios é o que o módulo precisa saber dos usuários (dono: módulo plataforma).
type Usuarios interface {
	// Nome do usuário (o autor de uma alteração no histórico); falso = não achou.
	Nome(ctx context.Context, usuarioID string) (string, bool, error)
	// EmailsAtivosComAcesso são os e-mails dos usuários ativos da empresa com o acesso, em ordem de e-mail (os
	// destinatários dos avisos).
	EmailsAtivosComAcesso(ctx context.Context, empresa tenant.EmpresaID, acesso string) ([]string, error)
}

// SemUsuarios não conhece ninguém (sem nome no histórico, aviso só para o e-mail extra do contrato).
type SemUsuarios struct{}

// Nome nunca acha.
func (SemUsuarios) Nome(context.Context, string) (string, bool, error) { return "", false, nil }

// EmailsAtivosComAcesso não tem ninguém.
func (SemUsuarios) EmailsAtivosComAcesso(context.Context, tenant.EmpresaID, string) ([]string, error) {
	return nil, nil
}

// Deps do módulo.
type Deps struct {
	Dynamo   *dynamo.Cliente
	Relogio  relogio.Relogio
	Fila     *fila.Fila
	Travas   *trava.Travas
	Arquivos arquivos.Arquivos
	Licencas Licencas
	Usuarios Usuarios
	// Financeiro é a porta do Financeiro (internal/financeiro/api).
	Financeiro financeiroapi.Financeiro
	// Medicoes é a porta das contas das medições; nil = a do Financeiro, se ele a implementa.
	Medicoes financeiroapi.ContasDasMedicoes
	// Empresas dá os dados da empresa do boletim de medição; nil = o boletim sai sem eles.
	Empresas Empresas
	// Indices é a série dos índices de reajuste; nil = a do Banco Central da Config.
	Indices SerieDeIndices
	// Auditoria é a trilha de auditoria (internal/auditoria/api); nil = Desligada.
	Auditoria auditoriaapi.Trilha
}

// Config do módulo.
type Config struct {
	// URLDoApp é o endereço do front, para o link dos e-mails de aviso.
	URLDoApp string
	// FonteDosIndices: "banco-central" (padrão) ou "exemplo" (série fixa, para demonstração), como
	// modul.contratos.indices.fonte do Java.
	FonteDosIndices string
	// URLDosIndices é a base da API de séries do Banco Central (padrão https://api.bcb.gov.br/dados/serie).
	URLDosIndices string
}

// Modulo Contratos.
type Modulo struct {
	c          *dynamo.Cliente
	tabela     string
	relogio    relogio.Relogio
	fila       *fila.Fila
	travas     *trava.Travas
	arquivos   arquivos.Arquivos
	licencas   Licencas
	usuarios   Usuarios
	financeiro financeiroapi.Financeiro
	medicoes   financeiroapi.ContasDasMedicoes
	empresas   Empresas
	indices    SerieDeIndices
	trilha     auditoriaapi.Trilha
	cfg        Config
	// locais serializa as contas dentro desta cópia da API: a trava do Dynamo é por cópia (o dono é a cópia),
	// então duas requisições na mesma cópia passariam juntas por ela.
	locais travasLocais
}

// Novo cria o módulo.
func Novo(d Deps, cfg Config) *Modulo {
	if d.Licencas == nil {
		d.Licencas = LiberaTudo{}
	}
	if d.Usuarios == nil {
		d.Usuarios = SemUsuarios{}
	}
	if d.Indices == nil {
		d.Indices = NovaSerie(cfg, d.Relogio)
	}
	if d.Auditoria == nil {
		d.Auditoria = auditoriaapi.Desligada{}
	}
	if d.Medicoes == nil {
		d.Medicoes, _ = d.Financeiro.(financeiroapi.ContasDasMedicoes)
	}
	return &Modulo{
		c: d.Dynamo, tabela: d.Dynamo.Tabela(Tabela.Nome), relogio: d.Relogio, fila: d.Fila, travas: d.Travas,
		arquivos: d.Arquivos, licencas: d.Licencas, usuarios: d.Usuarios, financeiro: d.Financeiro,
		medicoes: d.Medicoes, empresas: d.Empresas, indices: d.Indices, trilha: d.Auditoria, cfg: cfg,
	}
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

const raiz = "/contratos"

// Rotas do módulo. GET exige CONTRATOS_VISUALIZAR e o resto _EDITAR (a regra padrão do Java); toda rota exige empresa
// e licença do módulo.
func (m *Modulo) Rotas(rt *web.Roteador) {
	r := func(metodo, caminho string, h web.Handler) {
		acesso := AcessoEditar
		if metodo == http.MethodGet {
			acesso = AcessoVisualizar
		}
		rt.Handle(metodo+" "+raiz+caminho, auth.ExigirAcesso(acesso)(auth.ExigirEmpresa(m.licenciado(h))))
	}
	r("GET", "", m.listar)
	r("GET", "/visao-geral", m.visaoGeral)
	r("POST", "", m.criar)
	r("GET", "/{id}", m.buscar)
	r("PUT", "/{id}", m.editar)
	r("DELETE", "/{id}", m.excluir)
	r("POST", "/{id}/encerrar", m.encerrar)
	r("POST", "/{id}/renovar", m.renovar)

	r("GET", "/{contratoId}/reajuste", m.sugestao)
	r("POST", "/{contratoId}/reajustes", m.reajustar)
	r("POST", "/{contratoId}/aditivos", m.aditivo)
	r("GET", "/{contratoId}/alteracoes", m.alteracoes)

	r("GET", "/{contratoId}/anexos", m.listarAnexos)
	r("POST", "/{contratoId}/anexos", m.anexar)
	r("GET", "/{contratoId}/anexos/{anexoId}", m.baixarAnexo)
	r("DELETE", "/{contratoId}/anexos/{anexoId}", m.excluirAnexo)

	r("GET", "/{contratoId}/contas", m.contas)
	r("GET", "/{contratoId}/contas/sugestao", m.sugerirParcelas)
	r("POST", "/{contratoId}/contas", m.lancar)

	r("GET", "/{contratoId}/medicoes", m.listarMedicoes)
	r("POST", "/{contratoId}/medicoes", m.criarMedicao)
	r("GET", "/{contratoId}/medicoes/{medicaoId}", m.buscarMedicao)
	r("PUT", "/{contratoId}/medicoes/{medicaoId}", m.editarMedicao)
	r("DELETE", "/{contratoId}/medicoes/{medicaoId}", m.excluirMedicao)
	r("POST", "/{contratoId}/medicoes/{medicaoId}/aprovar", m.aprovarMedicao)
	r("POST", "/{contratoId}/medicoes/{medicaoId}/cancelar", m.cancelarMedicao)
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

// temFinanceiro diz se a empresa tem o Financeiro (e se o main ligou a porta dela).
func (m *Modulo) temFinanceiro(ctx context.Context, e tenant.EmpresaID) (bool, error) {
	if m.financeiro == nil {
		return false, nil
	}
	return m.licencas.Vigente(ctx, e, ModuloFinanceiro)
}

// exigirFinanceiro é o FinanceiroDoContrato.exigirModulo do Java.
func (m *Modulo) exigirFinanceiro(ctx context.Context, e tenant.EmpresaID) error {
	ok, err := m.temFinanceiro(ctx, e)
	if err != nil {
		return err
	}
	if !ok {
		return regra("FINANCEIRO_INDISPONIVEL", "Ligar o contrato a centros de custo e contas exige o módulo Financeiro.")
	}
	return nil
}

// centroDeCustoConferido é o FinanceiroDoContrato.centroDeCustoConferido do Java: vazia = sem centro de custo (nada a
// conferir); senão exige a Financeiro e o centro de custo da empresa.
func (m *Modulo) centroDeCustoConferido(ctx context.Context, e tenant.EmpresaID, centroDeCusto string) (string, error) {
	if centroDeCusto == "" {
		return "", nil
	}
	if err := m.exigirFinanceiro(ctx, e); err != nil {
		return "", err
	}
	_, ok, err := m.financeiro.NomeDoCentroDeCusto(ctx, e, centroDeCusto)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", naoEncontrado("CENTRO_DE_CUSTO_NAO_ENCONTRADO", "Centro de custo não encontrado: "+centroDeCusto)
	}
	return centroDeCusto, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Acesso ao DynamoDB

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

func (m *Modulo) chave(e tenant.EmpresaID, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.DaEmpresa(e)), dynamo.SK: s(sk)}
}

// item monta o item gravado: o valor, a chave e os atributos extras (índices).
func (m *Modulo) item(e tenant.EmpresaID, sk string, v any, extras map[string]string) (map[string]types.AttributeValue, error) {
	av, err := attributevalue.MarshalMap(v)
	if err != nil {
		return nil, err
	}
	for k, val := range m.chave(e, sk) {
		av[k] = val
	}
	for k, val := range extras {
		if val != "" {
			av[k] = s(val)
		}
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

// consultar lê todas as páginas de uma Query.
func (m *Modulo) consultar(ctx context.Context, in *dynamodb.QueryInput) ([]map[string]types.AttributeValue, error) {
	in.TableName = aws.String(m.tabela)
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

// doTipo lê os itens da partição da empresa cuja SK começa com o prefixo (de trás para a frente com reverso).
func (m *Modulo) doTipo(ctx context.Context, e tenant.EmpresaID, prefixo string, reverso bool) ([]map[string]types.AttributeValue, error) {
	return m.consultar(ctx, &dynamodb.QueryInput{
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :p)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":p": s(prefixo),
		},
		ConsistentRead:   aws.Bool(true),
		ScanIndexForward: aws.Bool(!reverso),
	})
}

// transacao junta as gravações de uma operação (tudo ou nada). Os registros da trilha de auditoria vão separados e
// entram no fim, depois das gravações do módulo.
type transacao struct {
	tabela    string
	itens     []types.TransactWriteItem
	auditoria []types.TransactWriteItem
}

// tamanho é quantos itens a transação já tem (o limite do DynamoDB é itensPorTransacao).
func (t *transacao) tamanho() int { return len(t.itens) + len(t.auditoria) }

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

func (t *transacao) atualizar(chave map[string]types.AttributeValue, expressao, condicao string,
	valores map[string]types.AttributeValue) {
	u := &types.Update{TableName: aws.String(t.tabela), Key: chave, UpdateExpression: aws.String(expressao)}
	if condicao != "" {
		u.ConditionExpression = aws.String(condicao)
	}
	if len(valores) > 0 {
		u.ExpressionAttributeValues = valores
	}
	t.itens = append(t.itens, types.TransactWriteItem{Update: u})
}

func (t *transacao) excluir(chave map[string]types.AttributeValue, condicao string) {
	d := &types.Delete{TableName: aws.String(t.tabela), Key: chave}
	if condicao != "" {
		d.ConditionExpression = aws.String(condicao)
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
	itens := append(append(make([]types.TransactWriteItem, 0, t.tamanho()), t.itens...), t.auditoria...)
	_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	return err
}

// versaoIgual é a condição do controle otimista: o item ainda está na versão lida.
func versaoIgual(v int64) (string, map[string]types.AttributeValue) {
	return "versao = :versaoLida", map[string]types.AttributeValue{":versaoLida": n(v)}
}

const (
	naoExiste  = "attribute_not_exists(PK)"
	existe     = "attribute_exists(PK)"
	tentativas = 5
)
