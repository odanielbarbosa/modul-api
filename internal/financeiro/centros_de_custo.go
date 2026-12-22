package financeiro

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/google/uuid"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Situações e tipos de centro de custo (a "obra" do Java, que virou centro de custo).
const (
	EmAndamento = "EM_ANDAMENTO"
	Concluida   = "CONCLUIDA"
	Cancelada   = "CANCELADA"

	CentroObra       = "OBRA"
	CentroEscritorio = "ESCRITORIO"
	CentroVeiculo    = "VEICULO"
	CentroOutro      = "OUTRO"
)

// CentroDeCusto é um centro de custo da empresa. O nome é único sem diferenciar maiúsculas.
type CentroDeCusto struct {
	ID              string    `dynamodbav:"id"`
	Nome            string    `dynamodbav:"nome"`
	Cliente         string    `dynamodbav:"cliente,omitempty"`
	Endereco        string    `dynamodbav:"endereco,omitempty"`
	DataInicio      string    `dynamodbav:"dataInicio,omitempty"`
	DataFim         string    `dynamodbav:"dataFim,omitempty"`
	Situacao        string    `dynamodbav:"situacao"`
	ValorContratado *Dinheiro `dynamodbav:"valorContratado,omitempty"`
	Tipo            string    `dynamodbav:"tipo"`
	CriadoEm        int64     `dynamodbav:"criadoEm"`
	Versao          int64     `dynamodbav:"versao"`
}

func skCentroDeCusto(id string) string         { return "CENTRO#" + id }
func skNomeDoCentroDeCusto(nome string) string { return "CENTRONOME#" + chaveDeNome(nome) }
func skOrcamento(centroDeCusto string) string  { return "ORCAMENTO#" + centroDeCusto }

func pkPorCentroDeCusto(e tenant.EmpresaID, id string) string {
	return dynamo.DaEmpresa(e, "CENTRO", id)
}

func erroCentroDeCustoNaoEncontrado(id string) error {
	return naoEncontrado("CENTRO_DE_CUSTO_NAO_ENCONTRADO", "Centro de custo não encontrado: "+id)
}

func erroCentroDeCustoJaExiste(nome string) error {
	return conflito("CENTRO_DE_CUSTO_JA_EXISTE", "Já existe um centro de custo com o nome "+nome+".")
}

func situacaoDoCentroDeCusto(texto string) (string, error) {
	switch t := strings.ToUpper(strings.TrimSpace(texto)); t {
	case EmAndamento, Concluida, Cancelada:
		return t, nil
	}
	return "", dadosInvalidos("Situação do centro de custo inválida. Use EM_ANDAMENTO, CONCLUIDA ou CANCELADA.")
}

func tipoDeCentro(texto string) (string, error) {
	switch t := strings.ToUpper(strings.TrimSpace(texto)); t {
	case CentroObra, CentroEscritorio, CentroVeiculo, CentroOutro:
		return t, nil
	}
	return "", regra("TIPO_DE_CENTRO_INVALIDO", "Tipo de centro de custo inválido. Use OBRA, ESCRITORIO, VEICULO ou OUTRO.")
}

// pedidoDeCentroDeCusto junta o CriarCentroDeCustoCommand e o EditarCentroDeCustoCommand do Java.
type pedidoDeCentroDeCusto struct {
	Nome            string         `json:"nome" validate:"naovazio,max=150" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 150 caracteres"`
	Cliente         *string        `json:"cliente" validate:"omitempty,max=150" msg:"max:cliente deve ter no máximo 150 caracteres"`
	Endereco        *string        `json:"endereco" validate:"omitempty,max=300" msg:"max:endereço deve ter no máximo 300 caracteres"`
	DataInicio      Data           `json:"dataInicio"`
	DataFim         Data           `json:"dataFim"`
	Situacao        *string        `json:"situacao"`
	ValorContratado valorInformado `json:"valorContratado"`
	Versao          *int64         `json:"versao"`
	Tipo            *string        `json:"tipo"`
}

