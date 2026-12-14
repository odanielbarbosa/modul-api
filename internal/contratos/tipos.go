package contratos

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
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

// Dinheiro é um valor em centavos (o NUMERIC(15,2) do Java). No JSON, número com 2 casas (100.00). Nada de ponto
// flutuante.
type Dinheiro int64

// maximoDeCentavos é o Dinheiro.MAXIMO do Java (9.999.999.999.999,99).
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

// agrupar põe o ponto de milhar (pt-BR) num inteiro sem sinal.
func agrupar(inteiro string) string {
	var b strings.Builder
	for i, r := range inteiro {
		if i > 0 && (len(inteiro)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// reais é o Formatos.dinheiro do Java: "R$ 1.500,00" (com espaço comum).
func (d Dinheiro) reais() string {
	n := int64(d)
	sinal := ""
	if n < 0 {
		sinal, n = "-", -n
	}
	return sinal + "R$ " + agrupar(strconv.FormatInt(n/100, 10)) + "," + dois(n%100)
}

// ---------------------------------------------------------------------------------------------------------------
// Decimal da requisição (o BigDecimal do Jackson)

// decimal é um número do corpo como o BigDecimal do Java: os dígitos (sem escala) e a escala, para as regras que
// dependem de como o número veio (casas decimais, toPlainString na mensagem).
type decimal struct {
	presente bool
	digitos  *big.Int
	escala   int
}

var numeroDecimal = regexp.MustCompile(`^([+-]?)(\d*)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$`)

// UnmarshalJSON aceita número ou texto numérico (como o Jackson); null = ausente.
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
	lido, ok := lerDecimal(texto)
	if !ok {
		return errors.New("número inválido")
	}
	*d = lido
	return nil
}

func lerDecimal(texto string) (decimal, bool) {
	p := numeroDecimal.FindStringSubmatch(texto)
	if p == nil || p[2]+p[3] == "" {
		return decimal{}, false
	}
	digitos, ok := new(big.Int).SetString(p[2]+p[3], 10)
	if !ok {
		return decimal{}, false
	}
	if p[1] == "-" {
		digitos.Neg(digitos)
	}
	escala := len(p[3])
	if p[4] != "" {
		exp, err := strconv.Atoi(p[4])
		if err != nil || exp > 10_000 || exp < -10_000 {
			return decimal{}, false
		}
		escala -= exp
	}
	return decimal{presente: true, digitos: digitos, escala: escala}, true
}

func (d decimal) sinal() int { return d.digitos.Sign() }

func potencia10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

// semZeros é o stripTrailingZeros: dígitos e escala sem os zeros do fim.
func (d decimal) semZeros() (*big.Int, int) {
	digitos, escala := new(big.Int).Set(d.digitos), d.escala
	if digitos.Sign() == 0 {
		return digitos, 0
	}
	dez, resto := big.NewInt(10), new(big.Int)
	for {
		q, r := new(big.Int).QuoRem(digitos, dez, resto)
		if r.Sign() != 0 {
			return digitos, escala
		}
		digitos, escala = q, escala-1
	}
}

// casas é a escala sem os zeros do fim (negativa = múltiplo de 10).
func (d decimal) casas() int {
	_, escala := d.semZeros()
	return escala
}

// precisao é o número de dígitos sem os zeros do fim (o precision do BigDecimal).
func (d decimal) precisao() int {
	digitos, _ := d.semZeros()
	return len(new(big.Int).Abs(digitos).String())
}

// plano é o toPlainString do Java.
func (d decimal) plano() string {
	abs := new(big.Int).Abs(d.digitos).String()
	sinal := ""
	if d.digitos.Sign() < 0 {
		sinal = "-"
	}
	switch {
	case d.escala <= 0:
		if d.digitos.Sign() == 0 {
			return "0"
		}
		return sinal + abs + strings.Repeat("0", -d.escala)
	case len(abs) > d.escala:
		return sinal + abs[:len(abs)-d.escala] + "." + abs[len(abs)-d.escala:]
	}
	return sinal + "0." + strings.Repeat("0", d.escala-len(abs)) + abs
}

// escalado devolve o valor com n casas exatas (falso se perde dígito).
func (d decimal) escalado(n int) (*big.Int, bool) {
	if d.escala <= n {
		return new(big.Int).Mul(d.digitos, potencia10(n-d.escala)), true
	}
	q, r := new(big.Int).QuoRem(d.digitos, potencia10(d.escala-n), new(big.Int))
	return q, r.Sign() == 0
}

// exato é o Dinheiro.exato do Java: até 2 casas e até o máximo (422 COMUM.DINHEIRO_INVALIDO).
func (d decimal) exato() (Dinheiro, error) {
	if d.casas() > 2 {
		return 0, erros.Novo(erros.RegraDeNegocio, "COMUM.DINHEIRO_INVALIDO",
			"Valor monetário com mais de 2 casas decimais: "+d.plano())
	}
	centavos, _ := d.escalado(2)
	if new(big.Int).Abs(centavos).Cmp(big.NewInt(maximoDeCentavos)) > 0 {
		return 0, erros.Novo(erros.RegraDeNegocio, "COMUM.DINHEIRO_INVALIDO",
			"Valor grande demais: o máximo é R$ 9.999.999.999.999,99.")
	}
	return Dinheiro(centavos.Int64()), nil
}

// ---------------------------------------------------------------------------------------------------------------
// Percentual

// Percentual em décimos de milésimo (4 casas, a coluna NUMERIC(.., 4) do Java): 4.91% = 49100.
type Percentual int64

// MarshalJSON escreve com 4 casas (4.9100), como o BigDecimal lido do banco.
func (p Percentual) MarshalJSON() ([]byte, error) {
	n := int64(p)
	sinal := ""
	if n < 0 {
		sinal, n = "-", -n
	}
	return []byte(sinal + strconv.FormatInt(n/10_000, 10) + "." + quatro(n%10_000)), nil
}

func quatro(n int64) string {
	s := strconv.FormatInt(n, 10)
	return strings.Repeat("0", 4-len(s)) + s
}

// texto é o Formatos.percentual do Java: pt-BR com 2 a 4 casas ("4,90%", "1,2345%", "1.000,00%").
func (p Percentual) texto() string {
	n := int64(p)
	sinal := ""
	if n < 0 {
		sinal, n = "-", -n
	}
	fracao := strings.TrimRight(quatro(n%10_000), "0")
	for len(fracao) < 2 {
		fracao += "0"
	}
	return sinal + agrupar(strconv.FormatInt(n/10_000, 10)) + "," + fracao + "%"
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

// mesBr escreve MM/yyyy.
func (d Data) mesBr() string { return d.t.Format("01/2006") }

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

// MaisAnos é o plusYears (29/02 + 1 ano = 28/02).
func (d Data) MaisAnos(n int) Data { return d.MaisMeses(12 * n) }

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

// diasEntre é o ChronoUnit.DAYS.between.
func diasEntre(a, b Data) int { return int(b.t.Sub(a.t).Hours() / 24) }

var (
	dataMinima = novaData(1900, 1, 1)
	dataMaxima = novaData(2199, 12, 31)
)

// dataAceita é o DataAceita.exigir do Java: 422 COMUM.DATA_FORA_DO_INTERVALO fora de 1900–2199.
func dataAceita(datas ...Data) error {
	for _, d := range datas {
		if !d.Zero() && (d.Antes(dataMinima) || d.Depois(dataMaxima)) {
			return erros.Novo(erros.RegraDeNegocio, "COMUM.DATA_FORA_DO_INTERVALO", "A data "+d.br()+
				" está fora do intervalo aceito (de 01/01/1900 a 31/12/2199). Confira o ano.")
		}
	}
	return nil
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

const prefixoDosCodigos = "CONTRATOS."

// regra é um 422 CONTRATOS.<codigo> (DadosInvalidosException e OperacaoInvalidaException do Java).
func regra(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, prefixoDosCodigos+codigo, mensagem)
}

// dadosInvalidos é o 422 CONTRATOS.DADOS_INVALIDOS.
func dadosInvalidos(mensagem string) error { return regra("DADOS_INVALIDOS", mensagem) }

func naoEncontrado(codigo, mensagem string) error {
	return erros.Novo(erros.NaoEncontrado, prefixoDosCodigos+codigo, mensagem)
}

func erroContratoNaoEncontrado(id string) error {
	return naoEncontrado("CONTRATO_NAO_ENCONTRADO", "Contrato "+id+" não existe.")
}

func erroAnexoNaoEncontrado(id string) error {
	return naoEncontrado("ANEXO_NAO_ENCONTRADO", "Anexo "+id+" não existe.")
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

// sim lê um booleano (true/false; vazio = falso).
func (c *consulta) sim(nome string) bool {
	switch strings.ToLower(strings.TrimSpace(c.valores.Get(nome))) {
	case "", "false":
		return false
	case "true":
		return true
	}
	c.falhar(parametroInvalido(nome + " deve ser true ou false."))
	return false
}

// inteiro lê um número inteiro de minimo a maximo (vazio = 0).
func (c *consulta) inteiro(nome string, minimo, maximo int) int {
	v := strings.TrimSpace(c.valores.Get(nome))
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < minimo || n > maximo {
		c.falhar(parametroInvalido(nome + " deve ser um número inteiro de " + strconv.Itoa(minimo) + " a " +
			strconv.Itoa(maximo) + "."))
		return 0
	}
	return n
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

// paginar recorta a página de uma lista já filtrada e ordenada.
func paginar[T any](todos []T, p Paginacao) Pagina[T] {
	de := min(p.Pagina*p.Tamanho, len(todos))
	ate := min(de+p.Tamanho, len(todos))
	itens := append(make([]T, 0, ate-de), todos[de:ate]...)
	return Pagina[T]{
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

func vazio(s *string) bool { return s == nil || strings.TrimSpace(*s) == "" }

// escapar é o texto do usuário dentro do HTML do e-mail (o escapar do Java).
func escapar(texto string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(texto)
}

// ---------------------------------------------------------------------------------------------------------------
// CPF, CNPJ e e-mail (os do shared do Java)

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

// cpfOuCnpj é o CpfOuCnpj.de do Java: só os dígitos; inválido → 422 COMUM.CPF_OU_CNPJ_INVALIDO.
func cpfOuCnpj(texto string) (string, error) {
	d := somenteDigitos(texto)
	if !cpfValido(d) && !cnpjValido(d) {
		return "", erros.Novo(erros.RegraDeNegocio, "COMUM.CPF_OU_CNPJ_INVALIDO", "CPF ou CNPJ inválido")
	}
	return d, nil
}

var padraoDeEmail = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// emailValido normaliza (sem espaços nas pontas, minúsculo) e confere como o Email do Java.
func emailValido(texto string) (string, bool) {
	e := strings.ToLower(strings.TrimSpace(texto))
	return e, tamanho(e) <= 254 && padraoDeEmail.MatchString(e)
}
