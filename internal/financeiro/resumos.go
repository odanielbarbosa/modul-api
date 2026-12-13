package financeiro

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Os totais que as telas mostram ficam em itens de resumo, atualizados com ADD na mesma transação que grava a
// conta (regra 4 da modelagem). A conferência noturna recalcula tudo a partir das contas e corrige
// divergências.
//
//	RESUMO#CENTRO#<id>                   recebidas, pendentes, pagas e a pagar do centro de custo ("deu lucro?")
//	RESUMO#CENTRO#<id>#CAT#<categoria>   despesas do centro de custo por categoria (o orçado × realizado)
//	RESUMO#FORNECEDORCLIENTE#<id>        o que já foi pago/recebido e o que falta com o fornecedor ou cliente
//	RESUMO#CONTABANCARIA#<id>            entradas e saídas de um caixa ou banco (contas_bancarias.go)
//
// Conta CANCELADO não entra; projeção de recorrente também não (ainda não é conta). O valor somado é o líquido
// (valor − desconto + acréscimo): na conta paga, o que de fato saiu ou entrou.

func skResumoDoCentroDeCusto(centroDeCusto string) string { return "RESUMO#CENTRO#" + centroDeCusto }
func skResumoDoCentroDeCustoPorCategoria(centroDeCusto, categoria string) string {
	return "RESUMO#CENTRO#" + centroDeCusto + "#CAT#" + categoria
}
func skResumoDoFornecedorOuCliente(id string) string { return "RESUMO#FORNECEDORCLIENTE#" + id }

// Campos dos resumos.
const (
	campoReceitasRecebidas = "receitasRecebidas"
	campoReceitasPendentes = "receitasPendentes"
	campoDespesasPagas     = "despesasPagas"
	campoDespesasPendentes = "despesasPendentes"
	campoQuantidade        = "quantidade"
	campoPago              = "pago"
	campoPendente          = "pendente"
)

// Totais de um centro de custo ou fornecedor ou cliente (o TotaisDoCentroDeCusto do Java).
type Totais struct {
	ReceitasRecebidas Dinheiro `dynamodbav:"receitasRecebidas"`
	ReceitasPendentes Dinheiro `dynamodbav:"receitasPendentes"`
	DespesasPagas     Dinheiro `dynamodbav:"despesasPagas"`
	DespesasPendentes Dinheiro `dynamodbav:"despesasPendentes"`
	Quantidade        int64    `dynamodbav:"quantidade"`
	Versao            int64    `dynamodbav:"versao"`
}

func (t Totais) totalReceitas() Dinheiro { return t.ReceitasRecebidas + t.ReceitasPendentes }
func (t Totais) totalDespesas() Dinheiro { return t.DespesasPagas + t.DespesasPendentes }

// TotalDaCategoria são as despesas de um centro de custo numa categoria.
type TotalDaCategoria struct {
	CategoriaID string   `dynamodbav:"categoriaId"`
	Pago        Dinheiro `dynamodbav:"pago"`
	Pendente    Dinheiro `dynamodbav:"pendente"`
	Quantidade  int64    `dynamodbav:"quantidade"`
	Versao      int64    `dynamodbav:"versao"`
}

func (m *Modulo) totais(ctx context.Context, e tenant.EmpresaID, sk string) (Totais, error) {
	var t Totais
	_, err := m.obter(ctx, e, sk, &t)
	return t, err
}

// deltas acumula, por item de resumo, quanto cada campo muda numa operação. Um mesmo item não pode aparecer duas
// vezes numa transação, então as mudanças (tirar a conta antiga, pôr a nova) somam aqui antes.
type deltas map[string]*delta

type delta struct {
	campos map[string]int64
	// fixos são atributos de identificação gravados com SET (ex.: categoriaId).
	fixos map[string]string
}

func (d deltas) em(sk string) *delta {
	if d[sk] == nil {
		d[sk] = &delta{campos: map[string]int64{}, fixos: map[string]string{}}
	}
	return d[sk]
}

