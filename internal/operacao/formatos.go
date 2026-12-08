package operacao

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// ---------------------------------------------------------------------------------------------------------------
// JSON no formato do Jackson

// Instante é o Instant do Java no JSON: "2026-12-07T12:00:00Z", com os milissegundos quando houver.
type Instante time.Time

// MarshalJSON escreve o instante em UTC.
func (i Instante) MarshalJSON() ([]byte, error) {
	return []byte(`"` + textoDoInstante(time.Time(i)) + `"`), nil
}

// UnmarshalJSON lê o instante (RFC 3339).
func (i *Instante) UnmarshalJSON(b []byte) error {
	t, err := time.Parse(`"`+time.RFC3339Nano+`"`, string(b))
	*i = Instante(t)
	return err
}

func textoDoInstante(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()/int(time.Millisecond) == 0 {
		return t.Format("2006-01-02T15:04:05Z")
	}
	return t.Format("2006-01-02T15:04:05.000Z")
}

// instante devolve nil para o zero (null no JSON).
func instante(t time.Time) *Instante {
	if t.IsZero() {
		return nil
	}
	v := Instante(t)
	return &v
}

// Percentual é o double do Java no JSON: sempre com a parte decimal (5.0, 12.34).
type Percentual float64

// MarshalJSON escreve como o Double.toString do Java (para os valores do console, até 2 casas).
func (p Percentual) MarshalJSON() ([]byte, error) {
	texto := strconv.FormatFloat(float64(p), 'f', -1, 64)
	if !strings.Contains(texto, ".") {
		texto += ".0"
	}
	return []byte(texto), nil
}

// percentual é o MedidaDeRequisicoes.percentual do Java: parte/todo em %, com 2 casas.
func percentual(parte, todo int64) float64 {
	if todo == 0 {
		return 0
	}
	return math.Round(float64(parte)*10_000/float64(todo)) / 100
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func deMs(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

// ---------------------------------------------------------------------------------------------------------------
// Fuso e períodos

// fuso das datas do negócio (dia do resumo, baldes de dia), o do relógio do Java em produção.
var fuso = carregarFuso()

func carregarFuso() *time.Location {
	l, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		return time.FixedZone("BRT", -3*60*60)
	}
	return l
}

const formatoDeDia = "2006-01-02"

// Granularidade dos baldes de uma série.
type granularidade int

const (
	porMinuto granularidade = iota
	porHora
	porDia
)

func (g granularidade) String() string {
	switch g {
	case porMinuto:
		return "MINUTO"
	case porHora:
		return "HORA"
	}
	return "DIA"
}

// balde é o começo do balde do instante (o dia no fuso do negócio).
func (g granularidade) balde(t time.Time) time.Time {
	switch g {
	case porMinuto:
		return t.UTC().Truncate(time.Minute)
	case porHora:
		return t.UTC().Truncate(time.Hour)
	}
	l := t.In(fuso)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, fuso).UTC()
}

func (g granularidade) proximo(inicio time.Time) time.Time {
	switch g {
	case porMinuto:
		return inicio.Add(time.Minute)
	case porHora:
		return inicio.Add(time.Hour)
	}
	return inicio.In(fuso).AddDate(0, 0, 1).UTC()
}

// periodo é o Periodo do Java: 1h (por minuto), 24h e 7d (por hora), 30d (por dia).
type periodo struct {
	codigo        string
	duracao       time.Duration
	granularidade granularidade
}

var periodos = []periodo{
	{"1h", time.Hour, porMinuto},
	{"24h", 24 * time.Hour, porHora},
	{"7d", 7 * 24 * time.Hour, porHora},
	{"30d", 30 * 24 * time.Hour, porDia},
}

const (
	periodoDeUmaHora = 0
	periodoDeUmDia   = 1
)

// lerPeriodo: vazio = o padrão; desconhecido = 422 OPERACAO.DADOS_INVALIDOS.
func lerPeriodo(codigo string, padrao int) (periodo, error) {
	if vazio(codigo) {
		return periodos[padrao], nil
	}
	for _, p := range periodos {
		if strings.EqualFold(p.codigo, strings.TrimSpace(codigo)) {
			return p, nil
		}
	}
	return periodo{}, dadosInvalidos("período inválido: use 1h, 24h, 7d ou 30d")
}

