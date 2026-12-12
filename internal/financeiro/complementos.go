package financeiro

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Os complementos da conta: competência, desconto e acréscimo, forma de pagamento e etiquetas. Todos opcionais:
// conta antiga sem eles continua valendo (competência = mês do vencimento, desconto e acréscimo = zero, sem forma
// de pagamento e sem etiquetas).

// ---------------------------------------------------------------------------------------------------------------
// Valor líquido

// liquido é o valor da conta com o desconto e o acréscimo (juros, multa): valor − desconto + acréscimo. Na conta
// paga é o que de fato saiu ou entrou; é ele que entra nos totais (resumos, saldo do caixa ou banco, relatórios).
func (l Conta) liquido() Dinheiro { return l.Valor - l.Desconto + l.Acrescimo }

// regrasDoAjuste confere o desconto e o acréscimo informados (opcionais, nunca negativos).
func regrasDoAjuste(desconto, acrescimo valorInformado) []erros.CampoInvalido {
	campos := regrasDoValor{campo: "desconto", naoNegativo: true, msgSinal: "desconto não pode ser negativo"}.conferir(desconto)
	return append(campos, regrasDoValor{campo: "acrescimo", naoNegativo: true,
		msgSinal: "acréscimo não pode ser negativo"}.conferir(acrescimo)...)
}

