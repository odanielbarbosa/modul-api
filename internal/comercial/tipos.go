package comercial

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// fuso das datas de negócio ("hoje", próximo contato), o mesmo do Java (RelogioConfig.ID_FUSO).
var fuso = carregarFuso()

func carregarFuso() *time.Location {
	l, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		return time.FixedZone("BRT", -3*60*60)
	}
	return l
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

// br escreve dd/MM/yyyy.
func (d Data) br() string { return d.t.Format("02/01/2006") }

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

// MaisDias soma dias.
func (d Data) MaisDias(n int) Data { return Data{d.t.AddDate(0, 0, n)} }

// MenosAnos é o minusYears do LocalDate (29/02 − 1 ano = 28/02).
func (d Data) MenosAnos(n int) Data {
	primeiro := time.Date(d.t.Year()-n, d.t.Month(), 1, 0, 0, 0, 0, time.UTC)
	ultimo := primeiro.AddDate(0, 1, -1).Day()
	return novaData(primeiro.Year(), primeiro.Month(), min(d.t.Day(), ultimo))
}

// Instante é um Instant no JSON (milissegundos desde 1970 por dentro), escrito como o Jackson (ISO_INSTANT): fração
// só quando há, em grupos de 3 dígitos.
type Instante int64

func (i Instante) texto() string {
	t := time.UnixMilli(int64(i)).UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05Z")
	}
	return t.Format("2006-01-02T15:04:05.000Z")
}

// MarshalJSON escreve "2026-12-07T12:00:00Z".
func (i Instante) MarshalJSON() ([]byte, error) { return []byte(`"` + i.texto() + `"`), nil }

// instanteJSON é um Instant opcional no corpo (o Jackson aceita o ISO com fuso); null = ausente.
type instanteJSON struct {
	ms       int64
	presente bool
}

func (i *instanteJSON) UnmarshalJSON(b []byte) error {
	if string(bytes.TrimSpace(b)) == "null" {
		*i = instanteJSON{}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return errors.New("instante inválido")
	}
	*i = instanteJSON{ms: t.UnixMilli(), presente: true}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Erros

const prefixoDosCodigos = "COMERCIAL."

// regra é um 422 COMERCIAL.<codigo> (DadosInvalidosException e LeadsException do Java).
func regra(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, prefixoDosCodigos+codigo, mensagem)
}

// dadosInvalidos é o 422 COMERCIAL.DADOS_INVALIDOS.
func dadosInvalidos(mensagem string) error { return regra("DADOS_INVALIDOS", mensagem) }

func naoEncontrado(codigo, mensagem string) error {
	return erros.Novo(erros.NaoEncontrado, prefixoDosCodigos+codigo, mensagem)
}

func erroLeadNaoEncontrado(id string) error {
	return naoEncontrado("LEAD_NAO_ENCONTRADO", "Empresa rastreada "+id+" não existe.")
}

func erroInteracaoNaoEncontrada(id string) error {
	return naoEncontrado("INTERACAO_NAO_ENCONTRADA", "Interação "+id+" não existe.")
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
// Corpo da requisição

func corpoMalformado() error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
		"O corpo da requisição está malformado ou tem um valor inválido (ex.: uma data que não existe).")
}

// lerCorpo lê o JSON e valida como o @Valid do Java (as tags "validate"), num 400 COMUM.DADOS_INVALIDOS.
func lerCorpo(r *http.Request, destino any) error {
	bruto, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, web.MaximoDoCorpo))
	if err != nil {
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			return erros.Novo(erros.RequisicaoInvalida, "COMUM.CORPO_GRANDE_DEMAIS", "O corpo da requisição é grande demais.")
		}
		return corpoMalformado()
	}
	texto := bytes.TrimSpace(bruto)
	if len(texto) == 0 || string(texto) == "null" {
		return corpoMalformado()
	}
	if err := json.Unmarshal(texto, destino); err != nil {
		return corpoMalformado()
	}
	return web.Validar(destino)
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

// inteiro lê um Integer opcional (vazio = nil); inválido → 400 como o Spring.
func (c *consulta) inteiro(nome string) *int {
	v := strings.TrimSpace(c.valores.Get(nome))
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n > 1<<31-1 || n < -(1<<31) {
		c.falhar(requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + c.valores.Get(nome)))
		return nil
	}
	return &n
}

// data lê um LocalDate opcional (AAAA-MM-DD); inválido → 400 como o Spring.
func (c *consulta) data(nome string) Data {
	v := strings.TrimSpace(c.valores.Get(nome))
	if v == "" {
		return Data{}
	}
	d, ok := lerData(v)
	if !ok {
		c.falhar(requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + c.valores.Get(nome)))
	}
	return d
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

// Pagina é o JSON de toda listagem paginada do Java: {itens, pagina, tamanho, totalItens, totalPaginas}.
type Pagina[T any] struct {
	Itens        []T   `json:"itens"`
	Pagina       int   `json:"pagina"`
	Tamanho      int   `json:"tamanho"`
	TotalItens   int64 `json:"totalItens"`
	TotalPaginas int   `json:"totalPaginas"`
}

// paginar recorta a página de uma lista já filtrada e ordenada, já convertida para a resposta.
func paginar[T, R any](todos []T, p Paginacao, converter func(T) R) Pagina[R] {
	de := min(p.Pagina*p.Tamanho, len(todos))
	ate := min(de+p.Tamanho, len(todos))
	itens := make([]R, 0, ate-de)
	for _, v := range todos[de:ate] {
		itens = append(itens, converter(v))
	}
	return Pagina[R]{
		Itens: itens, Pagina: p.Pagina, Tamanho: p.Tamanho, TotalItens: int64(len(todos)),
		TotalPaginas: (len(todos) + p.Tamanho - 1) / p.Tamanho,
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Texto

// compararTexto é a ordem de texto do Java (lower(campo)): minúsculas caractere a caractere e comparação por code
// point.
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

func comparar(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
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

// cortar é o cortar do EmpresaDaBase: em branco = vazio; sem espaços nas pontas e até o tamanho.
func cortar(texto string, limite int) string {
	t := strings.TrimSpace(texto)
	if tamanho(t) <= limite {
		return t
	}
	var b strings.Builder
	n := 0
	for _, r := range t {
		largura := 1
		if r >= 0x10000 {
			largura = 2
		}
		if n+largura > limite {
			break
		}
		b.WriteRune(r)
		n += largura
	}
	return b.String()
}

func somenteDigitos(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// cnpjValido confere os dígitos verificadores (o Cnpj do shared do Java).
func cnpjValido(d string) bool {
	if len(d) != 14 || strings.Count(d, d[:1]) == len(d) {
		return false
	}
	for _, r := range d {
		if r < '0' || r > '9' {
			return false
		}
	}
	return d[12] == digitoDoCnpj(d, 12) && d[13] == digitoDoCnpj(d, 13)
}

func digitoDoCnpj(d string, n int) byte {
	pesos := []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}[13-n:]
	soma := 0
	for i := 0; i < n; i++ {
		soma += int(d[i]-'0') * pesos[i]
	}
	resto := soma % 11
	if resto < 2 {
		return '0'
	}
	return byte('0' + 11 - resto)
}

// cnpjFormatado escreve 12.345.678/0001-90.
func cnpjFormatado(d string) string {
	if len(d) != 14 {
		return d
	}
	return d[:2] + "." + d[2:5] + "." + d[5:8] + "/" + d[8:12] + "-" + d[12:]
}
