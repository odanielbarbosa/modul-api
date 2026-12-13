package financeiro

import (
	"context"
	"crypto/md5" //nolint:gosec // G501: não é segurança, é o UUID v3 do Java (desempate da ordem)
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// filtro da listagem (o ContaFiltro do Java); vazio = sem filtro.
type filtro struct {
	tipo, situacao      string
	inicio, fim         Data
	centroDeCusto       string
	semCentroDeCusto    bool
	fornecedorOuCliente string
	categoria           string
	contrato            string
	contaBancaria       string
	// complementos (complementos.go): competência de/até ("2026-12"), forma de pagamento e etiqueta.
	competenciaInicio, competenciaFim string
	formaDePagamento                  string
	etiqueta                          string
}

// aceitaCompetencia diz se o mês de competência está na faixa pedida.
func (f filtro) aceitaCompetencia(mes string) bool {
	return (f.competenciaInicio == "" || mes >= f.competenciaInicio) && (f.competenciaFim == "" || mes <= f.competenciaFim)
}

func (f filtro) aceitaCentroDeCusto(centroDeCusto string) bool {
	if f.semCentroDeCusto {
		return centroDeCusto == ""
	}
	return f.centroDeCusto == "" || f.centroDeCusto == centroDeCusto
}

func (f filtro) aceita(l Conta) bool {
	centroOk := f.aceitaCentroDeCusto(l.CentroDeCustoID) || (f.centroDeCusto != "" && l.temCentro(f.centroDeCusto))
	return (f.tipo == "" || l.Tipo == f.tipo) && (f.situacao == "" || l.Situacao == f.situacao) &&
		centroOk && (f.fornecedorOuCliente == "" || l.FornecedorOuClienteID == f.fornecedorOuCliente) &&
		(f.categoria == "" || strings.EqualFold(f.categoria, l.Categoria)) &&
		(f.contrato == "" || l.ContratoID == f.contrato) &&
		(f.contaBancaria == "" || l.ContaBancariaID == f.contaBancaria) &&
		f.aceitaCompetencia(l.competencia()) &&
		(f.formaDePagamento == "" || l.FormaDePagamento == f.formaDePagamento) &&
		(f.etiqueta == "" || temEtiqueta(l, f.etiqueta))
}

// lerFiltro lê os parâmetros na ordem em que o Java os confere.
func lerFiltro(q *consulta) (filtro, error) {
	tipo, situacao := q.texto("tipo"), q.texto("situacao")
	f := filtro{inicio: q.data("inicio", false), fim: q.data("fim", false), centroDeCusto: q.uuid("centroDeCustoId"),
		fornecedorOuCliente: q.uuid("fornecedorOuClienteId"), categoria: strings.TrimSpace(q.texto("categoria")),
		contrato: q.uuid("contratoId"), contaBancaria: q.uuid("contaBancariaId"),
		competenciaInicio: q.mes("competenciaInicio"), competenciaFim: q.mes("competenciaFim"),
		etiqueta: espacosUnicos(q.texto("etiqueta"))}
	semCentroDeCusto := q.booleano("semCentroDeCusto")
	forma := q.texto("formaDePagamento")
	if q.err != nil {
		return f, q.err
	}
	var errForma error
	if f.formaDePagamento, errForma = formaDePagamento(&forma); errForma != nil {
		return f, errForma
	}
	f.semCentroDeCusto = semCentroDeCusto != nil && *semCentroDeCusto
	var err error
	if strings.TrimSpace(tipo) != "" {
		if f.tipo, err = tipoDeConta(tipo); err != nil {
			return f, err
		}
	}
	if strings.TrimSpace(situacao) != "" {
		if f.situacao, err = situacaoDaConta(situacao); err != nil {
			return f, err
		}
	}
	if f.centroDeCusto != "" && f.semCentroDeCusto {
		return f, dadosInvalidos("Filtre por centroDeCustoId ou por semCentroDeCusto, não pelos dois.")
	}
	return f, nil
}

// faixa é a condição de SK das contas com vencimento entre as datas (vazias = sem limite).
func faixa(inicio, fim Data) (de, ate string) {
	de, ate = "CONTA#", "CONTA#~"
	if !inicio.Zero() {
		de = "CONTA#" + inicio.String()
	}
	if !fim.Zero() {
		ate = "CONTA#" + fim.String() + "#~"
	}
	return de, ate
}

// contasDoPeriodo lê as contas com vencimento no período: pelo índice do centro de custo ou do fornecedor ou cliente
// quando o filtro tem uma delas, senão pela partição da empresa. Os outros filtros são aplicados aqui.
func (m *Modulo) contasDoPeriodo(ctx context.Context, e tenant.EmpresaID, f filtro) ([]Conta, error) {
	if !f.inicio.Zero() && !f.fim.Zero() && f.inicio.Depois(f.fim) {
		return nil, nil
	}
	de, ate := faixa(f.inicio, f.fim)
	in := &dynamodb.QueryInput{
		KeyConditionExpression: aws.String("PK = :pk AND SK BETWEEN :de AND :ate"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":de": s(de), ":ate": s(ate),
		},
		ConsistentRead: aws.Bool(true),
	}
	indice := 0
	pk := ""
	switch {
	case f.centroDeCusto != "":
		indice, pk = 1, pkPorCentroDeCusto(e, f.centroDeCusto)
	case f.fornecedorOuCliente != "":
		indice, pk = 2, pkPorFornecedorOuCliente(e, f.fornecedorOuCliente)
	}
	if indice > 0 {
		nome, a, b := dynamo.Indice(indice)
		in.IndexName, in.ConsistentRead = aws.String(nome), nil
		in.KeyConditionExpression = aws.String(a + " = :pk AND " + b + " BETWEEN :de AND :ate")
		in.ExpressionAttributeValues[":pk"] = s(pk)
	}
	itens, err := m.consultar(ctx, in)
	if err != nil {
		return nil, err
	}
	todos, err := m.contasDosItens(ctx, e, itens)
	if err != nil {
		return nil, err
	}
	filtrados := todos[:0]
	for _, l := range todos {
		if f.aceita(l) {
			filtrados = append(filtrados, l)
		}
	}
	return filtrados, nil
}

// horizonteDaProjecao é o último dia do mês daqui a 24 meses.
func horizonteDaProjecao(hoje Data) Data { return hoje.MaisMeses(24).UltimoDoMes() }

// projetar é o ProjecaoDeRecorrentes do Java: as ocorrências das regras ativas do mês corrente até o fim pedido
// (sem fim: um ano; nunca além do horizonte), menos as já lançadas. Só quando o filtro aceita PENDENTE.
func (m *Modulo) projetar(ctx context.Context, e tenant.EmpresaID, f filtro) ([]Conta, error) {
	if f.situacao != "" && f.situacao != Pendente {
		return nil, nil
	}
	regras, err := m.recorrentes(ctx, e)
	if err != nil {
		return nil, err
	}
	ativas := regras[:0]
	for _, r := range regras {
		if r.Ativo {
			ativas = append(ativas, r)
		}
	}
	if len(ativas) == 0 {
		return nil, nil
	}
	hoje := m.hoje()
	inicio := hoje.PrimeiroDoMes()
	if !f.inicio.Zero() && !f.inicio.Antes(inicio) {
		inicio = f.inicio
	}
	fim := hoje.MaisMeses(12)
	if !f.fim.Zero() {
		fim = f.fim
	}
	if h := horizonteDaProjecao(hoje); fim.Depois(h) {
		fim = h
	}
	// a projeção tem a competência do vencimento: a faixa de competência também limita as datas
	if d, ok := lerData(f.competenciaInicio + "-01"); ok && inicio.Antes(d) {
		inicio = d
	}
	if d, ok := lerData(f.competenciaFim + "-01"); ok && fim.Depois(d.UltimoDoMes()) {
		fim = d.UltimoDoMes()
	}
	if inicio.Depois(fim) {
		return nil, nil
	}
	lancados, err := m.contasDoPeriodo(ctx, e, filtro{inicio: inicio, fim: fim})
	if err != nil {
		return nil, err
	}
	efetivadas := map[string]bool{}
	for _, l := range lancados {
		if l.RecorrenteID != "" {
			efetivadas[l.RecorrenteID+"@"+l.DataVencimento] = true
		}
	}
	sort.Slice(ativas, func(i, j int) bool { return ativas[i].ID < ativas[j].ID })
	var projetadas []Conta
	for _, r := range ativas {
		if (f.tipo != "" && r.Tipo != f.tipo) || !f.aceitaCentroDeCusto(r.CentroDeCustoID) ||
			(f.fornecedorOuCliente != "" && r.FornecedorOuClienteID != f.fornecedorOuCliente) ||
			(f.categoria != "" && !strings.EqualFold(f.categoria, r.Categoria)) || f.contrato != "" ||
			f.formaDePagamento != "" || f.etiqueta != "" {
			continue
		}
		de, ate := inicio, fim
		if vi := dataGravada(r.VigenciaInicio); de.Antes(vi) {
			de = vi
		}
		if vf := dataGravada(r.VigenciaFim); !vf.Zero() && ate.Depois(vf) {
			ate = vf
		}
		if de.Depois(ate) {
			continue
		}
		for _, data := range datasProjetadas(r, de, ate) {
			chave := r.ID + "@" + data.String()
			if efetivadas[chave] || !f.aceitaCompetencia(data.String()[:len(formatoDoMes)]) {
				continue
			}
			projetadas = append(projetadas, Conta{
				ID: idSintetico(chave), Tipo: r.Tipo, Valor: r.Valor, Descricao: r.Descricao, CategoriaID: r.CategoriaID,
				Categoria: r.Categoria, Situacao: Pendente, DataVencimento: data.String(), CriadoEm: r.CriadoEm,
				RecorrenteID: r.ID, CentroDeCustoID: r.CentroDeCustoID, CentroDeCustoNome: r.CentroDeCustoNome, FornecedorOuClienteID: r.FornecedorOuClienteID,
				FornecedorOuClienteNome: r.FornecedorOuClienteNome, projetada: true,
			})
		}
	}
	return projetadas, nil
}

// idSintetico é o UUID.nameUUIDFromBytes do Java (MD5, versão 3): o desempate da ordem igual ao de lá.
func idSintetico(chave string) string {
	h := md5.Sum([]byte(chave)) //nolint:gosec // G401: idem, só identificador
	h[6] = h[6]&0x0f | 0x30
	h[8] = h[8]&0x3f | 0x80
	return uuid.UUID(h).String()
}

func datasProjetadas(r Recorrente, inicio, fim Data) []Data {
	base := dataGravada(r.DataBase)
	var datas []Data
	cabe := func(d Data) {
		if !d.Antes(inicio) && !d.Depois(fim) {
			datas = append(datas, d)
		}
	}
	switch r.Periodicidade {
	case Mensal:
		for mes := inicio.PrimeiroDoMes(); !mes.Depois(fim); mes = mes.MaisMeses(1) {
			cabe(novaData(mes.Ano(), mes.Mes(), min(base.Dia(), diasNoMes(mes.Ano(), mes.Mes()))))
		}
	case Anual:
		for ano := inicio.Ano(); ano <= fim.Ano(); ano++ {
			cabe(novaData(ano, base.Mes(), min(base.Dia(), diasNoMes(ano, base.Mes()))))
		}
	}
	return datas
}

// ordenar é o comparador do Java: o campo (na direção pedida) e o id, sempre crescente, no empate.
func ordenar(lista []Conta, p Paginacao) {
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		var c int
		switch p.Campo {
		case "descricao":
			c = compararTexto(a.Descricao, b.Descricao)
		case "categoria":
			c = compararTexto(a.Categoria, b.Categoria)
		case "tipo":
			c = strings.Compare(a.Tipo, b.Tipo)
		case "situacao":
			c = strings.Compare(a.Situacao, b.Situacao)
		case "valor":
			c = compararInteiros(int64(a.Valor), int64(b.Valor))
		case "competencia":
			if c = strings.Compare(a.competencia(), b.competencia()); c == 0 {
				c = strings.Compare(a.DataVencimento, b.DataVencimento)
			}
		case "numero":
			switch {
			case a.projetada && b.projetada:
			case a.projetada:
				c = 1
			case b.projetada:
				c = -1
			default:
				c = compararInteiros(a.Numero, b.Numero)
			}
		default:
			c = strings.Compare(a.DataVencimento, b.DataVencimento)
		}
		if p.Decrescente {
			c = -c
		}
		if c == 0 {
			return a.ID < b.ID
		}
		return c < 0
	})
}

