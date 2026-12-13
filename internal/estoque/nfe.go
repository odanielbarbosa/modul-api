package estoque

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Leitura do XML da NF-e (modelo 55) para pré-preencher a entrada: emitente (o fornecedor), número, data, itens,
// frete, outras despesas e desconto. Só lê e devolve a prévia, sem gravar nada. O encoding/xml do Go não busca
// entidades externas nem expande entidades declaradas; mesmo assim, XML com DOCTYPE ou ENTITY é recusado, e o
// tamanho é limitado pelo corpo da requisição (1 MB).

// tamanhoMaximoDoXML da nota (o corpo JSON inteiro já é limitado a 1 MB).
const tamanhoMaximoDoXML = 1 << 20

// nfeInf é o infNFe (versões 3.10 e 4.00; dEmi da 2.00). Os nomes casam em qualquer namespace.
type nfeInf struct {
	ID  string `xml:"Id,attr"`
	Ide struct {
		Modelo string `xml:"mod"`
		Serie  string `xml:"serie"`
		Numero string `xml:"nNF"`
		DhEmi  string `xml:"dhEmi"`
		DEmi   string `xml:"dEmi"`
	} `xml:"ide"`
	Emit struct {
		CNPJ  string `xml:"CNPJ"`
		CPF   string `xml:"CPF"`
		Nome  string `xml:"xNome"`
		Fanta string `xml:"xFant"`
	} `xml:"emit"`
	Det []struct {
		Prod struct {
			Codigo     string `xml:"cProd"`
			EAN        string `xml:"cEAN"`
			Descricao  string `xml:"xProd"`
			Unidade    string `xml:"uCom"`
			Quantidade string `xml:"qCom"`
			ValorUnit  string `xml:"vUnCom"`
			Valor      string `xml:"vProd"`
		} `xml:"prod"`
	} `xml:"det"`
	Total struct {
		ICMS struct {
			Produtos string `xml:"vProd"`
			Frete    string `xml:"vFrete"`
			Seguro   string `xml:"vSeg"`
			Desconto string `xml:"vDesc"`
			Outro    string `xml:"vOutro"`
			IPI      string `xml:"vIPI"`
			ST       string `xml:"vST"`
			II       string `xml:"vII"`
			Nota     string `xml:"vNF"`
		} `xml:"ICMSTot"`
	} `xml:"total"`
}

type corpoDoXML struct {
	XML string `json:"xml"`
}

type respostaDoItemDaNota struct {
	Codigo          *string    `json:"codigo"`
	EAN             *string    `json:"ean"`
	Descricao       string     `json:"descricao"`
	UnidadeDaNota   string     `json:"unidadeDaNota"`
	UnidadeSugerida *string    `json:"unidadeSugerida"`
	Quantidade      Quantidade `json:"quantidade"`
	ValorUnitario   Dinheiro   `json:"valorUnitario"`
	ValorTotal      Dinheiro   `json:"valorTotal"`
	MaterialID      *string    `json:"materialId"`
	MaterialNome    *string    `json:"materialNome"`
}

type respostaDaNota struct {
	Chave               *string                `json:"chave"`
	Numero              string                 `json:"numero"`
	Serie               *string                `json:"serie"`
	DataEmissao         Data                   `json:"dataEmissao"`
	FornecedorNome      string                 `json:"fornecedorNome"`
	FornecedorDocumento *string                `json:"fornecedorDocumento"`
	ValorDosProdutos    Dinheiro               `json:"valorDosProdutos"`
	Frete               Dinheiro               `json:"frete"`
	OutrasDespesas      Dinheiro               `json:"outrasDespesas"`
	Desconto            Dinheiro               `json:"desconto"`
	ValorTotal          Dinheiro               `json:"valorTotal"`
	Itens               []respostaDoItemDaNota `json:"itens"`
}

func xmlInvalido(mensagem string) error { return regra("XML_INVALIDO", mensagem) }

