// Package financeiro é o módulo Financeiro (no Java: gestaofinanceira): contas (avulsas, parceladas e
// recorrentes), categorias, fornecedores e clientes, centros de custo e orçamento,
// comprovantes, relatórios e o aviso por e-mail das contas a vencer.
//
// Modelagem (docs/MODELAGEM.md), tudo na partição da empresa (PK = EMPRESA#<id>):
//
//	SK = CONTA#<vencimento>#<id>        conta (copia o nome da categoria, do centro de custo e do fornecedor ou cliente)
//	SK = CONTAID#<id>                   aponta o vencimento da conta (o front só manda o id)
//	SK = PARCELAMENTO#<id>              os ids das parcelas, em ordem
//	SK = RECORRENTE#<id>                regra de conta recorrente
//	SK = OCORRENCIA#<data>#<regra>      a ocorrência da regra que já virou conta (lançada ou dispensada)
//	SK = CATEGORIA#<id>, CATNOME#<nome minúsculo>          categoria e o nome único
//	SK = FORNECEDORCLIENTE#<id>, FORNECEDORCLIENTENOME#<nome minúsculo>
//	SK = CENTRO#<id>, CENTRONOME#<nome minúsculo>, ORCAMENTO#<id do centro de custo>
//	SK = RESUMO#CENTRO#<id>, RESUMO#CENTRO#<id>#CAT#<categoria>, RESUMO#FORNECEDORCLIENTE#<id>   totais (ADD na transação)
//	SK = ANEXO#<conta>#<id>             metadados do comprovante (o arquivo fica no S3)
//	SK = AVISO#<usuário>                a escolha do aviso por e-mail
//	SK = SEQ#CONTA                      o último número de conta da empresa
//	SK = REGRAEXTRATO#<id>              regra de conciliação por palavra do extrato
//	SK = FILTROS#<usuário>              os filtros salvos da pessoa na tela Contas ("Meus filtros")
//	SK = ETIQUETAS                      as etiquetas já usadas nas contas (conjunto, ADD na transação; só sugestão)
//	SK = CONTABANCARIA#<id>, CONTABANCARIANOME#<nome>, RESUMO#CONTABANCARIA#<id>, TRANSF#<id>   caixa e bancos
//
// Índices: GSI1 por centro de custo, GSI2 por fornecedor ou cliente, GSI3 pendentes por vencimento (esparso), GSI4 por
// categoria e GSI5 das rotinas (empresas com resumos e avisos ligados; chave global).
package financeiro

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
)

// Codigo do módulo (licença e acessos).
const Codigo = "FINANCEIRO"

// Acessos do recurso FINANCEIRO.
const (
	AcessoVisualizar = Codigo + "_VISUALIZAR"
	AcessoEditar     = Codigo + "_EDITAR"
)

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "financeiro", Indices: 5}

// pastaDosArquivos é a pasta do módulo no serviço de arquivos (a mesma do Java).
const pastaDosArquivos = "gestaofinanceira"

// Licencas diz se a empresa tem licença vigente do módulo. O main liga um adaptador de internal/licencas/api (módulo
// ligado e licença vigente); sem ele, LiberaTudo.
type Licencas interface {
	Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
}

// LiberaTudo é a licença que sempre vale (até o módulo de licenças existir).
type LiberaTudo struct{}

// Vigente sempre libera.
func (LiberaTudo) Vigente(context.Context, tenant.EmpresaID, string) (bool, error) { return true, nil }

// Destinatario é o que o aviso por e-mail precisa saber de um usuário (dono: módulo plataforma).
type Destinatario struct {
	Email     string
	Ativo     bool
	EmpresaID string
	Acessos   []string
}

// Usuarios busca o destinatário de um aviso: o usuário visto na empresa (os acessos de lá; quem não é membro dela
// volta com a empresa de origem). Até o módulo plataforma expor a busca no pacote api dele, o main liga SemUsuarios
// (nenhum aviso sai).
type Usuarios interface {
	Buscar(ctx context.Context, e tenant.EmpresaID, usuarioID string) (Destinatario, bool, error)
}

// SemUsuarios não conhece ninguém.
type SemUsuarios struct{}

// Buscar nunca acha.
func (SemUsuarios) Buscar(context.Context, tenant.EmpresaID, string) (Destinatario, bool, error) {
	return Destinatario{}, false, nil
}

// Correio manda um e-mail (HTML).
type Correio interface {
	Enviar(ctx context.Context, para, assunto, html string) error
}

// CorreioComAnexos é o correio que também manda anexos (o CSV dos relatórios por e-mail). Opcional: sem ele, o
// relatório vai só no corpo.
type CorreioComAnexos interface {
	EnviarComAnexos(ctx context.Context, para, assunto, html string, anexos []AnexoDoEmail) error
}