const limiteDaMescla = 10_000

var ordenaveisDasContas = []string{"numero", "dataVencimento", "competencia", "valor", "descricao", "categoria", "tipo", "situacao"}

// listarContas lista as contas do filtro, com as ocorrências projetadas dos recorrentes misturadas na
// ordem pedida. Mesmo contrato do Java (página e tamanho); por dentro, a Query percorre as páginas do DynamoDB.
func (m *Modulo) listarContas(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	f, err := lerFiltro(q)
	if err != nil {
		return err
	}
	pag := q.paginacao(ordenaveisDasContas, "dataVencimento,desc")
	if q.err != nil {
		return q.err
	}
	e := empresa(r)
	ctx := r.Context()
	projetadas, err := m.projetar(ctx, e, f)
	if err != nil {
		return err
	}
	if len(projetadas) > 0 && pag.deslocamento()+pag.Tamanho > limiteDaMescla {
		return dadosInvalidos("Com ocorrências de recorrentes no período, a listagem vai só até o item " +
			strconv.Itoa(limiteDaMescla) + ". Estreite o período ou os filtros para ver os seguintes.")
	}
	reais, err := m.contasDoPeriodo(ctx, e, f)
	if err != nil {
		return err
	}
	todos := slices.Concat(reais, projetadas)
	ordenar(todos, pag)
	pagina := paginar(todos, pag)
	resposta := Pagina[respostaDaConta]{Itens: make([]respostaDaConta, 0, len(pagina.Itens)),
		Pagina: pagina.Pagina, Tamanho: pagina.Tamanho, TotalItens: pagina.TotalItens, TotalPaginas: pagina.TotalPaginas}
	for _, l := range pagina.Itens {
		resposta.Itens = append(resposta.Itens, deConta(e, l))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

const limiteDaExportacao = 10_000

// exportarContas devolve o CSV (Excel em português: ";" e vírgula decimal) das contas do filtro, sem
// as projeções, por vencimento.
func (m *Modulo) exportarContas(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	f, err := lerFiltro(q)
	if err != nil {
		return err
	}
	var lista []Conta
	if ids := q.valores.Get("ids"); ids != "" {
		// só as selecionadas na lista (os outros filtros não valem)
		lista, err = m.contasPelosIDs(r.Context(), empresa(r), ids)
	} else {
		lista, err = m.contasDoPeriodo(r.Context(), empresa(r), f)
	}
	if err != nil {
		return err
	}
	if len(lista) > limiteDaExportacao {
		return regra("EXPORTACAO_GRANDE_DEMAIS", "São mais de "+strconv.Itoa(limiteDaExportacao)+
			" lançamentos. Escolha um período menor para exportar.")
	}
	ordenar(lista, Paginacao{Campo: "dataVencimento"})
	w.Header().Set("Content-Type", "text/csv;charset=UTF-8")
	w.Header().Set("Content-Disposition", `attachment; filename="contas-`+m.hoje().String()+`.csv"`)
	w.WriteHeader(http.StatusOK)
	_, err = w.Write([]byte(planilha(lista)))
	return err
}

// bom é a marca UTF-8 no começo do CSV (o Excel só reconhece os acentos com ela).
const bom = string(rune(0xFEFF))

// As colunas novas (competência em diante) ficam no fim, para não mudar a posição das antigas.
const cabecalhoDaPlanilha = "Número;Tipo;Situação;Vencimento;Pagamento;Descrição;Categoria;" +
	"Fornecedor ou cliente;Centro de custo;Parcela;Valor;Comprovantes;" +
	"Competência;Desconto;Acréscimo;Valor líquido;Forma de pagamento;Etiquetas"

func planilha(lista []Conta) string {
	var b strings.Builder
	b.WriteString(bom + cabecalhoDaPlanilha + "\r\n")
	for _, l := range lista {
		tipo := "Despesa"
		if l.Tipo == Receita {
			tipo = "Receita"
		}
		parcela := ""
		if l.ParcelamentoID != "" {
			parcela = strconv.Itoa(l.Parcela) + "/" + strconv.Itoa(l.Parcelas)
		}
		campos := []string{
			strconv.FormatInt(l.Numero, 10), tipo, situacaoNaPlanilha(l.Situacao), dataNaPlanilha(l.DataVencimento),
			dataNaPlanilha(l.DataPagamento), celula(l.Descricao), celula(l.Categoria), celula(l.FornecedorOuClienteNome),
			celula(l.CentroDeCustoNome), parcela, l.Valor.planilha(), strconv.FormatInt(l.QuantidadeDeAnexos, 10),
			mesNaPlanilha(l.competencia()), l.Desconto.planilha(), l.Acrescimo.planilha(), l.liquido().planilha(),
			nomesDasFormas[l.FormaDePagamento], celula(strings.Join(l.Etiquetas, ", ")),
		}
		b.WriteString(strings.Join(campos, ";") + "\r\n")
	}
	return b.String()
}

func situacaoNaPlanilha(s string) string {
	switch s {
	case Pago:
		return "Pago"
	case Cancelado:
		return "Cancelado"
	}
	return "Pendente"
}

func dataNaPlanilha(gravada string) string {
	d := dataGravada(gravada)
	if d.Zero() {
		return ""
	}
	return d.t.Format("02/01/2006")
}

// celula põe o texto entre aspas e neutraliza fórmula (=, +, -, @, tab e CR no começo viram texto com ').
func celula(texto string) string {
	if texto == "" {
		return ""
	}
	if strings.ContainsRune("=+-@\t\r", rune(texto[0])) {
		texto = "'" + texto
	}
	return `"` + strings.ReplaceAll(texto, `"`, `""`) + `"`
}

const periodoMaximoEmAnos = 5

type respostaDoFluxo struct {
	TotalReceitas Dinheiro `json:"totalReceitas"`
	TotalDespesas Dinheiro `json:"totalDespesas"`
	Saldo         Dinheiro `json:"saldo"`
}

// fluxoDeCaixa soma receitas e despesas (sem as canceladas, com as projeções) com vencimento no período. Soma na
// leitura (o Java também): o período é livre e não há resumo mensal gravado.
func (m *Modulo) fluxoDeCaixa(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	inicio, fim, centroDeCusto := q.data("inicio", true), q.data("fim", true), q.uuid("centroDeCustoId")
	if q.err != nil {
		return q.err
	}
	if anosEntre(inicio, fim) >= periodoMaximoEmAnos {
		return dadosInvalidos("O período do fluxo de caixa pode ter no máximo " + strconv.Itoa(periodoMaximoEmAnos) + " anos.")
	}
	todos, err := m.doPeriodoComProjecoes(r.Context(), empresa(r), inicio, fim, centroDeCusto)
	if err != nil {
		return err
	}
	var resposta respostaDoFluxo
	for _, l := range todos {
		if l.Tipo == Receita {
			resposta.TotalReceitas += l.liquido()
		} else {
			resposta.TotalDespesas += l.liquido()
		}
	}
	resposta.Saldo = resposta.TotalReceitas - resposta.TotalDespesas
	return web.JSON(w, http.StatusOK, resposta)
}

// doPeriodoComProjecoes são as contas não canceladas do período e as ocorrências projetadas.
func (m *Modulo) doPeriodoComProjecoes(ctx context.Context, e tenant.EmpresaID, inicio, fim Data, centroDeCusto string) ([]Conta, error) {
	f := filtro{inicio: inicio, fim: fim, centroDeCusto: centroDeCusto}
	if inicio.Depois(fim) {
		return nil, nil
	}
	reais, err := m.contasDoPeriodo(ctx, e, f)
	if err != nil {
		return nil, err
	}
	validos := reais[:0]
	for _, l := range reais {
		// a fatura do cartão não é despesa: as compras dela já entraram (cartoes.go)
		if l.Situacao != Cancelado && !l.ehFatura() {
			validos = append(validos, l.naParteDoCentro(centroDeCusto))
		}
	}
	projetadas, err := m.projetar(ctx, e, f)
	if err != nil {
		return nil, err
	}
	return append(validos, projetadas...), nil
}

type respostaDoTotalPorCategoria struct {
	Categoria  string   `json:"categoria"`
	Tipo       string   `json:"tipo"`
	Pago       Dinheiro `json:"pago"`
	Pendente   Dinheiro `json:"pendente"`
	Total      Dinheiro `json:"total"`
	Quantidade int64    `json:"quantidade"`
}

// porCategoria soma por categoria e tipo (pago e pendente, com as projeções), maior total primeiro.
func (m *Modulo) porCategoria(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	inicio, fim, centroDeCusto := q.data("inicio", true), q.data("fim", true), q.uuid("centroDeCustoId")
	if q.err != nil {
		return q.err
	}
	if inicio.Depois(fim) {
		return dadosInvalidos("O início do período não pode ser depois do fim.")
	}
	if anosEntre(inicio, fim) >= periodoMaximoEmAnos {
		return dadosInvalidos("O período pode ter no máximo " + strconv.Itoa(periodoMaximoEmAnos) + " anos.")
	}
	todos, err := m.doPeriodoComProjecoes(r.Context(), empresa(r), inicio, fim, centroDeCusto)
	if err != nil {
		return err
	}
	porChave := map[string]*respostaDoTotalPorCategoria{}
	var ordem []string
	for _, l := range todos {
		chave := l.Tipo + "|" + strings.ToLower(l.Categoria)
		t := porChave[chave]
		if t == nil {
			t = &respostaDoTotalPorCategoria{Categoria: l.Categoria, Tipo: l.Tipo}
			porChave[chave] = t
			ordem = append(ordem, chave)
		}
		if l.Situacao == Pago {
			t.Pago += l.liquido()
		} else {
			t.Pendente += l.liquido()
		}
		t.Quantidade++
	}
	resposta := make([]respostaDoTotalPorCategoria, 0, len(ordem))
	for _, chave := range ordem {
		t := porChave[chave]
		t.Total = t.Pago + t.Pendente
		resposta = append(resposta, *t)
	}
	sort.SliceStable(resposta, func(i, j int) bool {
		if resposta[i].Total != resposta[j].Total {
			return resposta[i].Total > resposta[j].Total
		}
		return strings.ToLower(resposta[i].Categoria) < strings.ToLower(resposta[j].Categoria)
	})
	return web.JSON(w, http.StatusOK, resposta)
}