// intervalo de baldes [inicio, fim).
type intervalo struct {
	inicio, fim   time.Time
	granularidade granularidade
}

// cobrindo é o Intervalo.cobrindo do Java: do balde de (agora - duração) até o fim do balde atual.
func cobrindo(agora time.Time, duracao time.Duration, g granularidade) intervalo {
	atual := g.balde(agora)
	return intervalo{inicio: g.balde(agora.Add(-duracao)), fim: g.proximo(atual), granularidade: g}
}

func (i intervalo) baldes() []time.Time {
	var lista []time.Time
	for b := i.inicio; b.Before(i.fim); b = i.granularidade.proximo(b) {
		lista = append(lista, b)
	}
	return lista
}

// diasUTC são os dias (AAAA-MM-DD, UTC) que tocam [inicio, fim).
func diasUTC(inicio, fim time.Time) []string {
	var dias []string
	for d := inicio.UTC().Truncate(24 * time.Hour); d.Before(fim); d = d.Add(24 * time.Hour) {
		dias = append(dias, d.Format(formatoDeDia))
	}
	return dias
}

// horasUTC são as horas (chave de partição) que tocam [inicio, fim).
func horasUTC(inicio, fim time.Time) []string {
	var horas []string
	for h := inicio.UTC().Truncate(time.Hour); h.Before(fim); h = h.Add(time.Hour) {
		horas = append(horas, chaveDeHora(h))
	}
	return horas
}