// lerNota acha o infNFe no XML (dentro de nfeProc/NFe ou de NFe) e o lê.
func lerNota(texto string) (nfeInf, error) {
	var inf nfeInf
	if strings.TrimSpace(texto) == "" {
		return inf, xmlInvalido("Escolha o arquivo XML da nota.")
	}
	if len(texto) > tamanhoMaximoDoXML {
		return inf, xmlInvalido("O XML da nota é grande demais (máximo 1 MB).")
	}
	maiusculo := strings.ToUpper(texto)
	if strings.Contains(maiusculo, "<!DOCTYPE") || strings.Contains(maiusculo, "<!ENTITY") {
		return inf, xmlInvalido("O XML tem declarações que não são aceitas (DOCTYPE/ENTITY).")
	}
	d := xml.NewDecoder(io.LimitReader(bytes.NewReader([]byte(texto)), tamanhoMaximoDoXML))
	d.Strict = true
	d.CharsetReader = func(charset string, entrada io.Reader) (io.Reader, error) {
		switch strings.ToLower(charset) {
		case "utf-8", "utf8", "":
			return entrada, nil
		case "iso-8859-1", "latin1", "windows-1252":
			return latin1(entrada), nil
		}
		return nil, errors.New("codificação não aceita: " + charset)
	}
	for {
		tok, err := d.Token()
		if err != nil {
			return inf, xmlInvalido("Não foi possível ler o arquivo: confira se é o XML de uma NF-e.")
		}
		if ini, ok := tok.(xml.StartElement); ok && ini.Name.Local == "infNFe" {
			if err := d.DecodeElement(&inf, &ini); err != nil {
				return inf, xmlInvalido("Não foi possível ler o arquivo: confira se é o XML de uma NF-e.")
			}
			break
		}
	}
	if inf.Ide.Modelo != "55" {
		return inf, xmlInvalido("O arquivo não é de uma NF-e modelo 55 (nota de produto).")
	}
	if len(inf.Det) == 0 {
		return inf, xmlInvalido("A nota não tem itens.")
	}
	return inf, nil
}

// latin1 converte ISO-8859-1 para UTF-8.
func latin1(r io.Reader) io.Reader {
	pr, pw := io.Pipe()
	go func() {
		bruto, err := io.ReadAll(r)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		var b strings.Builder
		for _, c := range bruto {
			b.WriteRune(rune(c))
		}
		_, err = io.WriteString(pw, b.String())
		_ = pw.CloseWithError(err)
	}()
	return pr
}

// valorDaNota lê um número da nota ("1234.56", até 10 casas) em centavos (arredondado; vazio = 0).
func valorDaNota(texto string) (int64, bool) {
	texto = strings.TrimSpace(texto)
	if texto == "" {
		return 0, true
	}
	d, ok := lerDecimal(texto)
	if !ok || d.digitos.Sign() < 0 {
		return 0, false
	}
	return arredondarEscala(d, 2)
}

// quantidadeDaNota lê qCom (até 4 casas) em milésimos (arredondado).
func quantidadeDaNota(texto string) (int64, bool) {
	d, ok := lerDecimal(strings.TrimSpace(texto))
	if !ok || d.digitos.Sign() <= 0 {
		return 0, false
	}
	return arredondarEscala(d, 3)
}

// arredondarEscala leva o decimal a n casas, meio para cima (só positivos).
func arredondarEscala(d decimal, casas int) (int64, bool) {
	if d.escala <= casas {
		v := d.escalado(casas)
		return v.Int64(), v.IsInt64()
	}
	num := d.digitos
	den := potencia10(d.escala - casas)
	v := dividir(num, den)
	return v, v >= 0
}

// unidadeDaNota sugere a unidade do cadastro pela unidade comercial da nota (UN, SC, M2...); nil = não sabe.
func unidadeDaNota(u string) *string {
	limpa := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		return -1
	}, u)
	sugestoes := map[string]string{
		"UN": "UNIDADE", "UND": "UNIDADE", "UNID": "UNIDADE", "UNIDADE": "UNIDADE", "U": "UNIDADE",
		"PC": "PECA", "PCA": "PECA", "PÇ": "PECA", "PECA": "PECA", "PEÇA": "PECA",
		"CX": "CAIXA", "CAIXA": "CAIXA",
		"PCT": "PACOTE", "PT": "PACOTE", "PAC": "PACOTE", "PACOTE": "PACOTE",
		"SC": "SACO", "SACO": "SACO", "SCO": "SACO",
		"RL": "ROLO", "ROLO": "ROLO",
		"BR": "BARRA", "BARRA": "BARRA", "BAR": "BARRA",
		"LATA": "LATA", "LA": "LATA",
		"GL": "GALAO", "GAL": "GALAO", "GALAO": "GALAO",
		"PR": "PAR", "PAR": "PAR",
		"CJ": "CONJUNTO", "CONJ": "CONJUNTO", "KIT": "CONJUNTO", "JG": "CONJUNTO",
		"M": "METRO", "MT": "METRO", "MTS": "METRO", "ML": "METRO", "METRO": "METRO",
		"M2": "METRO_QUADRADO", "MQ": "METRO_QUADRADO",
		"M3": "METRO_CUBICO", "MC": "METRO_CUBICO",
		"KG": "QUILO", "KGS": "QUILO", "QUILO": "QUILO",
		"T": "TONELADA", "TN": "TONELADA", "TON": "TONELADA", "TONELADA": "TONELADA",
		"L": "LITRO", "LT": "LITRO", "LITRO": "LITRO", "LTS": "LITRO",
	}
	if v, ok := sugestoes[limpa]; ok {
		return &v
	}
	return nil
}

