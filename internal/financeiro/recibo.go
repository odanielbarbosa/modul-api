package financeiro

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Recibo em PDF de uma conta paga (GET /contas/{id}/recibo). Na receita, quem dá o recibo é a empresa e quem pagou
// é o cliente; na despesa, quem dá é o fornecedor (para ele assinar) e quem pagou é a empresa. O PDF sai daqui, sem
// biblioteca: uma página A4 com as fontes padrão do PDF (Helvetica, WinAnsi), o que basta para texto com acento.

// DadosDaEmpresa é o que o recibo mostra da empresa (dono: módulo plataforma).
type DadosDaEmpresa struct {
	RazaoSocial  string
	NomeFantasia string
	Cnpj         string
	Telefone     string
	Endereco     string
	Cidade       string
}

// Empresas busca os dados da empresa para o recibo. Sem a plataforma ligada (SemEmpresas), o recibo sai sem eles.
type Empresas interface {
	Dados(ctx context.Context, e tenant.EmpresaID) (DadosDaEmpresa, bool, error)
}

// SemEmpresas não conhece nenhuma.
type SemEmpresas struct{}

// Dados nunca acha.
func (SemEmpresas) Dados(context.Context, tenant.EmpresaID) (DadosDaEmpresa, bool, error) {
	return DadosDaEmpresa{}, false, nil
}

type parteDoRecibo struct {
	nome      string
	documento string
	linhas    []string
}

