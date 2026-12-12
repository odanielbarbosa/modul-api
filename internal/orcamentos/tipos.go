package orcamentos

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// fuso das datas de negócio (hoje, data do orçamento, fechamento).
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

const formatoDeData = "2006-01-02"

// dataValida diz se o texto é uma data AAAA-MM-DD que existe.
func dataValida(s string) bool {
	_, err := time.Parse(formatoDeData, s)
	return err == nil && len(s) == len(formatoDeData)
}

// diaEm é a data (AAAA-MM-DD) do instante no fuso do negócio.
func diaEm(t time.Time) string { return t.In(fuso).Format(formatoDeData) }

// somarDias soma dias a uma data válida.
func somarDias(dia string, n int) string {
	t, _ := time.Parse(formatoDeData, dia)
	return t.AddDate(0, 0, n).Format(formatoDeData)
}

// instante escreve milissegundos como ISO (UTC).
func instante(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }

// ---------------------------------------------------------------------------------------------------------------
// Dinheiro e quantidade (inteiros: centavos e milésimos; nada de ponto flutuante)

// Dinheiro em centavos; no JSON, número com 2 casas (1500.00).
type Dinheiro int64

// MarshalJSON escreve 1234.50.
func (d Dinheiro) MarshalJSON() ([]byte, error) { return []byte(decimalTexto(int64(d), 2, false)), nil }

// reais escreve "R$ 1.500,00".
func (d Dinheiro) reais() string {
	texto := decimalTexto(int64(d), 2, false)
	sinal := ""
	if strings.HasPrefix(texto, "-") {
		sinal, texto = "-", texto[1:]
	}
	inteiro, frac, _ := strings.Cut(texto, ".")
	var b strings.Builder
	for i, r := range inteiro {
		if i > 0 && (len(inteiro)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	return sinal + "R$ " + b.String() + "," + frac
}

// Quantidade em milésimos; no JSON, número sem os zeros do fim (2.5).
type Quantidade int64

// MarshalJSON escreve 2.5.
func (q Quantidade) MarshalJSON() ([]byte, error) {
	return []byte(decimalTexto(int64(q), 3, true)), nil
}

// decimalTexto escreve um inteiro escalado com as casas (cortando os zeros do fim, se pedido).
func decimalTexto(v int64, casas int, cortarZeros bool) string {
	sinal := ""
	if v < 0 {
		sinal, v = "-", -v
	}
	escala := int64(1)
	for range casas {
		escala *= 10
	}
	frac := strconv.FormatInt(v%escala, 10)
	frac = strings.Repeat("0", casas-len(frac)) + frac
	if cortarZeros {
		frac = strings.TrimRight(frac, "0")
	}
	texto := sinal + strconv.FormatInt(v/escala, 10)
	if frac != "" {
		texto += "." + frac
	}
	return texto
}

var numeroDecimal = regexp.MustCompile(`^(-?)(\d{1,13})(?:\.(\d+))?$`)

// decimal é um número do corpo (número ou texto numérico), guardado como veio para escalar depois.
type decimal struct {
	presente bool
	texto    string
}

// UnmarshalJSON aceita número ou texto numérico; null = ausente.
func (d *decimal) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		*d = decimal{}
		return nil
	}
	texto := string(b)
	if strings.HasPrefix(texto, `"`) {
		if err := json.Unmarshal(b, &texto); err != nil {
			return err
		}
		texto = strings.TrimSpace(texto)
	}
	*d = decimal{presente: true, texto: texto}
	return nil
}

// escalado devolve o valor com as casas (ex.: "12.5" com 2 casas = 1250); falso se não é número ou tem casas demais.
func (d decimal) escalado(casas int) (int64, bool) {
	p := numeroDecimal.FindStringSubmatch(d.texto)
	if p == nil {
		return 0, false
	}
	frac := strings.TrimRight(p[3], "0")
	if len(frac) > casas {
		return 0, false
	}
	frac += strings.Repeat("0", casas-len(frac))
	v, err := strconv.ParseInt(p[2]+frac, 10, 64)
	if err != nil {
		return 0, false
	}
	if p[1] == "-" {
		v = -v
	}
	return v, true
}

// totalDoItem é quantidade (milésimos) × valor unitário (centavos), arredondado meio para longe do zero, como o
// multiplicarDinheiro do front.
func totalDoItem(quantidade, unitario int64) int64 {
	produto := quantidade * unitario
	sinal := int64(1)
	if produto < 0 {
		sinal, produto = -1, -produto
	}
	return sinal * ((produto + 500) / 1000)
}

// ---------------------------------------------------------------------------------------------------------------
// Erros

const prefixoDosCodigos = "ORCAMENTOS."

func regra(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, prefixoDosCodigos+codigo, mensagem)
}

func naoEncontrado() error {
	return erros.Novo(erros.NaoEncontrado, prefixoDosCodigos+"ORCAMENTO_NAO_ENCONTRADO", "Orçamento não encontrado.")
}

// campoInvalido é o 400 COMUM.DADOS_INVALIDOS com o campo (o front põe a mensagem no campo).
func campoInvalido(campo, mensagem string) error {
	return &web.CamposInvalidos{Campos: []erros.CampoInvalido{{Campo: campo, Mensagem: mensagem}}}
}

func requisicaoInvalida(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", mensagem)
}

func parametroInvalido(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.PARAMETRO_INVALIDO", mensagem)
}

// ---------------------------------------------------------------------------------------------------------------
// Corpo e parâmetros

func corpoMalformado() error {
	return requisicaoInvalida("O corpo da requisição está malformado ou tem um valor inválido.")
}

// lerCorpo lê o JSON (campo desconhecido é ignorado) e valida as tags "validate".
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

