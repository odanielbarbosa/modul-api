package estoque

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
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
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// fuso das datas de negócio ("hoje", data do movimento), o mesmo do Java (RelogioConfig.ID_FUSO).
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

var (
	dataMinima = novaData(1900, 1, 1)
	dataMaxima = novaData(2199, 12, 31)
)

// dataAceita é o DataAceita.exigir do Java: 422 COMUM.DATA_FORA_DO_INTERVALO fora de 1900–2199 (zero passa).
func dataAceita(d Data) error {
	if !d.Zero() && (d.Antes(dataMinima) || d.Depois(dataMaxima)) {
		return erros.Novo(erros.RegraDeNegocio, "COMUM.DATA_FORA_DO_INTERVALO", "A data "+d.br()+
			" está fora do intervalo aceito (de 01/01/1900 a 31/12/2199). Confira o ano.")
	}
	return nil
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

// instanteOuNulo: zero = null.
func instanteOuNulo(ms int64) *Instante {
	if ms == 0 {
		return nil
	}
	i := Instante(ms)
	return &i
}

// ---------------------------------------------------------------------------------------------------------------
// Quantidade e dinheiro

// Quantidade em milésimos (a Quantidade do Java: escala 3, NUMERIC(14,3)). No JSON, número com 3 casas (20.000).
// Nada de ponto flutuante.
type Quantidade int64

// maximoDeMilesimos é o Quantidades.MAXIMO do Java (99.999.999.999,999).
const maximoDeMilesimos = 99_999_999_999_999

// MarshalJSON escreve 20.000.
func (q Quantidade) MarshalJSON() ([]byte, error) { return []byte(casasFixas(int64(q), 3)), nil }

// texto é o stripTrailingZeros().toPlainString() do Java: 7.500 → "7.5", 10.000 → "10".
func (q Quantidade) texto() string {
	s := casasFixas(int64(q), 3)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// Dinheiro em centavos (o NUMERIC(15,2) do Java). No JSON, número com 2 casas (38.90).
type Dinheiro int64

// maximoDeCentavos é o Dinheiro.MAXIMO do Java (9.999.999.999.999,99).
const maximoDeCentavos = 999_999_999_999_999

// MarshalJSON escreve 38.90.
func (d Dinheiro) MarshalJSON() ([]byte, error) { return []byte(casasFixas(int64(d), 2)), nil }

// casasFixas escreve n / 10^casas com exatamente essas casas decimais.
func casasFixas(n int64, casas int) string {
	sinal := ""
	if n < 0 {
		sinal, n = "-", -n
	}
	divisor := int64(1)
	for range casas {
		divisor *= 10
	}
	frac := strconv.FormatInt(n%divisor, 10)
	return sinal + strconv.FormatInt(n/divisor, 10) + "." + strings.Repeat("0", casas-len(frac)) + frac
}

// ---------------------------------------------------------------------------------------------------------------
// Decimal da requisição (o BigDecimal do Jackson)

// decimal é um número do corpo como o BigDecimal do Java: os dígitos (sem escala) e a escala, para as regras que
// dependem de como o número veio (casas decimais, toPlainString na mensagem).
type decimal struct {
	digitos *big.Int
	escala  int
}

var numeroDecimal = regexp.MustCompile(`^([+-]?)(\d*)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$`)

// UnmarshalJSON aceita número ou texto numérico (como o Jackson). O null não chega aqui: o campo é *decimal.
func (d *decimal) UnmarshalJSON(b []byte) error {
	texto := string(bytes.TrimSpace(b))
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
	return decimal{digitos: digitos, escala: escala}, true
}

func potencia10(n int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil) }

// casas é a escala sem os zeros do fim (o stripTrailingZeros().scale()).
func (d decimal) casas() int {
	digitos, escala := new(big.Int).Set(d.digitos), d.escala
	if digitos.Sign() == 0 {
		return 0
	}
	dez, resto := big.NewInt(10), new(big.Int)
	for {
		q, r := new(big.Int).QuoRem(digitos, dez, resto)
		if r.Sign() != 0 {
			return escala
		}
		digitos, escala = q, escala-1
	}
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

// escalado devolve o valor com n casas (só chamado depois de conferir que não perde dígito).
func (d decimal) escalado(n int) *big.Int {
	if d.escala <= n {
		return new(big.Int).Mul(d.digitos, potencia10(n-d.escala))
	}
	return new(big.Int).Quo(d.digitos, potencia10(d.escala-n))
}

// dinheiroExato é o Dinheiro.exato do Java: até 2 casas e até o máximo (422 COMUM.DINHEIRO_INVALIDO).
func (d decimal) dinheiroExato() (Dinheiro, error) {
	if d.casas() > 2 {
		return 0, erros.Novo(erros.RegraDeNegocio, "COMUM.DINHEIRO_INVALIDO",
			"Valor monetário com mais de 2 casas decimais: "+d.plano())
	}
	centavos := d.escalado(2)
	if new(big.Int).Abs(centavos).Cmp(big.NewInt(maximoDeCentavos)) > 0 {
		return 0, erros.Novo(erros.RegraDeNegocio, "COMUM.DINHEIRO_INVALIDO",
			"Valor grande demais: o máximo é R$ 9.999.999.999.999,99.")
	}
	return Dinheiro(centavos.Int64()), nil
}

// quantidadeExata é o Quantidades.exata do Java: obrigatória, até 3 casas e até o máximo (422
// ESTOQUE.QUANTIDADE_INVALIDA).
func quantidadeExata(d *decimal, campo string) (Quantidade, error) {
	if d == nil {
		return 0, regra("QUANTIDADE_INVALIDA", campo+" é obrigatória.")
	}
	if d.casas() > 3 {
		return 0, regra("QUANTIDADE_INVALIDA", campo+" admite no máximo 3 casas decimais.")
	}
	milesimos := d.escalado(3)
	if new(big.Int).Abs(milesimos).Cmp(big.NewInt(maximoDeMilesimos)) > 0 {
		return 0, regra("QUANTIDADE_INVALIDA", campo+" grande demais.")
	}
	return Quantidade(milesimos.Int64()), nil
}

// quantidadePositiva é o Quantidades.positiva: como a exata, e maior que zero.
func quantidadePositiva(d *decimal, campo string) (Quantidade, error) {
	q, err := quantidadeExata(d, campo)
	if err == nil && q <= 0 {
		err = regra("QUANTIDADE_INVALIDA", campo+" deve ser maior que zero.")
	}
	return q, err
}

// quantidadeNaoNegativa é o Quantidades.naoNegativa: como a exata, e não negativa.
func quantidadeNaoNegativa(d *decimal, campo string) (Quantidade, error) {
	q, err := quantidadeExata(d, campo)
	if err == nil && q < 0 {
		err = regra("QUANTIDADE_INVALIDA", campo+" não pode ser negativa.")
	}
	return q, err
}

// ---------------------------------------------------------------------------------------------------------------
// Erros

const prefixoDosCodigos = "ESTOQUE."

// regra é um 422 ESTOQUE.<codigo> (DadosInvalidosException do Java).
func regra(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, prefixoDosCodigos+codigo, mensagem)
}

// dadosInvalidos é o 422 ESTOQUE.DADOS_INVALIDOS.
func dadosInvalidos(mensagem string) error { return regra("DADOS_INVALIDOS", mensagem) }

func conflito(codigo, mensagem string) error {
	return erros.Novo(erros.Conflito, prefixoDosCodigos+codigo, mensagem)
}

func naoEncontrado(codigo, mensagem string) error {
	return erros.Novo(erros.NaoEncontrado, prefixoDosCodigos+codigo, mensagem)
}

func erroMaterialNaoEncontrado(id string) error {
	return naoEncontrado("MATERIAL_NAO_ENCONTRADO", "Material "+id+" não existe.")
}

func erroLocalNaoEncontrado(id string) error {
	return naoEncontrado("LOCAL_NAO_ENCONTRADO", "Local "+id+" não existe.")
}

func erroMovimentoNaoEncontrado(id string) error {
	return naoEncontrado("MOVIMENTO_NAO_ENCONTRADO", "Movimento "+id+" não existe.")
}

// requisicaoInvalida é o 400 COMUM.REQUISICAO_INVALIDA do Spring (parâmetro de tipo errado).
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

// UUID do corpo: texto no formato do UUID do Java; outro formato = corpo malformado (o Jackson recusa).
type idJSON string

func (i *idJSON) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	id, err := uuid.Parse(s)
	if err != nil || len(s) != 36 {
		return errors.New("uuid inválido")
	}
	*i = idJSON(id.String())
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

// texto aparado; em branco = vazio (o "busca == null || busca.isBlank() ? null : busca.trim()" do Java).
func (c *consulta) texto(nome string) string { return strings.TrimSpace(c.valores.Get(nome)) }

// uuid lê um UUID opcional; inválido → 400 como o Spring.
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
		c.falhar(requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + c.valores.Get(nome)))
		return nil
	}
	return &b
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

// textoObrigatorio é o Textos.obrigatorio do Java: aparado, em branco → 422 "<campo> é obrigatório.".
func textoObrigatorio(texto, campo string, maximo int) (string, error) {
	if strings.TrimSpace(texto) == "" {
		return "", dadosInvalidos(campo + " é obrigatório.")
	}
	return textoOpcional(&texto, campo, maximo)
}

// textoOpcional é o Textos.opcional: aparado, em branco vira vazio (nulo), com tamanho máximo.
func textoOpcional(texto *string, campo string, maximo int) (string, error) {
	if texto == nil {
		return "", nil
	}
	aparado := strings.TrimSpace(*texto)
	if tamanho(aparado) > maximo {
		return "", dadosInvalidos(campo + " deve ter no máximo " + strconv.Itoa(maximo) + " caracteres.")
	}
	return aparado, nil
}

// contem é a busca "contém" do Java (lower(campo) LIKE %busca%), com o texto já em minúsculas.
func contem(campo, buscaMinuscula string) bool {
	return strings.Contains(strings.ToLower(campo), buscaMinuscula)
}

func nulo(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