func (m *Modulo) reciboDaConta(w http.ResponseWriter, r *http.Request) error {
	e, ctx := empresa(r), r.Context()
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	c, ok, err := m.conta(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return naoEncontrado("CONTA_NAO_ENCONTRADA", "Conta não encontrada: "+id)
	}
	if c.Situacao != Pago || c.ehFatura() {
		return regra("CONTA_NAO_PAGA", "Só uma conta paga tem recibo.")
	}
	dados, _, err := m.empresas.Dados(ctx, e)
	if err != nil {
		return err
	}
	daEmpresa := parteDoRecibo{nome: dados.RazaoSocial, documento: documentoBr(dados.Cnpj)}
	if dados.NomeFantasia != "" && dados.NomeFantasia != dados.RazaoSocial {
		daEmpresa.linhas = append(daEmpresa.linhas, dados.NomeFantasia)
	}
	for _, l := range []string{dados.Endereco, telefoneBr(dados.Telefone)} {
		if l != "" {
			daEmpresa.linhas = append(daEmpresa.linhas, l)
		}
	}
	outro := parteDoRecibo{nome: c.FornecedorOuClienteNome}
	if c.FornecedorOuClienteID != "" {
		f, achou, err := m.fornecedorOuCliente(ctx, e, c.FornecedorOuClienteID)
		if err != nil {
			return err
		}
		if achou {
			outro.nome, outro.documento = f.Nome, documentoBr(f.Documento)
		}
	}
	emitente, pagador := daEmpresa, outro
	if c.Tipo == Despesa {
		emitente, pagador = outro, daEmpresa
	}
	pdf := documentoDoRecibo(c, emitente, pagador, dados.Cidade)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="recibo-`+strconv.FormatInt(c.Numero, 10)+`.pdf"`)
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(pdf)
	return err
}

// documentoDoRecibo monta as linhas do recibo e o PDF.
func documentoDoRecibo(c Conta, emitente, pagador parteDoRecibo, cidade string) []byte {
	p := &paginaPDF{}
	valor := c.liquido()
	p.texto(56, 780, 20, true, "RECIBO")
	p.textoADireita(539, 780, 20, true, reaisBr(valor))
	p.texto(56, 760, 10, false, "Nº "+strconv.FormatInt(c.Numero, 10))
	y := 724.0
	if emitente.nome != "" {
		p.texto(56, y, 12, true, emitente.nome)
		y -= 15
		if emitente.documento != "" {
			p.texto(56, y, 10, false, emitente.documento)
			y -= 13
		}
		for _, l := range emitente.linhas {
			p.texto(56, y, 10, false, l)
			y -= 13
		}
	}
	p.linha(56, y-6, 539, y-6)
	y -= 34
	nomeDoPagador := pagador.nome
	if nomeDoPagador == "" {
		nomeDoPagador = "(pagador não informado)"
	}
	if pagador.documento != "" {
		nomeDoPagador += ", " + pagador.documento
	}
	verbo := "Recebemos de "
	if c.Tipo == Despesa {
		verbo = "Recebi de "
	}
	corpo := verbo + nomeDoPagador + " a importância de " + reaisBr(valor) + " (" + porExtenso(valor) +
		"), referente a " + strings.TrimSpace(c.Descricao) + "."
	for _, l := range quebrar(corpo, 88) {
		p.texto(56, y, 11, false, l)
		y -= 17
	}
	y -= 12
	data, _ := lerData(c.DataPagamento)
	p.texto(56, y, 11, false, "Data do pagamento: "+dataBr(data))
	y -= 17
	if forma := nomesDasFormas[c.FormaDePagamento]; forma != "" {
		p.texto(56, y, 11, false, "Forma de pagamento: "+forma)
		y -= 17
	}
	y -= 50
	local := dataPorExtenso(data)
	if cidade != "" {
		local = cidade + ", " + local
	}
	p.texto(56, y, 11, false, local+".")
	y -= 70
	p.linha(170, y, 425, y)
	if emitente.nome != "" {
		p.textoCentrado(297.5, y-14, 10, false, emitente.nome)
	}
	return p.pdf()
}

// ---------------------------------------------------------------------------------------------------------------
// PDF mínimo: uma página A4 (595 × 842 pt), Helvetica e Helvetica-Bold em WinAnsi.

type paginaPDF struct{ conteudo bytes.Buffer }

func (p *paginaPDF) texto(x, y, tamanho float64, negrito bool, s string) {
	fonte := "F1"
	if negrito {
		fonte = "F2"
	}
	fmt.Fprintf(&p.conteudo, "BT /%s %.1f Tf %.2f %.2f Td (%s) Tj ET\n", fonte, tamanho, x, y, textoPDF(s))
}

// textoADireita e textoCentrado estimam a largura pela média da Helvetica (0,5 do tamanho): basta para um recibo.
func (p *paginaPDF) textoADireita(x, y, tamanho float64, negrito bool, s string) {
	p.texto(x-largura(s, tamanho, negrito), y, tamanho, negrito, s)
}

func (p *paginaPDF) textoCentrado(x, y, tamanho float64, negrito bool, s string) {
	p.texto(x-largura(s, tamanho, negrito)/2, y, tamanho, negrito, s)
}

func largura(s string, tamanho float64, negrito bool) float64 {
	media := 0.5
	if negrito {
		media = 0.56
	}
	return float64(len([]rune(s))) * tamanho * media
}

func (p *paginaPDF) linha(x1, y1, x2, y2 float64) {
	fmt.Fprintf(&p.conteudo, "0.5 w %.2f %.2f m %.2f %.2f l S\n", x1, y1, x2, y2)
}

func (p *paginaPDF) pdf() []byte {
	conteudo := p.conteudo.Bytes()
	objetos := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 4 0 R /F2 5 0 R >> >> /Contents 6 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(conteudo), conteudo),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n%\xe2\xe3\xcf\xd3\n")
	posicoes := make([]int, len(objetos))
	for i, o := range objetos {
		posicoes[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objetos)+1)
	for _, pos := range posicoes {
		fmt.Fprintf(&b, "%010d 00000 n \n", pos)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objetos)+1, xref)
	return b.Bytes()
}

// textoPDF passa o texto para WinAnsi (Latin-1 cobre o português) e escapa os parênteses e a barra.
func textoPDF(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '(' || r == ')' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '–' || r == '—':
			b.WriteByte('-')
		case r == 'º':
			b.WriteByte(0xBA)
		case r >= 32 && r < 127:
			b.WriteRune(r)
		case r >= 160 && r <= 255:
			fmt.Fprintf(&b, "\\%03o", r)
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

func quebrar(texto string, colunas int) []string {
	var linhas []string
	atual := ""
	for _, palavra := range strings.Fields(texto) {
		if atual != "" && len([]rune(atual))+1+len([]rune(palavra)) > colunas {
			linhas = append(linhas, atual)
			atual = palavra
			continue
		}
		if atual != "" {
			atual += " "
		}
		atual += palavra
	}
	if atual != "" {
		linhas = append(linhas, atual)
	}
	return linhas
}

// ---------------------------------------------------------------------------------------------------------------
// Formatos brasileiros

// reaisBr escreve R$ 1.234,50.
func reaisBr(d Dinheiro) string {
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
	return sinal + "R$ " + b.String() + "," + dois(n%100)
}

var mesesPorExtenso = []string{"janeiro", "fevereiro", "março", "abril", "maio", "junho", "julho", "agosto",
	"setembro", "outubro", "novembro", "dezembro"}

// dataPorExtenso escreve 5 de dezembro de 2026.
func dataPorExtenso(d Data) string {
	if d.t.IsZero() {
		return ""
	}
	return strconv.Itoa(d.t.Day()) + " de " + mesesPorExtenso[d.t.Month()-1] + " de " + strconv.Itoa(d.t.Year())
}

func documentoBr(doc string) string {
	d := soDigitos(doc)
	switch len(d) {
	case 11:
		return "CPF " + d[0:3] + "." + d[3:6] + "." + d[6:9] + "-" + d[9:]
	case 14:
		return "CNPJ " + d[0:2] + "." + d[2:5] + "." + d[5:8] + "/" + d[8:12] + "-" + d[12:]
	}
	return ""
}

func telefoneBr(tel string) string {
	d := soDigitos(tel)
	switch len(d) {
	case 10:
		return "Telefone (" + d[0:2] + ") " + d[2:6] + "-" + d[6:]
	case 11:
		return "Telefone (" + d[0:2] + ") " + d[2:7] + "-" + d[7:]
	}
	return ""
}

func soDigitos(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ---------------------------------------------------------------------------------------------------------------
// Valor por extenso

var (
	unidades = []string{"", "um", "dois", "três", "quatro", "cinco", "seis", "sete", "oito", "nove", "dez", "onze",
		"doze", "treze", "quatorze", "quinze", "dezesseis", "dezessete", "dezoito", "dezenove"}
	dezenas  = []string{"", "", "vinte", "trinta", "quarenta", "cinquenta", "sessenta", "setenta", "oitenta", "noventa"}
	centenas = []string{"", "cento", "duzentos", "trezentos", "quatrocentos", "quinhentos", "seiscentos", "setecentos",
		"oitocentos", "novecentos"}
	escalas = [][2]string{{"", ""}, {"mil", "mil"}, {"milhão", "milhões"}, {"bilhão", "bilhões"}, {"trilhão", "trilhões"}}
)

// ateMil escreve de 1 a 999.
func ateMil(n int64) string {
	if n == 100 {
		return "cem"
	}
	var partes []string
	if c := n / 100; c > 0 {
		partes = append(partes, centenas[c])
	}
	if r := n % 100; r > 0 {
		if r < 20 {
			partes = append(partes, unidades[r])
		} else {
			partes = append(partes, dezenas[r/10])
			if r%10 > 0 {
				partes = append(partes, unidades[r%10])
			}
		}
	}
	return strings.Join(partes, " e ")
}

// inteiroPorExtenso escreve um número inteiro positivo ("mil e duzentos", "dois milhões, trezentos mil e um").
func inteiroPorExtenso(n int64) string {
	if n == 0 {
		return "zero"
	}
	var grupos []int64
	for v := n; v > 0; v /= 1000 {
		grupos = append(grupos, v%1000)
	}
	var partes []string
	var valores []int64
	for i := len(grupos) - 1; i >= 0; i-- {
		g := grupos[i]
		if g == 0 {
			continue
		}
		var texto string
		switch {
		case i == 1 && g == 1:
			texto = "mil"
		case i == 0:
			texto = ateMil(g)
		default:
			nome := escalas[i][1]
			if g == 1 {
				nome = escalas[i][0]
			}
			texto = ateMil(g) + " " + nome
		}
		partes = append(partes, texto)
		valores = append(valores, g)
	}
	// Antes da última parte, "e" quando ela é menor que 100 ou centena redonda ("mil e quinhentos", "um milhão e
	// quinhentos mil"); senão, só o espaço ("mil duzentos e trinta"). Entre as outras, vírgula.
	resultado := partes[0]
	for i := 1; i < len(partes); i++ {
		switch {
		case i < len(partes)-1:
			resultado += ", " + partes[i]
		case valores[i] < 100 || valores[i]%100 == 0:
			resultado += " e " + partes[i]
		default:
			resultado += " " + partes[i]
		}
	}
	return resultado
}

// porExtenso escreve o valor em reais: "mil e quinhentos reais", "um real e cinco centavos", "um milhão de reais".
func porExtenso(d Dinheiro) string {
	n := int64(d)
	if n < 0 {
		n = -n
	}
	reais, centavos := n/100, n%100
	var partes []string
	if reais > 0 {
		moeda := " reais"
		if reais == 1 {
			moeda = " real"
		} else if reais%1_000_000 == 0 {
			moeda = " de reais"
		}
		partes = append(partes, inteiroPorExtenso(reais)+moeda)
	}
	if centavos > 0 {
		nome := " centavos"
		if centavos == 1 {
			nome = " centavo"
		}
		partes = append(partes, inteiroPorExtenso(centavos)+nome)
	}
	if len(partes) == 0 {
		return "zero real"
	}
	return strings.Join(partes, " e ")
}