// idDoCaminho lê um UUID do caminho; inválido → 400.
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

func (c *consulta) texto(nome string) string { return strings.TrimSpace(c.valores.Get(nome)) }

// data lê uma data opcional (AAAA-MM-DD).
func (c *consulta) data(nome string) string {
	v := c.texto(nome)
	if v != "" && !dataValida(v) {
		c.falhar(parametroInvalido("Data inválida em '" + nome + "': use AAAA-MM-DD."))
		return ""
	}
	return v
}

// opcao lê um valor opcional de uma lista (maiúsculo).
func (c *consulta) opcao(nome string, aceitos []string) string {
	v := strings.ToUpper(c.texto(nome))
	if v != "" && !contem(aceitos, v) {
		c.falhar(parametroInvalido(nome + " inválido: " + v + ". Use " + strings.Join(aceitos, ", ") + "."))
		return ""
	}
	return v
}

// Paginacao é a página pedida (?pagina=0&tamanho=20&ordenar=campo,asc|desc).
type Paginacao struct {
	Pagina, Tamanho int
	Campo           string
	Decrescente     bool
}

const (
	tamanhoPadrao = 20
	tamanhoMaximo = 100
)

func (c *consulta) paginacao(ordenaveis []string, padrao string) Paginacao {
	p := Paginacao{Tamanho: tamanhoPadrao}
	if v := c.texto("pagina"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 10_000 {
			c.falhar(parametroInvalido("pagina deve ser um número de 0 a 10000."))
			return p
		}
		p.Pagina = n
	}
	if v := c.texto("tamanho"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			c.falhar(parametroInvalido("tamanho deve ser um número maior que zero."))
			return p
		}
		p.Tamanho = min(n, tamanhoMaximo)
	}
	ordenar := c.texto("ordenar")
	if ordenar == "" {
		ordenar = padrao
	}
	campo, direcao, _ := strings.Cut(ordenar, ",")
	direcao = strings.ToLower(strings.TrimSpace(direcao))
	p.Campo, p.Decrescente = strings.TrimSpace(campo), direcao == "desc"
	if !contem(ordenaveis, p.Campo) || (direcao != "" && direcao != "asc" && direcao != "desc") {
		c.falhar(parametroInvalido("ordenar deve ser campo,asc|desc. Campos: " + strings.Join(ordenaveis, ", ") + "."))
	}
	return p
}

// Pagina é o JSON de toda listagem paginada: {itens, pagina, tamanho, totalItens, totalPaginas}.
type Pagina[T any] struct {
	Itens        []T   `json:"itens"`
	Pagina       int   `json:"pagina"`
	Tamanho      int   `json:"tamanho"`
	TotalItens   int64 `json:"totalItens"`
	TotalPaginas int   `json:"totalPaginas"`
}

func paginar[T, R any](todos []T, p Paginacao, converter func(T) R) Pagina[R] {
	de := min(p.Pagina*p.Tamanho, len(todos))
	ate := min(de+p.Tamanho, len(todos))
	itens := make([]R, 0, ate-de)
	for _, v := range todos[de:ate] {
		itens = append(itens, converter(v))
	}
	return Pagina[R]{Itens: itens, Pagina: p.Pagina, Tamanho: p.Tamanho, TotalItens: int64(len(todos)),
		TotalPaginas: (len(todos) + p.Tamanho - 1) / p.Tamanho}
}

// ---------------------------------------------------------------------------------------------------------------
// Texto e documentos

func contem(lista []string, v string) bool {
	for _, x := range lista {
		if x == v {
			return true
		}
	}
	return false
}

// tamanho conta caracteres.
func tamanho(s string) int { return utf8.RuneCountInString(s) }

// semAcento devolve o texto em minúsculas e sem acento, para buscar e comparar nomes.
func semAcento(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case strings.ContainsRune("áàâãä", r):
			r = 'a'
		case strings.ContainsRune("éèêë", r):
			r = 'e'
		case strings.ContainsRune("íìîï", r):
			r = 'i'
		case strings.ContainsRune("óòôõö", r):
			r = 'o'
		case strings.ContainsRune("úùûü", r):
			r = 'u'
		case r == 'ç':
			r = 'c'
		}
		if unicode.IsPrint(r) {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func somenteDigitos(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func repetido(d string) bool { return strings.Count(d, d[:1]) == len(d) }

func cpfValido(d string) bool {
	if len(d) != 11 || repetido(d) {
		return false
	}
	digito := func(n int) byte {
		soma := 0
		for i := 0; i < n; i++ {
			soma += int(d[i]-'0') * (n + 1 - i)
		}
		resto := (soma * 10) % 11
		if resto == 10 {
			resto = 0
		}
		return byte('0' + resto)
	}
	return d[9] == digito(9) && d[10] == digito(10)
}

func cnpjValido(d string) bool {
	if len(d) != 14 || repetido(d) {
		return false
	}
	digito := func(n int) byte {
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
	return d[12] == digito(12) && d[13] == digito(13)
}

// documentoFormatado escreve CPF (000.000.000-00) ou CNPJ (00.000.000/0000-00).
func documentoFormatado(d string) string {
	switch len(d) {
	case 11:
		return d[:3] + "." + d[3:6] + "." + d[6:9] + "-" + d[9:]
	case 14:
		return d[:2] + "." + d[2:5] + "." + d[5:8] + "/" + d[8:12] + "-" + d[12:]
	}
	return d
}

var padraoDeEmail = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// emailValido normaliza (sem espaços nas pontas, minúsculo) e confere.
func emailValido(texto string) (string, bool) {
	e := strings.ToLower(strings.TrimSpace(texto))
	return e, tamanho(e) <= 254 && padraoDeEmail.MatchString(e)
}