// somenteDigitos tira o que não é número (CNPJ, CPF).
func somenteDigitos(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// lerXMLDaNota: POST /estoque/entradas/xml {xml}. Devolve a prévia da entrada (nada é gravado); cada item vem ligado
// ao material ativo do cadastro com o mesmo código (ou EAN) ou o mesmo nome, quando há um.
func (m *Modulo) lerXMLDaNota(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoXML
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	inf, err := lerNota(corpo.XML)
	if err != nil {
		return err
	}
	materiais, err := doTipo[Material](r.Context(), m, empresa(r), prefixoDosMateriais)
	if err != nil {
		return err
	}
	porCodigo, porNome := map[string]Material{}, map[string]Material{}
	for _, mat := range materiais {
		if !mat.Ativo {
			continue
		}
		if mat.Codigo != "" {
			porCodigo[strings.ToLower(mat.Codigo)] = mat
		}
		porNome[strings.ToLower(mat.Nome)] = mat
	}
	res := respostaDaNota{Numero: strings.TrimSpace(inf.Ide.Numero), Serie: nulo(strings.TrimSpace(inf.Ide.Serie)),
		FornecedorNome: strings.TrimSpace(inf.Emit.Nome), Itens: []respostaDoItemDaNota{}}
	if chave := strings.TrimPrefix(strings.TrimSpace(inf.ID), "NFe"); len(chave) == 44 {
		res.Chave = &chave
	}
	if doc := somenteDigitos(inf.Emit.CNPJ + inf.Emit.CPF); doc != "" {
		res.FornecedorDocumento = &doc
	}
	data := inf.Ide.DhEmi
	if data == "" {
		data = inf.Ide.DEmi
	}
	if len(data) >= 10 {
		if d, ok := lerData(data[:10]); ok {
			res.DataEmissao = d
		}
	}
	t := inf.Total.ICMS
	var outras int64
	for _, v := range []struct {
		texto  string
		dest   *Dinheiro
		outros bool
	}{{t.Produtos, &res.ValorDosProdutos, false}, {t.Frete, &res.Frete, false}, {t.Desconto, &res.Desconto, false},
		{t.Nota, &res.ValorTotal, false}, {t.Seguro, nil, true}, {t.Outro, nil, true}, {t.IPI, nil, true},
		{t.ST, nil, true}, {t.II, nil, true}} {
		c, ok := valorDaNota(v.texto)
		if !ok {
			return xmlInvalido("A nota tem um valor total que não é um número: " + v.texto + ".")
		}
		if v.outros {
			outras += c
		} else {
			*v.dest = Dinheiro(c)
		}
	}
	res.OutrasDespesas = Dinheiro(outras)
	for i, det := range inf.Det {
		p := det.Prod
		q, okQ := quantidadeDaNota(p.Quantidade)
		unit, okU := valorDaNota(p.ValorUnit)
		total, okT := valorDaNota(p.Valor)
		if !okQ || !okU || !okT {
			return xmlInvalido("O item " + strconv.Itoa(i+1) + " da nota tem quantidade ou valor que não é um número.")
		}
		item := respostaDoItemDaNota{Codigo: nulo(strings.TrimSpace(p.Codigo)), Descricao: strings.TrimSpace(p.Descricao),
			UnidadeDaNota: strings.TrimSpace(p.Unidade), UnidadeSugerida: unidadeDaNota(p.Unidade),
			Quantidade: Quantidade(q), ValorUnitario: Dinheiro(unit), ValorTotal: Dinheiro(total)}
		if ean := strings.TrimSpace(p.EAN); ean != "" && !strings.EqualFold(ean, "SEM GTIN") {
			item.EAN = &ean
		}
		var achado *Material
		for _, chave := range []string{strings.TrimSpace(p.Codigo), strings.TrimSpace(p.EAN)} {
			if mat, ok := porCodigo[strings.ToLower(chave)]; ok && chave != "" && achado == nil {
				achado = &mat
			}
		}
		if mat, ok := porNome[strings.ToLower(item.Descricao)]; ok && achado == nil {
			achado = &mat
		}
		if achado != nil {
			item.MaterialID, item.MaterialNome = &achado.ID, &achado.Nome
		}
		res.Itens = append(res.Itens, item)
	}
	return web.JSON(w, http.StatusOK, res)
}