// AnexoDoEmail é um arquivo anexo a um e-mail.
type AnexoDoEmail struct {
	Nome     string
	Tipo     string
	Conteudo []byte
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
	Correio  Correio
	// Empresas dá os dados da empresa para o recibo; nil = SemEmpresas.
	Empresas Empresas
	// Auditoria grava a trilha de auditoria na transação de cada mudança; nil = auditoriaapi.Desligada.
	Auditoria auditoriaapi.Trilha
}

// Config do módulo.
type Config struct {
	// URLDoApp é o endereço do front, para o link do e-mail de aviso.
	URLDoApp string
}

// Modulo Financeiro.
type Modulo struct {
	c        *dynamo.Cliente
	tabela   string
	relogio  relogio.Relogio
	fila     *fila.Fila
	travas   *trava.Travas
	arquivos arquivos.Arquivos
	licencas Licencas
	usuarios Usuarios
	correio  Correio
	empresas Empresas
	trilha   auditoriaapi.Trilha
	cfg      Config
}

// Novo cria o módulo e registra na fila os tratadores dele.
func Novo(d Deps, cfg Config) *Modulo {
	if d.Licencas == nil {
		d.Licencas = LiberaTudo{}
	}
	if d.Auditoria == nil {
		d.Auditoria = auditoriaapi.Desligada{}
	}
	if d.Usuarios == nil {
		d.Usuarios = SemUsuarios{}
	}
	if d.Empresas == nil {
		d.Empresas = SemEmpresas{}
	}
	m := &Modulo{
		c: d.Dynamo, tabela: d.Dynamo.Tabela(Tabela.Nome), relogio: d.Relogio, fila: d.Fila, travas: d.Travas,
		arquivos: d.Arquivos, licencas: d.Licencas, usuarios: d.Usuarios, correio: d.Correio, empresas: d.Empresas,
		trilha: d.Auditoria,
		cfg:    cfg,
	}
	if d.Fila != nil {
		m.registrarTratadores(d.Fila)
	}
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

const raiz = "/financeiro"

// Rotas do módulo. GET exige FINANCEIRO_VISUALIZAR e o resto _EDITAR (a regra padrão do Java), salvo o
// PUT /avisos/meu e os relatórios por e-mail, que são escolha de cada pessoa sobre ela mesma (_VISUALIZAR). Toda rota exige empresa e licença.
func (m *Modulo) Rotas(rt *web.Roteador) {
	r := func(metodo, caminho string, h web.Handler) {
		acesso := AcessoEditar
		if metodo == http.MethodGet {
			acesso = AcessoVisualizar
		}
		m.registrar(rt, metodo+" "+raiz+caminho, acesso, h)
	}
	r("GET", "/categorias", m.listarCategorias)
	r("POST", "/categorias", m.criarCategoria)
	r("PUT", "/categorias/{id}", m.editarCategoria)
	r("DELETE", "/categorias/{id}", m.excluirCategoria)

	r("GET", "/fornecedores-e-clientes", m.listarFornecedoresOuClientes)
	r("POST", "/fornecedores-e-clientes", m.criarFornecedorOuCliente)
	r("GET", "/fornecedores-e-clientes/pagamentos-a-funcionarios", m.pagamentosAFuncionarios)
	r("GET", "/regua-de-cobranca", m.consultarRegua)
	r("PUT", "/regua-de-cobranca", m.definirRegua)
	r("GET", "/contas/{id}/cobranca", m.cobrancaDaConta)
	r("PUT", "/contas/{id}/cobranca", m.definirCobrancaDaConta)
	r("GET", "/fornecedores-e-clientes/{id}", m.buscarFornecedorOuCliente)
	r("PUT", "/fornecedores-e-clientes/{id}", m.editarFornecedorOuCliente)
	r("DELETE", "/fornecedores-e-clientes/{id}", m.excluirFornecedorOuCliente)

	r("GET", "/centros-de-custo", m.listarCentrosDeCusto)
	r("POST", "/centros-de-custo", m.criarCentroDeCusto)
	r("GET", "/centros-de-custo/{id}", m.buscarCentroDeCusto)
	r("PUT", "/centros-de-custo/{id}", m.editarCentroDeCusto)
	r("DELETE", "/centros-de-custo/{id}", m.excluirCentroDeCusto)
	r("GET", "/centros-de-custo/{id}/resumo", m.resumoDoCentroDeCusto)
	r("GET", "/centros-de-custo/{id}/orcamento", m.orcamentoDoCentroDeCusto)
	r("PUT", "/centros-de-custo/{id}/orcamento", m.definirOrcamento)

	r("POST", "/contas", m.registrarConta)
	r("GET", "/contas", m.listarContas)
	r("GET", "/contas/exportar", m.exportarContas)
	r("GET", "/contas/etiquetas", m.listarEtiquetas)
	r("GET", "/contas/fluxo-de-caixa", m.fluxoDeCaixa)
	r("GET", "/contas/por-categoria", m.porCategoria)
	r("GET", "/contas/quem-me-deve", m.quemMeDeve)
	r("GET", "/contas/dre", m.dre)
	r("GET", "/contas/{id}/recibo", m.reciboDaConta)
	r("POST", "/contas/parcelado", m.registrarParcelamento)
	r("POST", "/contas/lote/pagar", m.pagarEmLote)
	r("POST", "/contas/lote/cancelar", m.cancelarEmLote)
	r("GET", "/contas/filtros-salvos", m.listarFiltrosSalvos)
	m.registrar(rt, "PUT "+raiz+"/contas/filtros-salvos", AcessoVisualizar, m.definirFiltrosSalvos)
	r("POST", "/contas/parcelamentos/{parcelamentoId}/cancelar", m.cancelarParcelamento)
	r("PUT", "/contas/{id}", m.editarConta)
	r("POST", "/contas/{id}/pagar", m.pagarConta)
	r("POST", "/contas/{id}/estornar", m.estornarConta)
	r("POST", "/contas/{id}/cancelar", m.cancelarConta)

	r("POST", "/contas-recorrentes", m.registrarRecorrente)
	r("POST", "/contas-recorrentes/{id}/cancelar", m.cancelarRecorrente)
	r("POST", "/contas-recorrentes/{id}/dispensar", m.dispensarOcorrencia)

	r("GET", "/contas/{contaId}/comprovantes", m.listarComprovantes)
	r("POST", "/contas/{contaId}/comprovantes", m.anexarComprovante)
	r("GET", "/contas/{contaId}/comprovantes/{anexoId}", m.baixarComprovante)
	r("DELETE", "/contas/{contaId}/comprovantes/{anexoId}", m.excluirComprovante)

	r("GET", "/contas-bancarias", m.listarContasBancarias)
	r("POST", "/contas-bancarias", m.criarContaBancaria)
	r("GET", "/contas-bancarias/{id}", m.buscarContaBancaria)
	r("PUT", "/contas-bancarias/{id}", m.editarContaBancaria)
	r("DELETE", "/contas-bancarias/{id}", m.excluirContaBancaria)
	r("GET", "/extrato/a-conciliar", m.aConciliar)
	r("POST", "/contas-bancarias/{id}/extrato", m.importarExtrato)
	r("GET", "/contas-bancarias/{id}/extrato", m.listarExtrato)
	r("POST", "/contas-bancarias/{id}/extrato/{linhaId}/conciliar", m.conciliarLinha)
	r("POST", "/contas-bancarias/{id}/extrato/{linhaId}/ligar", m.ligarLinha)
	r("POST", "/contas-bancarias/{id}/extrato/{linhaId}/lancar", m.lancarLinha)
	r("POST", "/contas-bancarias/{id}/extrato/{linhaId}/ignorar", m.ignorarLinha)
	r("POST", "/contas-bancarias/{id}/extrato/{linhaId}/desfazer", m.desfazerIgnorar)
	r("GET", "/extrato/regras", m.listarRegrasDoExtrato)
	r("POST", "/extrato/regras", m.criarRegraDoExtrato)
	r("PUT", "/extrato/regras/{regraId}", m.editarRegraDoExtrato)
	r("DELETE", "/extrato/regras/{regraId}", m.excluirRegraDoExtrato)
	r("POST", "/cartoes/{id}/compras", m.registrarCompra)
	r("POST", "/cartoes/{id}/compras/{contaId}/cancelar", m.cancelarCompra)
	r("GET", "/cartoes/{id}/faturas", m.listarFaturas)
	r("GET", "/cartoes/{id}/faturas/{mes}", m.buscarFatura)
	r("GET", "/transferencias", m.listarTransferencias)
	r("POST", "/transferencias", m.registrarTransferencia)
	r("DELETE", "/transferencias/{id}", m.excluirTransferencia)

	r("GET", "/relatorios-por-email", m.consultarRelatorios)
	m.registrar(rt, "PUT "+raiz+"/relatorios-por-email", AcessoVisualizar, m.definirRelatorios)
	m.registrar(rt, "POST "+raiz+"/relatorios-por-email/enviar-agora", AcessoVisualizar, m.enviarRelatoriosAgora)
	r("GET", "/avisos/meu", m.consultarMeuAviso)
	m.registrar(rt, "PUT "+raiz+"/avisos/meu", AcessoVisualizar, m.definirMeuAviso)
}

// registrar põe a rota atrás do acesso, da empresa do token e da licença do módulo.
func (m *Modulo) registrar(rt *web.Roteador, padrao, acesso string, h web.Handler) {
	rt.Handle(padrao, auth.ExigirAcesso(acesso)(auth.ExigirEmpresa(m.licenciado(h))))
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

// consultar lê todas as páginas de uma Query (o cursor é o LastEvaluatedKey).
func (m *Modulo) consultar(ctx context.Context, in *dynamodb.QueryInput) ([]map[string]types.AttributeValue, error) {
	in.TableName = aws.String(m.tabela)
	var itens []map[string]types.AttributeValue
	for {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		itens = append(itens, out.Items...)
		if len(out.LastEvaluatedKey) == 0 || (in.Limit != nil && len(itens) >= int(*in.Limit)) {
			return itens, nil
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
}

// doTipo lê os itens da partição da empresa cuja SK começa com o prefixo.
func (m *Modulo) doTipo(ctx context.Context, e tenant.EmpresaID, prefixo string) ([]map[string]types.AttributeValue, error) {
	return m.consultar(ctx, &dynamodb.QueryInput{
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :p)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":p": s(prefixo),
		},
		ConsistentRead: aws.Bool(true),
	})
}

// doIndice lê os itens de um GSI pela chave de partição, com a SK opcionalmente começando por um prefixo.
func (m *Modulo) doIndice(ctx context.Context, indice int, pk, prefixo string, limite int32) ([]map[string]types.AttributeValue, error) {
	nome, pkAttr, skAttr := dynamo.Indice(indice)
	in := &dynamodb.QueryInput{
		IndexName:                 aws.String(nome),
		KeyConditionExpression:    aws.String(pkAttr + " = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(pk)},
	}
	if prefixo != "" {
		in.KeyConditionExpression = aws.String(pkAttr + " = :pk AND begins_with(" + skAttr + ", :p)")
		in.ExpressionAttributeValues[":p"] = s(prefixo)
	}
	if limite > 0 {
		in.Limit = aws.Int32(limite)
	}
	return m.consultar(ctx, in)
}

// transacao junta as gravações de uma operação (tudo ou nada).
type transacao struct {
	tabela string
	itens  []types.TransactWriteItem
	// resumos somam as mudanças de todas as contas da transação: um item de resumo só pode aparecer uma vez
	// nela (parcelas do mesmo centro de custo ou fornecedor ou cliente), então o ADD sai junto, no executar.
	resumos deltas
	// etiquetas usadas nas contas da transação, somadas ao conjunto da empresa no executar (complementos.go).
	etiquetas map[string]bool
	empresa   tenant.EmpresaID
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

func (t *transacao) atualizar(chave map[string]types.AttributeValue, expressao, condicao string,
	nomes map[string]string, valores map[string]types.AttributeValue) {
	u := &types.Update{TableName: aws.String(t.tabela), Key: chave, UpdateExpression: aws.String(expressao)}
	if condicao != "" {
		u.ConditionExpression = aws.String(condicao)
	}
	if len(nomes) > 0 {
		u.ExpressionAttributeNames = nomes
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

func (t *transacao) mensagem(f *fila.Fila, tipo string, dados any) error {
	if f == nil {
		return nil
	}
	item, err := f.ItemDaTransacao(tipo, dados)
	if err != nil {
		return err
	}
	t.itens = append(t.itens, item)
	return nil
}

func (m *Modulo) executar(ctx context.Context, t *transacao) error {
	if len(t.resumos) > 0 {
		t.resumos.aplicar(m, t.empresa, t)
		t.resumos = nil
	}
	t.aplicarEtiquetas(m)
	if len(t.itens) == 0 {
		return nil
	}
	_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: t.itens})
	return err
}

// versaoIgual é a condição do controle otimista: o item ainda está na versão lida.
func versaoIgual(v int64) (string, map[string]types.AttributeValue) {
	return "versao = :versaoLida", map[string]types.AttributeValue{":versaoLida": n(v)}
}

const naoExiste = "attribute_not_exists(PK)"

// conferir põe na transação uma condição sobre um item que ela não grava (ex.: o centro de custo ainda existe).
func (t *transacao) conferir(chave map[string]types.AttributeValue, condicao string) {
	t.itens = append(t.itens, types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
		TableName: aws.String(t.tabela), Key: chave, ConditionExpression: aws.String(condicao),
	}})
}

func (t *transacao) excluirComValores(chave map[string]types.AttributeValue, condicao string, valores map[string]types.AttributeValue) {
	t.itens = append(t.itens, types.TransactWriteItem{Delete: &types.Delete{
		TableName: aws.String(t.tabela), Key: chave, ConditionExpression: aws.String(condicao),
		ExpressionAttributeValues: valores,
	}})
}