// somar põe (sinal = 1) ou tira (sinal = -1) a contribuição da conta dos resumos.
func (d deltas) somar(l Conta, sinal int64) {
	if l.Situacao == Cancelado {
		return
	}
	pago := l.Situacao == Pago
	valor := int64(l.liquido()) * sinal
	campo := campoReceitasPendentes
	switch {
	case l.Tipo == Receita && pago:
		campo = campoReceitasRecebidas
	case l.Tipo == Despesa && pago:
		campo = campoDespesasPagas
	case l.Tipo == Despesa:
		campo = campoDespesasPendentes
	}
	// cada centro recebe a parte dele: a conta inteira, ou a parte do rateio (rateio.go)
	partes := l.partesDoRateio()
	if len(partes) == 0 && l.CentroDeCustoID != "" {
		partes = []ParteDoRateio{{CentroDeCustoID: l.CentroDeCustoID, Valor: l.liquido()}}
	}
	for _, p := range partes {
		parte := int64(p.Valor) * sinal
		x := d.em(skResumoDoCentroDeCusto(p.CentroDeCustoID))
		x.campos[campo] += parte
		x.campos[campoQuantidade] += sinal
		if l.Tipo == Despesa {
			c := d.em(skResumoDoCentroDeCustoPorCategoria(p.CentroDeCustoID, l.CategoriaID))
			c.fixos["categoriaId"] = l.CategoriaID
			if pago {
				c.campos[campoPago] += parte
			} else {
				c.campos[campoPendente] += parte
			}
			c.campos[campoQuantidade] += sinal
		}
	}
	if l.FornecedorOuClienteID != "" {
		x := d.em(skResumoDoFornecedorOuCliente(l.FornecedorOuClienteID))
		x.campos[campo] += valor
		x.campos[campoQuantidade] += sinal
	}
	// a conta paga numa conta bancária entra no saldo dela (receita entra, despesa sai)
	if pago && l.ContaBancariaID != "" {
		x := d.em(skResumoDaContaBancaria(l.ContaBancariaID))
		if l.Tipo == Receita {
			x.campos[campoEntradas] += valor
		} else {
			x.campos[campoSaidas] += valor
		}
		x.campos[campoQuantidade] += sinal
	}
	// a fatura paga quita o cartão: o que saiu do banco entra no cartão (como uma transferência; cartoes.go)
	if pago && l.ehFatura() {
		x := d.em(skResumoDaContaBancaria(l.FaturaDe))
		x.campos[campoEntradas] += valor
		x.campos[campoQuantidade] += sinal
	}
}

// pkDasRotinas é a chave global do GSI5: as rotinas acham por ela as empresas com resumos e com avisos ligados.
func pkDasRotinas(tipo string) string { return dynamo.Global("FINANCEIRO", tipo) }

// aplicar põe na transação um ADD por item de resumo que mudou. O ADD soma de forma atômica: duas gravações ao
// mesmo tempo não perdem valor. A versão do resumo também sobe, para a conferência noturna não sobrescrever uma
// gravação que chegou no meio dela.
func (d deltas) aplicar(m *Modulo, e tenant.EmpresaID, t *transacao) {
	chaves := make([]string, 0, len(d))
	for sk := range d {
		chaves = append(chaves, sk)
	}
	sort.Strings(chaves)
	_, gsiPK, gsiSK := dynamo.Indice(5)
	for _, sk := range chaves {
		x := d[sk]
		nomes := map[string]string{}
		valores := map[string]types.AttributeValue{":um": n(1)}
		var adds []string
		campos := make([]string, 0, len(x.campos))
		for c := range x.campos {
			campos = append(campos, c)
		}
		sort.Strings(campos)
		for i, c := range campos {
			if x.campos[c] == 0 {
				continue
			}
			k := strconv.Itoa(i)
			nomes["#c"+k] = c
			valores[":v"+k] = n(x.campos[c])
			adds = append(adds, "#c"+k+" :v"+k)
		}
		if len(adds) == 0 {
			continue
		}
		adds = append(adds, "versao :um")
		sets := []string{"#gpk = :gpk", "#gsk = :gsk"}
		nomes["#gpk"], nomes["#gsk"] = gsiPK, gsiSK
		valores[":gpk"] = s(pkDasRotinas("RESUMOS"))
		valores[":gsk"] = s(e.String() + "#" + sk)
		i := 0
		for f, v := range x.fixos {
			k := strconv.Itoa(i)
			nomes["#f"+k] = f
			valores[":f"+k] = s(v)
			sets = append(sets, "#f"+k+" = :f"+k)
			i++
		}
		t.atualizar(m.chave(e, sk), "SET "+strings.Join(sets, ", ")+" ADD "+strings.Join(adds, ", "), "", nomes, valores)
	}
}

// somarResumos junta as mudanças de uma conta às da transação (aplicadas uma vez só, no executar).
func (t *transacao) somarResumos(e tenant.EmpresaID, d deltas) {
	if t.resumos == nil {
		t.resumos = deltas{}
	}
	t.empresa = e
	for sk, x := range d {
		y := t.resumos.em(sk)
		for c, v := range x.campos {
			y.campos[c] += v
		}
		for f, v := range x.fixos {
			y.fixos[f] = v
		}
	}
}