// ajustar põe o desconto e o acréscimo na conta e confere que o líquido não fica negativo.
func ajustar(l *Conta, desconto, acrescimo valorInformado) error {
	if err := valorGrande(desconto); err != nil {
		return err
	}
	if err := valorGrande(acrescimo); err != nil {
		return err
	}
	l.Desconto, l.Acrescimo = desconto.centavos, acrescimo.centavos
	if l.liquido() < 0 {
		return regra("DESCONTO_MAIOR_QUE_O_VALOR", "O desconto não pode ser maior que o valor com o acréscimo.")
	}
	if l.liquido() > maximoDeCentavos {
		return regra("VALOR_INVALIDO", "Valor muito alto.")
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Competência

// Mes é o mês de competência ("2026-12"). Vazio = o mês do vencimento.
type Mes string

const formatoDoMes = "2006-01"

func lerMes(s string) (Mes, bool) {
	t, err := time.Parse(formatoDoMes, s)
	if err != nil || len(s) != len(formatoDoMes) {
		return "", false
	}
	return Mes(t.Format(formatoDoMes)), true
}

// UnmarshalJSON lê "2026-12", "" ou null (os dois últimos = sem competência).
func (m *Mes) UnmarshalJSON(b []byte) error {
	if string(bytes.TrimSpace(b)) == "null" {
		*m = ""
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s = strings.TrimSpace(s); s == "" {
		*m = ""
		return nil
	}
	lido, ok := lerMes(s)
	if !ok {
		return errors.New("mês inválido")
	}
	*m = lido
	return nil
}

// competencia é o mês de competência da conta: o informado ou, sem ele, o do vencimento.
func (l Conta) competencia() string {
	if l.Competencia != "" {
		return l.Competencia
	}
	if len(l.DataVencimento) >= len(formatoDoMes) {
		return l.DataVencimento[:len(formatoDoMes)]
	}
	return ""
}

// mesNaPlanilha escreve "12/2026".
func mesNaPlanilha(mes string) string {
	if len(mes) != len(formatoDoMes) {
		return ""
	}
	return mes[5:] + "/" + mes[:4]
}

func (c *consulta) mes(nome string) string {
	v := strings.TrimSpace(c.valores.Get(nome))
	if v == "" {
		return ""
	}
	m, ok := lerMes(v)
	if !ok {
		c.falhar(requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + v + " (use AAAA-MM)."))
	}
	return string(m)
}

// ---------------------------------------------------------------------------------------------------------------
// Forma de pagamento

// Formas de pagamento.
var formasDePagamento = []string{"PIX", "BOLETO", "DINHEIRO", "CARTAO_CREDITO", "CARTAO_DEBITO", "TRANSFERENCIA", "CHEQUE", "OUTRA"}

var nomesDasFormas = map[string]string{ //nolint:gosec // G101: nomes das formas de pagamento, não é senha
	"PIX": "Pix", "BOLETO": "Boleto", "DINHEIRO": "Dinheiro", "CARTAO_CREDITO": "Cartão de crédito",
	"CARTAO_DEBITO": "Cartão de débito", "TRANSFERENCIA": "Transferência", "CHEQUE": "Cheque", "OUTRA": "Outra",
}

// formaDePagamento lê a forma informada (vazia = não informada).
func formaDePagamento(texto *string) (string, error) {
	if texto == nil || strings.TrimSpace(*texto) == "" {
		return "", nil
	}
	t := strings.ToUpper(strings.TrimSpace(*texto))
	if _, ok := nomesDasFormas[t]; ok {
		return t, nil
	}
	return "", dadosInvalidos("Forma de pagamento inválida. Use " + strings.Join(formasDePagamento, ", ") + ".")
}

// ---------------------------------------------------------------------------------------------------------------
// Etiquetas

const (
	maximoDeEtiquetas       = 10
	tamanhoMaximoDaEtiqueta = 30
	// maximoDeSugestoes limita a lista de etiquetas da empresa devolvida ao front.
	maximoDeSugestoes = 500
)

// normalizarEtiquetas tira as pontas e os espaços repetidos, descarta as vazias e as repetidas (sem diferenciar
// maiúsculas; fica a primeira) e confere os limites.
func normalizarEtiquetas(lista []string) ([]string, error) {
	var saida []string
	vistas := map[string]bool{}
	for _, e := range lista {
		e = espacosUnicos(e)
		if e == "" || vistas[chaveDeNome(e)] {
			continue
		}
		if tamanho(e) > tamanhoMaximoDaEtiqueta {
			return nil, dadosInvalidos("Cada etiqueta pode ter até " + strconv.Itoa(tamanhoMaximoDaEtiqueta) + " caracteres.")
		}
		vistas[chaveDeNome(e)] = true
		saida = append(saida, e)
	}
	if len(saida) > maximoDeEtiquetas {
		return nil, dadosInvalidos("Uma conta pode ter até " + strconv.Itoa(maximoDeEtiquetas) + " etiquetas.")
	}
	return saida, nil
}

func temEtiqueta(l Conta, etiqueta string) bool {
	for _, e := range l.Etiquetas {
		if strings.EqualFold(e, etiqueta) {
			return true
		}
	}
	return false
}

// skEtiquetas é o item com as etiquetas já usadas pela empresa (um conjunto de texto, somado com ADD na transação
// que grava a conta). Serve só para sugerir; etiqueta que deixou de ser usada continua lá.
const skEtiquetas = "ETIQUETAS"

// EtiquetasDaEmpresa é o item skEtiquetas.
type EtiquetasDaEmpresa struct {
	Nomes []string `dynamodbav:"nomes,stringset,omitempty"`
}

// somarEtiquetas junta as etiquetas de uma conta às da transação (gravadas uma vez só, no executar).
func (t *transacao) somarEtiquetas(e tenant.EmpresaID, etiquetas []string) {
	if len(etiquetas) == 0 {
		return
	}
	if t.etiquetas == nil {
		t.etiquetas = map[string]bool{}
	}
	t.empresa = e
	for _, et := range etiquetas {
		t.etiquetas[et] = true
	}
}

// aplicarEtiquetas põe na transação o ADD das etiquetas no conjunto da empresa.
func (t *transacao) aplicarEtiquetas(m *Modulo) {
	if len(t.etiquetas) == 0 {
		return
	}
	nomes := make([]string, 0, len(t.etiquetas))
	for et := range t.etiquetas {
		nomes = append(nomes, et)
	}
	sort.Strings(nomes)
	t.atualizar(m.chave(t.empresa, skEtiquetas), "ADD nomes :nomes", "", nil,
		map[string]types.AttributeValue{":nomes": &types.AttributeValueMemberSS{Value: nomes}})
	t.etiquetas = nil
}

// listarEtiquetas devolve as etiquetas já usadas nas contas da empresa, em ordem alfabética (para sugerir).
func (m *Modulo) listarEtiquetas(w http.ResponseWriter, r *http.Request) error {
	var x EtiquetasDaEmpresa
	if _, err := m.obter(r.Context(), empresa(r), skEtiquetas, &x); err != nil {
		return err
	}
	vistas := map[string]bool{}
	nomes := make([]string, 0, len(x.Nomes))
	for _, et := range x.Nomes {
		if vistas[chaveDeNome(et)] {
			continue
		}
		vistas[chaveDeNome(et)] = true
		nomes = append(nomes, et)
	}
	sort.SliceStable(nomes, func(i, j int) bool { return compararTexto(nomes[i], nomes[j]) < 0 })
	return web.JSON(w, http.StatusOK, nomes[:min(len(nomes), maximoDeSugestoes)])
}

// ---------------------------------------------------------------------------------------------------------------
// Pedido

// complementosDoPedido são os campos opcionais da conta no lançamento e na edição.
type complementosDoPedido struct {
	Competencia      Mes            `json:"competencia"`
	Desconto         valorInformado `json:"desconto"`
	Acrescimo        valorInformado `json:"acrescimo"`
	FormaDePagamento *string        `json:"formaDePagamento"`
	Etiquetas        []string       `json:"etiquetas"`
}

// aplicar põe os complementos na conta (a edição troca todos: ausente = vazio).
func (p complementosDoPedido) aplicar(l *Conta) error {
	forma, err := formaDePagamento(p.FormaDePagamento)
	if err != nil {
		return err
	}
	etiquetas, err := normalizarEtiquetas(p.Etiquetas)
	if err != nil {
		return err
	}
	if err := ajustar(l, p.Desconto, p.Acrescimo); err != nil {
		return err
	}
	l.Competencia, l.FormaDePagamento, l.Etiquetas = string(p.Competencia), forma, etiquetas
	return nil
}