func (p *pedidoDeCentroDeCusto) camposManuais() []erros.CampoInvalido {
	return regrasDoValor{campo: "valorContratado", naoNegativo: true,
		msgSinal: "valor contratado não pode ser negativo"}.conferir(p.ValorContratado)
}

// dados é o DadosDoCentroDeCusto do Java: tipo ausente = padrao; situação ausente = a atual (ou EM_ANDAMENTO na
// criação).
func (p *pedidoDeCentroDeCusto) dados(o *CentroDeCusto, tipoPadrao string) error {
	tipo := tipoPadrao
	if p.Tipo != nil && strings.TrimSpace(*p.Tipo) != "" {
		var err error
		if tipo, err = tipoDeCentro(*p.Tipo); err != nil {
			return err
		}
	}
	nome := strings.TrimSpace(p.Nome)
	if nome == "" {
		return dadosInvalidos("Nome do centro de custo é obrigatório.")
	}
	if tamanho(nome) > 150 {
		return dadosInvalidos("Nome do centro de custo deve ter no máximo 150 caracteres.")
	}
	if !p.DataInicio.Zero() && !p.DataFim.Zero() && p.DataFim.Antes(p.DataInicio) {
		return regra("PERIODO_DO_CENTRO_DE_CUSTO_INVALIDO", "A data de fim não pode ser antes do início.")
	}
	if err := valorGrande(p.ValorContratado); err != nil {
		return err
	}
	o.Nome, o.Tipo = nome, tipo
	o.Cliente, o.Endereco = "", ""
	if c := vazioNulo(p.Cliente); c != nil {
		o.Cliente = *c
	}
	if e := vazioNulo(p.Endereco); e != nil {
		o.Endereco = *e
	}
	o.DataInicio, o.DataFim = p.DataInicio.String(), p.DataFim.String()
	o.ValorContratado = nil
	if p.ValorContratado.presente {
		v := p.ValorContratado.centavos
		o.ValorContratado = &v
	}
	if p.Situacao != nil && strings.TrimSpace(*p.Situacao) != "" {
		situacao, err := situacaoDoCentroDeCusto(*p.Situacao)
		if err != nil {
			return err
		}
		o.Situacao = situacao
	}
	if o.Situacao == "" {
		o.Situacao = EmAndamento
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Store

func (m *Modulo) centroDeCusto(ctx context.Context, e tenant.EmpresaID, id string) (CentroDeCusto, bool, error) {
	var o CentroDeCusto
	ok, err := m.obter(ctx, e, skCentroDeCusto(id), &o)
	return o, ok, err
}

func (m *Modulo) centroDeCustoPorNome(ctx context.Context, e tenant.EmpresaID, nome string) (string, bool, error) {
	var u nomeUnico
	ok, err := m.obter(ctx, e, skNomeDoCentroDeCusto(nome), &u)
	return u.ID, ok, err
}

// ItemDoOrcamento é uma linha do orçamento: a categoria (id e cópia do nome) e o valor orçado.
type ItemDoOrcamento struct {
	CategoriaID string   `dynamodbav:"categoriaId"`
	Categoria   string   `dynamodbav:"categoria"`
	Valor       Dinheiro `dynamodbav:"valor"`
}

// Orcamento do centro de custo, num item só (até 100 linhas).
type Orcamento struct {
	CentroDeCustoID string            `dynamodbav:"centroDeCustoId"`
	Itens           []ItemDoOrcamento `dynamodbav:"itens"`
	AtualizadoEm    int64             `dynamodbav:"atualizadoEm"`
}

func (m *Modulo) orcamento(ctx context.Context, e tenant.EmpresaID, centroDeCusto string) (Orcamento, error) {
	var o Orcamento
	_, err := m.obter(ctx, e, skOrcamento(centroDeCusto), &o)
	return o, err
}

func (m *Modulo) orcamentos(ctx context.Context, e tenant.EmpresaID) ([]Orcamento, error) {
	itens, err := m.doTipo(ctx, e, "ORCAMENTO#")
	if err != nil {
		return nil, err
	}
	var lista []Orcamento
	return lista, attributevalue.UnmarshalListOfMaps(itens, &lista)
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP

type respostaDoCentroDeCusto struct {
	ID              string    `json:"id"`
	Nome            string    `json:"nome"`
	Cliente         *string   `json:"cliente"`
	Endereco        *string   `json:"endereco"`
	DataInicio      Data      `json:"dataInicio"`
	DataFim         Data      `json:"dataFim"`
	Situacao        string    `json:"situacao"`
	ValorContratado *Dinheiro `json:"valorContratado"`
	CriadoEm        Instante  `json:"criadoEm"`
	Versao          int64     `json:"versao"`
	Tipo            string    `json:"tipo"`
}

func deCentroDeCusto(o CentroDeCusto) respostaDoCentroDeCusto {
	return respostaDoCentroDeCusto{
		ID: o.ID, Nome: o.Nome, Cliente: nulo(o.Cliente), Endereco: nulo(o.Endereco),
		DataInicio: dataGravada(o.DataInicio), DataFim: dataGravada(o.DataFim), Situacao: o.Situacao,
		ValorContratado: o.ValorContratado, CriadoEm: Instante(o.CriadoEm), Versao: o.Versao, Tipo: o.Tipo,
	}
}

func (m *Modulo) listarCentrosDeCusto(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	busca := strings.ToLower(strings.TrimSpace(q.texto("busca")))
	situacaoTexto := q.texto("situacao")
	pag := q.paginacao([]string{"nome", "cliente", "dataInicio", "dataFim", "situacao", "criadoEm"}, "nome,asc")
	if q.err != nil {
		return q.err
	}
	// Várias situações separadas por vírgula, como no Java (CONCLUIDA,CANCELADA = os encerrados).
	situacoes := map[string]bool{}
	for _, parte := range strings.Split(situacaoTexto, ",") {
		if strings.TrimSpace(parte) == "" {
			continue
		}
		s, err := situacaoDoCentroDeCusto(parte)
		if err != nil {
			return err
		}
		situacoes[s] = true
	}
	itens, err := m.doTipo(r.Context(), empresa(r), "CENTRO#")
	if err != nil {
		return err
	}
	var todas []CentroDeCusto
	if err := attributevalue.UnmarshalListOfMaps(itens, &todas); err != nil {
		return err
	}
	filtradas := todas[:0]
	for _, o := range todas {
		if busca != "" && !strings.Contains(strings.ToLower(o.Nome), busca) &&
			!strings.Contains(strings.ToLower(o.Cliente), busca) {
			continue
		}
		if len(situacoes) > 0 && !situacoes[o.Situacao] {
			continue
		}
		filtradas = append(filtradas, o)
	}
	sort.SliceStable(filtradas, func(i, j int) bool {
		a, b := filtradas[i], filtradas[j]
		var c int
		switch pag.Campo {
		case "cliente":
			c = compararOpcional(a.Cliente, b.Cliente, compararTexto)
		case "dataInicio":
			c = compararOpcional(a.DataInicio, b.DataInicio, strings.Compare)
		case "dataFim":
			c = compararOpcional(a.DataFim, b.DataFim, strings.Compare)
		case "situacao":
			c = compararTexto(a.Situacao, b.Situacao)
		case "criadoEm":
			c = compararInteiros(a.CriadoEm, b.CriadoEm)
		default:
			c = compararTexto(a.Nome, b.Nome)
		}
		if pag.Decrescente {
			c = -c
		}
		if c == 0 {
			return a.ID < b.ID
		}
		return c < 0
	})
	pagina := paginar(filtradas, pag)
	resposta := Pagina[respostaDoCentroDeCusto]{Itens: make([]respostaDoCentroDeCusto, 0, len(pagina.Itens)),
		Pagina: pagina.Pagina, Tamanho: pagina.Tamanho, TotalItens: pagina.TotalItens, TotalPaginas: pagina.TotalPaginas}
	for _, o := range pagina.Itens {
		resposta.Itens = append(resposta.Itens, deCentroDeCusto(o))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// compararOpcional compara texto opcional como o Postgres: vazio (nulo) por último no asc e primeiro no desc. O
// resultado já considera a inversão que o chamador faz no desc.
func compararOpcional(a, b string, cmp func(a, b string) int) int {
	switch {
	case a == "" && b == "":
		return 0
	case a == "":
		return 1
	case b == "":
		return -1
	}
	return cmp(a, b)
}

func (m *Modulo) centroDeCustoDaRequisicao(r *http.Request) (CentroDeCusto, error) {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return CentroDeCusto{}, err
	}
	o, ok, err := m.centroDeCusto(r.Context(), empresa(r), id)
	if err != nil {
		return CentroDeCusto{}, err
	}
	if !ok {
		return CentroDeCusto{}, erroCentroDeCustoNaoEncontrado(id)
	}
	return o, nil
}

func (m *Modulo) buscarCentroDeCusto(w http.ResponseWriter, r *http.Request) error {
	o, err := m.centroDeCustoDaRequisicao(r)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deCentroDeCusto(o))
}

func (m *Modulo) criarCentroDeCusto(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeCentroDeCusto
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	o := CentroDeCusto{ID: uuid.NewString(), CriadoEm: m.agora().UnixMilli()}
	if err := p.dados(&o, CentroObra); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	if _, existe, err := m.centroDeCustoPorNome(ctx, e, o.Nome); err != nil || existe {
		if err != nil {
			return err
		}
		return erroCentroDeCustoJaExiste(o.Nome)
	}
	item, err := m.item(e, skCentroDeCusto(o.ID), o, nil)
	if err != nil {
		return err
	}
	nome, err := m.item(e, skNomeDoCentroDeCusto(o.Nome), nomeUnico{ID: o.ID}, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	t.gravar(nome, naoExiste, nil)
	if err := m.auditar(ctx, t, e, entCentroDeCusto, o.ID, nil, camposDoCentroDeCusto(o)); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroCentroDeCustoJaExiste(o.Nome)
		}
		return err
	}
	if o.Tipo == CentroObra {
		web.Anotar(ctx, web.AnotacaoObraCriada, o.ID)
	}
	w.Header().Set("Location", raiz+"/centros-de-custo/"+o.ID)
	return web.JSON(w, http.StatusCreated, deCentroDeCusto(o))
}

func (m *Modulo) editarCentroDeCusto(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeCentroDeCusto
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	atual, ok, err := m.centroDeCusto(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroCentroDeCustoNaoEncontrado(id)
	}
	if err := exigirVersao(p.Versao, atual.Versao); err != nil {
		return err
	}
	nova := atual
	if err := p.dados(&nova, atual.Tipo); err != nil {
		return err
	}
	if outra, existe, err := m.centroDeCustoPorNome(ctx, e, nova.Nome); err != nil || (existe && outra != id) {
		if err != nil {
			return err
		}
		return erroCentroDeCustoJaExiste(nova.Nome)
	}
	nova.Versao++
	item, err := m.item(e, skCentroDeCusto(id), nova, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	cond, valores := versaoIgual(atual.Versao)
	t.gravar(item, cond, valores)
	if chaveDeNome(nova.Nome) != chaveDeNome(atual.Nome) {
		t.excluir(m.chave(e, skNomeDoCentroDeCusto(atual.Nome)), "")
		nome, err := m.item(e, skNomeDoCentroDeCusto(nova.Nome), nomeUnico{ID: id}, nil)
		if err != nil {
			return err
		}
		t.gravar(nome, naoExiste, nil)
	}
	if err := m.auditar(ctx, t, e, entCentroDeCusto, id, camposDoCentroDeCusto(atual), camposDoCentroDeCusto(nova)); err != nil {
		return err
	}
	if nova.Nome != atual.Nome {
		if err := t.mensagem(m.fila, msgCentroDeCustoRenomeado, renomeado{EmpresaID: e.String(), ID: id, Nome: nova.Nome}); err != nil {
			return err
		}
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return m.conflitoDeVersaoOuNome(ctx, e, skCentroDeCusto(id), atual.Versao, erroCentroDeCustoJaExiste(nova.Nome))
		}
		return err
	}
	return web.JSON(w, http.StatusOK, deCentroDeCusto(nova))
}

// excluirCentroDeCusto só exclui o centro de custo sem contas nem regras recorrentes; o orçamento vai junto.
func (m *Modulo) excluirCentroDeCusto(w http.ResponseWriter, r *http.Request) error {
	o, err := m.centroDeCustoDaRequisicao(r)
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	usos, err := m.doIndice(ctx, 1, pkPorCentroDeCusto(e, o.ID), "", 1)
	if err != nil {
		return err
	}
	if len(usos) > 0 {
		return conflito("CENTRO_DE_CUSTO_EM_USO", "O centro de custo tem lançamentos e não pode ser excluído. "+
			"Para tirá-lo do dia a dia, marque-o como Concluído ou Cancelado.")
	}
	resumos, err := m.doTipo(ctx, e, skResumoDoCentroDeCusto(o.ID))
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.excluir(m.chave(e, skCentroDeCusto(o.ID)), "")
	t.excluir(m.chave(e, skNomeDoCentroDeCusto(o.Nome)), "")
	t.excluir(m.chave(e, skOrcamento(o.ID)), "")
	for _, item := range resumos {
		var k struct {
			SK string `dynamodbav:"SK"`
		}
		if err := attributevalue.UnmarshalMap(item, &k); err != nil {
			return err
		}
		t.excluir(m.chave(e, k.SK), "")
	}
	// só o centro de custo vai para a trilha: o orçamento sai junto, como a exclusão em cascata do banco no Java (sem
	// trilha)
	if err := m.auditar(ctx, t, e, entCentroDeCusto, o.ID, camposDoCentroDeCusto(o), nil); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type respostaDoResumoDoCentroDeCusto struct {
	CentroDeCustoID    string    `json:"centroDeCustoId"`
	Nome               string    `json:"nome"`
	Situacao           string    `json:"situacao"`
	ValorContratado    *Dinheiro `json:"valorContratado"`
	TotalReceitas      Dinheiro  `json:"totalReceitas"`
	ReceitasRecebidas  Dinheiro  `json:"receitasRecebidas"`
	ReceitasPendentes  Dinheiro  `json:"receitasPendentes"`
	TotalDespesas      Dinheiro  `json:"totalDespesas"`
	DespesasPagas      Dinheiro  `json:"despesasPagas"`
	DespesasPendentes  Dinheiro  `json:"despesasPendentes"`
	Resultado          Dinheiro  `json:"resultado"`
	ResultadoRealizado Dinheiro  `json:"resultadoRealizado"`
	QuantidadeDeContas int64     `json:"quantidadeDeContas"`
}

// resumoDoCentroDeCusto lê o item de resumo (somado na gravação de cada conta), sem varrer as contas.
func (m *Modulo) resumoDoCentroDeCusto(w http.ResponseWriter, r *http.Request) error {
	o, err := m.centroDeCustoDaRequisicao(r)
	if err != nil {
		return err
	}
	t, err := m.totais(r.Context(), empresa(r), skResumoDoCentroDeCusto(o.ID))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDoResumoDoCentroDeCusto{
		CentroDeCustoID: o.ID, Nome: o.Nome, Situacao: o.Situacao, ValorContratado: o.ValorContratado,
		TotalReceitas: t.totalReceitas(), ReceitasRecebidas: t.ReceitasRecebidas, ReceitasPendentes: t.ReceitasPendentes,
		TotalDespesas: t.totalDespesas(), DespesasPagas: t.DespesasPagas, DespesasPendentes: t.DespesasPendentes,
		Resultado: t.totalReceitas() - t.totalDespesas(), ResultadoRealizado: t.ReceitasRecebidas - t.DespesasPagas,
		QuantidadeDeContas: t.Quantidade,
	})
}

type linhaDoOrcamento struct {
	Categoria string   `json:"categoria"`
	Orcada    bool     `json:"orcada"`
	Orcado    Dinheiro `json:"orcado"`
	Pago      Dinheiro `json:"pago"`
	Pendente  Dinheiro `json:"pendente"`
	Realizado Dinheiro `json:"realizado"`
	Saldo     Dinheiro `json:"saldo"`
	Estourou  bool     `json:"estourou"`
}

type respostaDoOrcamento struct {
	CentroDeCustoID string             `json:"centroDeCustoId"`
	Nome            string             `json:"nome"`
	Linhas          []linhaDoOrcamento `json:"linhas"`
	TotalOrcado     Dinheiro           `json:"totalOrcado"`
	TotalPago       Dinheiro           `json:"totalPago"`
	TotalPendente   Dinheiro           `json:"totalPendente"`
	TotalRealizado  Dinheiro           `json:"totalRealizado"`
	Saldo           Dinheiro           `json:"saldo"`
}

func novaLinha(categoria string, orcada bool, orcado, pago, pendente Dinheiro) linhaDoOrcamento {
	realizado := pago + pendente
	return linhaDoOrcamento{Categoria: categoria, Orcada: orcada, Orcado: orcado, Pago: pago, Pendente: pendente,
		Realizado: realizado, Saldo: orcado - realizado, Estourou: orcado-realizado < 0}
}

// montarOrcamento é o OrcamentoDoCentroDeCusto.montar do Java: as categorias orçadas em ordem alfabética (pt-BR),
// depois o gasto fora do orçamento (maior primeiro).
func (m *Modulo) montarOrcamento(ctx context.Context, e tenant.EmpresaID, o CentroDeCusto) (respostaDoOrcamento, error) {
	orc, err := m.orcamento(ctx, e, o.ID)
	if err != nil {
		return respostaDoOrcamento{}, err
	}
	itens, err := m.doTipo(ctx, e, skResumoDoCentroDeCusto(o.ID)+"#CAT#")
	if err != nil {
		return respostaDoOrcamento{}, err
	}
	var gastos []TotalDaCategoria
	if err := attributevalue.UnmarshalListOfMaps(itens, &gastos); err != nil {
		return respostaDoOrcamento{}, err
	}
	nomes := map[string]string{}
	for _, it := range orc.Itens {
		nomes[it.CategoriaID] = it.Categoria
	}
	porCategoria := map[string]TotalDaCategoria{}
	for _, g := range gastos {
		if g.Quantidade == 0 && g.Pago == 0 && g.Pendente == 0 {
			continue
		}
		porCategoria[g.CategoriaID] = g
		if _, ok := nomes[g.CategoriaID]; !ok {
			c, achou, err := m.categoria(ctx, e, g.CategoriaID)
			if err != nil {
				return respostaDoOrcamento{}, err
			}
			if achou {
				nomes[g.CategoriaID] = c.Nome
			}
		}
	}
	orcados := append([]ItemDoOrcamento(nil), orc.Itens...)
	col := collate.New(language.BrazilianPortuguese)
	sort.SliceStable(orcados, func(i, j int) bool { return col.CompareString(orcados[i].Categoria, orcados[j].Categoria) < 0 })
	resposta := respostaDoOrcamento{CentroDeCustoID: o.ID, Nome: o.Nome, Linhas: []linhaDoOrcamento{}}
	for _, it := range orcados {
		g := porCategoria[it.CategoriaID]
		delete(porCategoria, it.CategoriaID)
		resposta.Linhas = append(resposta.Linhas, novaLinha(it.Categoria, true, it.Valor, g.Pago, g.Pendente))
	}
	var fora []linhaDoOrcamento
	for id, g := range porCategoria {
		fora = append(fora, novaLinha(nomes[id], false, 0, g.Pago, g.Pendente))
	}
	sort.Slice(fora, func(i, j int) bool {
		if fora[i].Realizado != fora[j].Realizado {
			return fora[i].Realizado > fora[j].Realizado
		}
		return compararTexto(fora[i].Categoria, fora[j].Categoria) < 0
	})
	resposta.Linhas = append(resposta.Linhas, fora...)
	for _, l := range resposta.Linhas {
		resposta.TotalOrcado += l.Orcado
		resposta.TotalPago += l.Pago
		resposta.TotalPendente += l.Pendente
	}
	resposta.TotalRealizado = resposta.TotalPago + resposta.TotalPendente
	resposta.Saldo = resposta.TotalOrcado - resposta.TotalRealizado
	return resposta, nil
}

func (m *Modulo) orcamentoDoCentroDeCusto(w http.ResponseWriter, r *http.Request) error {
	o, err := m.centroDeCustoDaRequisicao(r)
	if err != nil {
		return err
	}
	resposta, err := m.montarOrcamento(r.Context(), empresa(r), o)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type itemDoPedidoDeOrcamento struct {
	Categoria string         `json:"categoria" validate:"naovazio,max=100" msg:"naovazio:categoria é obrigatória|max:categoria deve ter no máximo 100 caracteres"`
	Valor     valorInformado `json:"valor"`
}

type pedidoDeOrcamento struct {
	Itens *[]itemDoPedidoDeOrcamento `json:"itens" validate:"required,max=100,dive" msg:"required:itens é obrigatório|max:no máximo 100 categorias"`
}

func (p *pedidoDeOrcamento) camposManuais() []erros.CampoInvalido {
	if p.Itens == nil {
		return nil
	}
	var campos []erros.CampoInvalido
	for i, it := range *p.Itens {
		campos = append(campos, regrasDoValor{campo: "itens[" + strconv.Itoa(i) + "].valor", obrigatorio: true, naoNegativo: true,
			msgNulo: "valor é obrigatório", msgSinal: "valor não pode ser negativo"}.conferir(it.Valor)...)
	}
	return campos
}

// definirOrcamento substitui o orçamento inteiro (lista vazia apaga) e devolve o orçado × realizado.
func (m *Modulo) definirOrcamento(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeOrcamento
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	o, ok, err := m.centroDeCusto(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroCentroDeCustoNaoEncontrado(id)
	}
	vistas := map[string]bool{}
	for _, it := range *p.Itens {
		nome, err := nomeDeCategoria(it.Categoria)
		if err != nil {
			return err
		}
		if vistas[strings.ToLower(nome)] {
			return dadosInvalidos("A categoria " + strings.TrimSpace(it.Categoria) + " está repetida.")
		}
		vistas[strings.ToLower(nome)] = true
	}
	orc := Orcamento{CentroDeCustoID: id, Itens: []ItemDoOrcamento{}, AtualizadoEm: m.agora().UnixMilli()}
	for _, it := range *p.Itens {
		if err := valorGrande(it.Valor); err != nil {
			return err
		}
		c, err := m.categoriaDaEmpresa(ctx, e, it.Categoria, Despesa)
		if err != nil {
			return err
		}
		orc.Itens = append(orc.Itens, ItemDoOrcamento{CategoriaID: c.ID, Categoria: c.Nome, Valor: it.Valor.centavos})
	}
	anterior, err := m.orcamento(ctx, e, id)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	// o centro de custo ainda existe (uma exclusão no meio não deixa orçamento órfão)
	t.conferir(m.chave(e, skCentroDeCusto(id)), "attribute_exists(PK)")
	if len(orc.Itens) == 0 {
		t.excluir(m.chave(e, skOrcamento(id)), "")
	} else {
		item, err := m.item(e, skOrcamento(id), orc, nil)
		if err != nil {
			return err
		}
		t.gravar(item, "", nil)
	}
	if err := m.auditarTodos(t, m.registrosDoOrcamento(ctx, e, id, anterior.Itens, orc.Itens)...); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroCentroDeCustoNaoEncontrado(id)
		}
		return err
	}
	resposta, err := m.montarOrcamento(ctx, e, o)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}
