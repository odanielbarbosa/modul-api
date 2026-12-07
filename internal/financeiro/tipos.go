package financeiro

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// fuso das datas de negócio ("hoje", vencimento), o mesmo do Java (RelogioConfig.ID_FUSO).
var fuso = carregarFuso()

func carregarFuso() *time.Location {
	l, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		return time.FixedZone("BRT", -3*60*60)
	}
	return l
}

// ---------------------------------------------------------------------------------------------------------------
// Dinheiro

// Dinheiro é um valor em centavos (o NUMERIC(15,2) do Java). No JSON, número com 2 casas, como o BigDecimal com
// escala 2 do Java (100.00, -5.30). Nada de ponto flutuante.
type Dinheiro int64

// maximoDeCentavos é o maior valor de um NUMERIC(15,2).
const maximoDeCentavos = 999_999_999_999_999

// MarshalJSON escreve 1234.50.
func (d Dinheiro) MarshalJSON() ([]byte, error) { return []byte(d.texto()), nil }

func (d Dinheiro) texto() string {
	n := int64(d)
	sinal := ""
	if n < 0 {
		sinal, n = "-", -n
	}
	return sinal + strconv.FormatInt(n/100, 10) + "." + dois(n%100)
}

func dois(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

// reais formata como o NumberFormat de moeda do Java em pt-BR: "R$ 1.234,56" (com espaço não separável).
func (d Dinheiro) reais() string {
	n := int64(d)
	sinal := ""
	if n < 0 {
		sinal, n = "-", -n
	}
	inteiro := strconv.FormatInt(n/100, 10)
	var b strings.Builder
	for i, r := range inteiro {
		if i > 0 && (len(inteiro)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	return sinal + "R$ " + b.String() + "," + dois(n%100)
}

// planilha escreve com vírgula decimal (1234,50), como o toPlainString do Java com '.' trocado por ','.
func (d Dinheiro) planilha() string { return strings.Replace(d.texto(), ".", ",", 1) }

// valorInformado é um BigDecimal da requisição: guarda o sinal do valor como veio (para o @Positive) e o valor
// arredondado para centavos, meio para cima (o Dinheiro.de do Java: 10,555 vira 10,56).
type valorInformado struct {
	presente bool
	sinal    int
	centavos Dinheiro
	grande   bool
}

// UnmarshalJSON aceita número ou texto numérico (como o Jackson); null = ausente.
func (v *valorInformado) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		*v = valorInformado{}
		return nil
	}
	texto := string(b)
	if strings.HasPrefix(texto, `"`) {
		if err := json.Unmarshal(b, &texto); err != nil {
			return err
		}
		texto = strings.TrimSpace(texto)
	}
	r, ok := new(big.Rat).SetString(texto)
	if !ok || strings.ContainsAny(texto, "/") {
		return errors.New("valor monetário inválido")
	}
	*v = valorInformado{presente: true, sinal: r.Sign()}
	cem := new(big.Rat).Mul(r, big.NewRat(100, 1))
	abs := new(big.Rat).Abs(cem)
	// meio para cima (HALF_UP: o meio vai para longe do zero)
	q, resto := new(big.Int).QuoRem(abs.Num(), abs.Denom(), new(big.Int))
	if new(big.Int).Mul(resto, big.NewInt(2)).Cmp(abs.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() || q.Int64() > maximoDeCentavos {
		v.grande = true
		return nil
	}
	c := q.Int64()
	if cem.Sign() < 0 {
		c = -c
	}
	v.centavos = Dinheiro(c)
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Datas

// Data é um LocalDate: dia sem hora (meia-noite UTC por dentro). No JSON, "2026-12-07"; o valor zero é null.
type Data struct{ t time.Time }

const formatoDeData = "2006-01-02"

func novaData(ano int, mes time.Month, dia int) Data {
	return Data{time.Date(ano, mes, dia, 0, 0, 0, 0, time.UTC)}
}

// lerData lê "2026-12-07" (o ISO do LocalDate; outra forma é inválida).
func lerData(s string) (Data, bool) {
	t, err := time.Parse(formatoDeData, s)
	if err != nil || len(s) != len(formatoDeData) {
		return Data{}, false
	}
	return Data{t}, true
}

// dataGravada lê a data guardada no item (vazia = zero).
func dataGravada(s string) Data {
	d, _ := lerData(s)
	return d
}

// hojeEm é a data de hoje no fuso do negócio.
func hojeEm(agora time.Time) Data {
	l := agora.In(fuso)
	return novaData(l.Year(), l.Month(), l.Day())
}

// Zero diz se a data está vazia.
func (d Data) Zero() bool { return d.t.IsZero() }

func (d Data) String() string {
	if d.Zero() {
		return ""
	}
	return d.t.Format(formatoDeData)
}

// MarshalJSON escreve "2026-12-07" ou null.
func (d Data) MarshalJSON() ([]byte, error) {
	if d.Zero() {
		return []byte("null"), nil
	}
	return []byte(`"` + d.String() + `"`), nil
}

// UnmarshalJSON lê "2026-12-07" ou null.
func (d *Data) UnmarshalJSON(b []byte) error {
	if string(bytes.TrimSpace(b)) == "null" {
		*d = Data{}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	lida, ok := lerData(s)
	if !ok {
		return errors.New("data inválida")
	}
	*d = lida
	return nil
}

// Antes diz se d vem antes de o.
func (d Data) Antes(o Data) bool { return d.t.Before(o.t) }

// Depois diz se d vem depois de o.
func (d Data) Depois(o Data) bool { return d.t.After(o.t) }

// Igual diz se é o mesmo dia.
func (d Data) Igual(o Data) bool { return d.t.Equal(o.t) }

// Ano da data.
func (d Data) Ano() int { return d.t.Year() }

// Mes da data.
func (d Data) Mes() time.Month { return d.t.Month() }

// Dia do mês.
func (d Data) Dia() int { return d.t.Day() }

// MaisDias soma dias.
func (d Data) MaisDias(n int) Data { return Data{d.t.AddDate(0, 0, n)} }

// MaisMeses soma meses como o LocalDate.plusMonths: no mês mais curto, o último dia (31/01 + 1 = 28/02).
func (d Data) MaisMeses(n int) Data {
	primeiro := time.Date(d.Ano(), d.Mes(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, n, 0)
	return novaData(primeiro.Year(), primeiro.Month(), min(d.Dia(), diasNoMes(primeiro.Year(), primeiro.Month())))
}

// PrimeiroDoMes é o dia 1 do mês da data.
func (d Data) PrimeiroDoMes() Data { return novaData(d.Ano(), d.Mes(), 1) }

// UltimoDoMes é o último dia do mês da data.
func (d Data) UltimoDoMes() Data { return novaData(d.Ano(), d.Mes(), diasNoMes(d.Ano(), d.Mes())) }

func diasNoMes(ano int, mes time.Month) int {
	return time.Date(ano, mes+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// anosEntre é o ChronoUnit.YEARS.between do Java: anos completos de a até b (negativo se b vem antes).
func anosEntre(a, b Data) int {
	anos := b.Ano() - a.Ano()
	if anos > 0 && (b.Mes() < a.Mes() || (b.Mes() == a.Mes() && b.Dia() < a.Dia())) {
		anos--
	} else if anos < 0 && (b.Mes() > a.Mes() || (b.Mes() == a.Mes() && b.Dia() > a.Dia())) {
		anos++
	}
	return anos
}

// instante escreve um Instant como o Jackson (ISO_INSTANT): fração só quando há, em grupos de 3 dígitos.
func instante(ms int64) string {
	t := time.UnixMilli(ms).UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05Z")
	}
	return t.Format("2006-01-02T15:04:05.000Z")
}

// Instante é um Instant no JSON (milissegundos desde 1970 por dentro).
type Instante int64

// MarshalJSON escreve "2026-12-07T12:00:00Z".
func (i Instante) MarshalJSON() ([]byte, error) { return []byte(`"` + instante(int64(i)) + `"`), nil }

// ---------------------------------------------------------------------------------------------------------------
// Erros

const prefixoDosCodigos = "GESTAO_FINANCEIRA."

// regra é um 422 GESTAO_FINANCEIRA.<codigo>.
func regra(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, prefixoDosCodigos+codigo, mensagem)
}

// dadosInvalidos é o 422 GESTAO_FINANCEIRA.DADOS_INVALIDOS.
func dadosInvalidos(mensagem string) error { return regra("DADOS_INVALIDOS", mensagem) }

func naoEncontrado(codigo, mensagem string) error {
	return erros.Novo(erros.NaoEncontrado, prefixoDosCodigos+codigo, mensagem)
}

func conflito(codigo, mensagem string) error {
	return erros.Novo(erros.Conflito, prefixoDosCodigos+codigo, mensagem)
}

// requisicaoInvalida é o 400 COMUM.REQUISICAO_INVALIDA do Spring (parâmetro faltando ou de tipo errado).
func requisicaoInvalida(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", mensagem)
}

func parametroInvalido(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.PARAMETRO_INVALIDO", mensagem)
}

// exigirVersao é o VersaoDesatualizadaException.exigir do Java: versão informada e diferente da atual → 409.
func exigirVersao(informada *int64, atual int64) error {
	if informada != nil && *informada != atual {
		return erros.VersaoDesatualizada
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Parâmetros da requisição

// idDoCaminho lê um UUID do caminho; inválido → 400, como o Spring.
func idDoCaminho(r *http.Request, nome string) (string, error) {
	v := r.PathValue(nome)
	id, err := uuid.Parse(v)
	if err != nil || len(v) != 36 {
		return "", requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + v)
	}
	return id.String(), nil
}

// consulta lê a query string, guardando o primeiro erro.
type consulta struct {
	valores url.Values
	err     error
}

func lerConsulta(r *http.Request) *consulta { return &consulta{valores: r.URL.Query()} }

func (c *consulta) falhar(err error) {
	if c.err == nil {
		c.err = err
	}
}

func (c *consulta) texto(nome string) string { return c.valores.Get(nome) }

func (c *consulta) data(nome string, obrigatoria bool) Data {
	v := c.valores.Get(nome)
	if v == "" {
		if obrigatoria {
			c.falhar(requisicaoInvalida("Parâmetro obrigatório ausente: '" + nome + "'."))
		}
		return Data{}
	}
	d, ok := lerData(v)
	if !ok {
		c.falhar(requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + v))
	}
	return d
}

func (c *consulta) uuid(nome string) string {
	v := c.valores.Get(nome)
	if v == "" {
		return ""
	}
	id, err := uuid.Parse(v)
	if err != nil || len(v) != 36 {
		c.falhar(requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + v))
		return ""
	}
	return id.String()
}

// booleano lê como o Spring: true/on/yes/1 e false/off/no/0; ausente = nil.
func (c *consulta) booleano(nome string) *bool {
	v := strings.ToLower(strings.TrimSpace(c.valores.Get(nome)))
	if v == "" {
		return nil
	}
	var b bool
	switch v {
	case "true", "on", "yes", "1":
		b = true
	case "false", "off", "no", "0":
	default:
		c.falhar(requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + v))
		return nil
	}
	return &b
}

// Paginacao é a página pedida (?pagina=0&tamanho=20&ordenar=campo,asc|desc), igual ao @PaginacaoParams do Java.
type Paginacao struct {
	Pagina, Tamanho int
	Campo           string
	Decrescente     bool
}

const (
	tamanhoPadrao = 20
	tamanhoMaximo = 100
	paginaMaxima  = 10_000
)

func (c *consulta) paginacao(ordenaveis []string, padrao string) Paginacao {
	if c.err != nil {
		return Paginacao{}
	}
	p := Paginacao{Tamanho: tamanhoPadrao}
	inteiro := func(nome string, valor *int) bool {
		v := strings.TrimSpace(c.valores.Get(nome))
		if v == "" {
			return true
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			c.falhar(parametroInvalido(nome + " deve ser um número inteiro."))
			return false
		}
		*valor = n
		return true
	}
	if !inteiro("pagina", &p.Pagina) {
		return p
	}
	if p.Pagina < 0 || p.Pagina > paginaMaxima {
		c.falhar(parametroInvalido("pagina deve estar entre 0 e " + strconv.Itoa(paginaMaxima) + "."))
		return p
	}
	if !inteiro("tamanho", &p.Tamanho) {
		return p
	}
	if p.Tamanho < 1 {
		c.falhar(parametroInvalido("tamanho deve ser maior ou igual a 1."))
		return p
	}
	p.Tamanho = min(p.Tamanho, tamanhoMaximo)
	ordenar := c.valores.Get("ordenar")
	if strings.TrimSpace(ordenar) == "" {
		ordenar = padrao
	}
	partes := strings.Split(ordenar, ",")
	if len(partes) > 2 || strings.TrimSpace(partes[0]) == "" {
		c.falhar(parametroInvalido("ordenar deve ser 'campo' ou 'campo,asc|desc'."))
		return p
	}
	direcao := "ASC"
	if len(partes) == 2 {
		direcao = strings.ToUpper(strings.TrimSpace(partes[1]))
	}
	if direcao != "ASC" && direcao != "DESC" {
		c.falhar(parametroInvalido("Direção de ordenação inválida: use asc ou desc."))
		return p
	}
	p.Campo = strings.TrimSpace(partes[0])
	p.Decrescente = direcao == "DESC"
	valido := false
	for _, o := range ordenaveis {
		valido = valido || o == p.Campo
	}
	if !valido {
		c.falhar(parametroInvalido("Não é possível ordenar por '" + p.Campo + "'. Campos aceitos: " +
			strings.Join(ordenaveis, ", ") + "."))
	}
	return p
}

func (p Paginacao) deslocamento() int { return p.Pagina * p.Tamanho }

// Pagina é o JSON de toda listagem paginada do Java: {itens, pagina, tamanho, totalItens, totalPaginas}.
type Pagina[T any] struct {
	Itens        []T   `json:"itens"`
	Pagina       int   `json:"pagina"`
	Tamanho      int   `json:"tamanho"`
	TotalItens   int64 `json:"totalItens"`
	TotalPaginas int   `json:"totalPaginas"`
}

// paginar recorta a página de uma lista já filtrada e ordenada.
func paginar[T any](todos []T, p Paginacao) Pagina[T] {
	de := min(p.deslocamento(), len(todos))
	ate := min(de+p.Tamanho, len(todos))
	itens := append(make([]T, 0, ate-de), todos[de:ate]...)
	return Pagina[T]{
		Itens: itens, Pagina: p.Pagina, Tamanho: p.Tamanho, TotalItens: int64(len(todos)),
		TotalPaginas: (len(todos) + p.Tamanho - 1) / p.Tamanho,
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Texto

// compararTexto é a ordem de texto do Java (lower(campo) COLLATE ucs_basic): minúsculas caractere a caractere e
// comparação por code point.
func compararTexto(a, b string) int {
	for a != "" && b != "" {
		ra, na := utf8.DecodeRuneInString(a)
		rb, nb := utf8.DecodeRuneInString(b)
		ra, rb = unicode.ToLower(ra), unicode.ToLower(rb)
		if ra != rb {
			if ra < rb {
				return -1
			}
			return 1
		}
		a, b = a[na:], b[nb:]
	}
	switch {
	case a == "" && b == "":
		return 0
	case a == "":
		return -1
	}
	return 1
}

// chaveDeNome é o nome sem diferenciar maiúsculas (a regra do índice único lower(nome) do Java).
func chaveDeNome(nome string) string { return strings.ToLower(nome) }

// espacosUnicos troca sequências de espaço por um espaço só e tira as pontas.
func espacosUnicos(s string) string { return strings.Join(strings.Fields(s), " ") }

// vazioNulo devolve nil para texto em branco e o texto sem as pontas para o resto.
func vazioNulo(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	t := strings.TrimSpace(*s)
	return &t
}

// tamanho conta como o String.length do Java (unidades UTF-16).
func tamanho(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}