func chaveDeHora(t time.Time) string     { return t.UTC().Format("2006-01-02T15") }
func chaveDeMinuto(t time.Time) string   { return t.UTC().Format("2006-01-02T15:04") }
func chaveDeDiaUTC(t time.Time) string   { return t.UTC().Format(formatoDeDia) }
func chaveDeMesUTC(t time.Time) string   { return t.UTC().Format("2006-01") }
func chaveDeInstante(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000") }

// ---------------------------------------------------------------------------------------------------------------
// Histograma de duração (ms) e a medida de requisições

var limitesMs = []int64{25, 50, 100, 250, 500, 1000, 2500, 5000}

const quantidadeDeBaldes = 9

func baldeDaDuracao(d int64) int {
	for i, limite := range limitesMs {
		if d <= limite {
			return i
		}
	}
	return len(limitesMs)
}

// medida é a MedidaDeRequisicoes do Java: contagens, soma, máximo e o histograma.
type medida struct {
	Total    int64 `dynamodbav:"total"`
	Erros4xx int64 `dynamodbav:"erros4xx"`
	Erros5xx int64 `dynamodbav:"erros5xx"`
	Erros503 int64 `dynamodbav:"erros503"`
	SomaMs   int64 `dynamodbav:"somaMs"`
	MaximoMs int64 `dynamodbav:"maximoMs"`
	Baldes   [quantidadeDeBaldes]int64
}

func (m *medida) registrar(status int, duracaoMs int64) {
	d := max(0, duracaoMs)
	m.Total++
	switch {
	case status >= 500:
		m.Erros5xx++
		if status == 503 {
			m.Erros503++
		}
	case status >= 400:
		m.Erros4xx++
	}
	m.SomaMs += d
	m.MaximoMs = max(m.MaximoMs, d)
	m.Baldes[baldeDaDuracao(d)]++
}

func (m *medida) somar(o medida) {
	m.Total += o.Total
	m.Erros4xx += o.Erros4xx
	m.Erros5xx += o.Erros5xx
	m.Erros503 += o.Erros503
	m.SomaMs += o.SomaMs
	m.MaximoMs = max(m.MaximoMs, o.MaximoMs)
	for i := range m.Baldes {
		m.Baldes[i] += o.Baldes[i]
	}
}

// p95 é o limite do balde onde o acumulado alcança 95% (no máximo o maior observado).
func (m medida) p95() int64 {
	var total int64
	for _, q := range m.Baldes {
		total += q
	}
	if total == 0 {
		return 0
	}
	alvo := int64(math.Ceil(float64(total) * 0.95))
	var acumulado int64
	for i, q := range m.Baldes {
		acumulado += q
		if acumulado >= alvo {
			if i < len(limitesMs) {
				return min(limitesMs[i], m.MaximoMs)
			}
			return m.MaximoMs
		}
	}
	return m.MaximoMs
}

func (m medida) media() int64 {
	if m.Total == 0 {
		return 0
	}
	return int64(math.Round(float64(m.SomaMs) / float64(m.Total)))
}

// respostaDeRequisicoes é o RequisicoesResponse do Java.
type respostaDeRequisicoes struct {
	Requisicoes        int64      `json:"requisicoes"`
	Erros4xx           int64      `json:"erros4xx"`
	Erros5xx           int64      `json:"erros5xx"`
	Erros5xxPercentual Percentual `json:"erros5xxPercentual"`
	MediaMs            int64      `json:"mediaMs"`
	P95Ms              int64      `json:"p95Ms"`
	MaximoMs           int64      `json:"maximoMs"`
	Erros503           int64      `json:"erros503"`
	Erros503Percentual Percentual `json:"erros503Percentual"`
}

func (m medida) resposta() respostaDeRequisicoes {
	return respostaDeRequisicoes{Requisicoes: m.Total, Erros4xx: m.Erros4xx, Erros5xx: m.Erros5xx,
		Erros5xxPercentual: Percentual(percentual(m.Erros5xx, m.Total)), MediaMs: m.media(), P95Ms: m.p95(),
		MaximoMs: m.MaximoMs, Erros503: m.Erros503, Erros503Percentual: Percentual(percentual(m.Erros503, m.Total))}
}

// ---------------------------------------------------------------------------------------------------------------
// Paginação (?pagina=0&tamanho=20&ordenar=campo,asc|desc), igual ao @PaginacaoParams do Java

type paginacao struct {
	pagina, tamanho int
	campo           string
	decrescente     bool
}

const (
	tamanhoPadrao = 20
	tamanhoMaximo = 100
	paginaMaxima  = 10_000
)

func parametroInvalido(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.PARAMETRO_INVALIDO", mensagem)
}

func lerPaginacao(valores url.Values, padrao string, ordenaveis ...string) (paginacao, error) {
	p := paginacao{tamanho: tamanhoPadrao}
	inteiro := func(nome string, valor *int) error {
		v := strings.TrimSpace(valores.Get(nome))
		if v == "" {
			return nil
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return parametroInvalido(nome + " deve ser um número inteiro.")
		}
		*valor = n
		return nil
	}
	if err := inteiro("pagina", &p.pagina); err != nil {
		return p, err
	}
	if p.pagina < 0 || p.pagina > paginaMaxima {
		return p, parametroInvalido("pagina deve estar entre 0 e " + strconv.Itoa(paginaMaxima) + ".")
	}
	if err := inteiro("tamanho", &p.tamanho); err != nil {
		return p, err
	}
	if p.tamanho < 1 {
		return p, parametroInvalido("tamanho deve ser maior ou igual a 1.")
	}
	p.tamanho = min(p.tamanho, tamanhoMaximo)
	ordenar := valores.Get("ordenar")
	if vazio(ordenar) {
		ordenar = padrao
	}
	partes := strings.Split(ordenar, ",")
	if len(partes) > 2 || vazio(partes[0]) {
		return p, parametroInvalido("ordenar deve ser 'campo' ou 'campo,asc|desc'.")
	}
	direcao := "ASC"
	if len(partes) == 2 {
		direcao = strings.ToUpper(strings.TrimSpace(partes[1]))
	}
	if direcao != "ASC" && direcao != "DESC" {
		return p, parametroInvalido("Direção de ordenação inválida: use asc ou desc.")
	}
	p.campo, p.decrescente = strings.TrimSpace(partes[0]), direcao == "DESC"
	for _, o := range ordenaveis {
		if o == p.campo {
			return p, nil
		}
	}
	return p, parametroInvalido("Não é possível ordenar por '" + p.campo + "'. Campos aceitos: " +
		strings.Join(ordenaveis, ", ") + ".")
}

// Pagina é o JSON de toda listagem paginada do Java.
type Pagina[T any] struct {
	Itens        []T   `json:"itens"`
	Pagina       int   `json:"pagina"`
	Tamanho      int   `json:"tamanho"`
	TotalItens   int64 `json:"totalItens"`
	TotalPaginas int   `json:"totalPaginas"`
}

// paginar ordena (estável, pela comparação do campo e depois pelo desempate) e recorta a página.
func paginar[T any, R any](todos []T, p paginacao, comparar func(a, b T, campo string) int, desempate func(a, b T) int,
	converter func(T) R) Pagina[R] {
	sort.SliceStable(todos, func(i, j int) bool {
		c := comparar(todos[i], todos[j], p.campo)
		if p.decrescente {
			c = -c
		}
		if c == 0 && desempate != nil {
			c = desempate(todos[i], todos[j])
		}
		return c < 0
	})
	de := min(p.pagina*p.tamanho, len(todos))
	ate := min(de+p.tamanho, len(todos))
	itens := make([]R, 0, ate-de)
	for _, t := range todos[de:ate] {
		itens = append(itens, converter(t))
	}
	return Pagina[R]{Itens: itens, Pagina: p.pagina, Tamanho: p.tamanho, TotalItens: int64(len(todos)),
		TotalPaginas: (len(todos) + p.tamanho - 1) / p.tamanho}
}

func compararInt(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compararNulo põe o zero (null) por último na ordem crescente, como o Postgres.
func compararNulo(a, b int64) int {
	switch {
	case a == 0 && b == 0:
		return 0
	case a == 0:
		return 1
	case b == 0:
		return -1
	}
	return compararInt(a, b)
}

// idDoCaminho lê um UUID do caminho; inválido → 400, como o Spring.
func idDoCaminho(r *http.Request, nome string) (string, error) {
	v := r.PathValue(nome)
	id, err := uuid.Parse(v)
	if err != nil || len(v) != 36 {
		return "", requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + v)
	}
	return id.String(), nil
}

// ---------------------------------------------------------------------------------------------------------------
// Textos

// cortar corta em maximo caracteres, sem marca.
func cortar(texto string, maximo int) string {
	if utf8.RuneCountInString(texto) <= maximo {
		return texto
	}
	return string([]rune(texto)[:maximo])
}

// limitarComMarca corta em maximo-1 caracteres e põe "…" (GrupoDeErro.limitar do Java).
func limitarComMarca(texto string, maximo int) string {
	if utf8.RuneCountInString(texto) <= maximo {
		return texto
	}
	return string([]rune(texto)[:maximo-1]) + "…"
}

// cortarComMarca corta em maximo caracteres e acrescenta "…" (ErroCapturado.limitar do Java).
func cortarComMarca(texto string, maximo int) string {
	if utf8.RuneCountInString(texto) <= maximo {
		return texto
	}
	return string([]rune(texto)[:maximo]) + "…"
}

var (
	padraoDeEmail = regexp.MustCompile(`[A-Za-z0-9._%+-]+@([A-Za-z0-9.-]+\.[A-Za-z]{2,})`)
	// CNPJ antes do CPF: sem o recuo do Java, a primeira alternativa que casa é a que vale.
	padraoDeDocumento = regexp.MustCompile(`\d{2}\.?\d{3}\.?\d{3}/?\d{4}-?\d{2}|\d{3}\.?\d{3}\.?\d{3}-?\d{2}`)
	segredoNoCaminho  = regexp.MustCompile(`(/convites/)[^/?#]+`)
	naoDigito         = regexp.MustCompile(`\D`)
)

// mascararEmail é o Mascara.email do Java: primeira letra + *** + @domínio.
func mascararEmail(email string) string {
	limpo := strings.TrimSpace(email)
	if limpo == "" {
		return ""
	}
	arroba := strings.Index(limpo, "@")
	if arroba <= 0 {
		return "***"
	}
	primeira, _ := utf8.DecodeRuneInString(limpo)
	return string(primeira) + "***" + limpo[arroba:]
}

func mascararDocumento(documento string) string {
	digitos := naoDigito.ReplaceAllString(documento, "")
	if len(digitos) <= 5 {
		return strings.Repeat("*", len(digitos))
	}
	return digitos[:3] + strings.Repeat("*", len(digitos)-5) + digitos[len(digitos)-2:]
}

// mascarar é o Mascara.texto do Java: e-mails e CPF/CNPJ no meio de um texto.
func mascarar(texto string) string {
	if texto == "" {
		return texto
	}
	texto = padraoDeEmail.ReplaceAllStringFunc(texto, mascararEmail)
	// (?<!\d) e (?!\d) do Java: o documento não pode estar colado em outro dígito.
	achados := padraoDeDocumento.FindAllStringIndex(texto, -1)
	if len(achados) == 0 {
		return texto
	}
	var b strings.Builder
	ultimo := 0
	for _, a := range achados {
		if (a[0] > 0 && digito(texto[a[0]-1])) || (a[1] < len(texto) && digito(texto[a[1]])) {
			continue
		}
		b.WriteString(texto[ultimo:a[0]])
		b.WriteString(mascararDocumento(texto[a[0]:a[1]]))
		ultimo = a[1]
	}
	b.WriteString(texto[ultimo:])
	return b.String()
}

func digito(c byte) bool { return c >= '0' && c <= '9' }

// mascararCaminho esconde o token do link de convite.
func mascararCaminho(caminho string) string {
	return segredoNoCaminho.ReplaceAllString(caminho, "${1}***")
}

// semQueryString corta no primeiro ? ou #.
func semQueryString(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		return u[:i]
	}
	return u
}

func itoa(v int) string { return strconv.Itoa(v) }

// lerJSONDe lê um corpo já lido (com limite próprio de tamanho), com os mesmos erros do web.LerJSON.
func lerJSONDe(corpo []byte, destino any) error {
	if len(bytes.TrimSpace(corpo)) == 0 {
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "O corpo da requisição está vazio.")
	}
	if err := json.Unmarshal(corpo, destino); err != nil {
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
			"O corpo da requisição não é um JSON válido.")
	}
	return web.Validar(destino)
}

// ---------------------------------------------------------------------------------------------------------------
// DynamoDB

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }

func n(v int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(v, 10)}
}

func chave(pk, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(pk), dynamo.SK: s(sk)}
}

// expira é o TTL (segundos) de dias a partir de t.
func expira(t time.Time, dias int) int64 { return t.Add(time.Duration(dias) * 24 * time.Hour).Unix() }

// consultar lê todas as páginas de uma Query, sem os itens vencidos.
func (m *Modulo) consultar(ctx context.Context, in *dynamodb.QueryInput) ([]map[string]types.AttributeValue, error) {
	in.TableName = aws.String(m.tabela)
	agora := m.relogio.Agora().Unix()
	var itens []map[string]types.AttributeValue
	for {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			if v, ok := item[dynamo.ExpiraEm].(*types.AttributeValueMemberN); ok {
				if e, _ := strconv.ParseInt(v.Value, 10, 64); e > 0 && e <= agora {
					continue
				}
			}
			itens = append(itens, item)
		}
		if out.LastEvaluatedKey == nil {
			return itens, nil
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
}

// particao lê os itens de uma partição (com SK entre de e ate, se dados).
func (m *Modulo) particao(ctx context.Context, pk, de, ate string) ([]map[string]types.AttributeValue, error) {
	in := &dynamodb.QueryInput{
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(pk)},
	}
	if de != "" || ate != "" {
		in.KeyConditionExpression = aws.String("PK = :pk AND SK BETWEEN :de AND :ate")
		in.ExpressionAttributeValues[":de"] = s(de)
		in.ExpressionAttributeValues[":ate"] = s(ate)
	}
	return m.consultar(ctx, in)
}

// indice lê uma partição do GSI1.
func (m *Modulo) indice(ctx context.Context, pk string) ([]map[string]types.AttributeValue, error) {
	nome, campo, _ := dynamo.Indice(1)
	return m.consultar(ctx, &dynamodb.QueryInput{
		IndexName:                 aws.String(nome),
		KeyConditionExpression:    aws.String(campo + " = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(pk)},
	})
}

// gravarEmLotes grava os itens em transações de até 100.
func (m *Modulo) gravarEmLotes(ctx context.Context, itens []types.TransactWriteItem) error {
	for len(itens) > 0 {
		lote := itens[:min(100, len(itens))]
		itens = itens[len(lote):]
		if _, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: lote}); err != nil {
			return err
		}
	}
	return nil
}
