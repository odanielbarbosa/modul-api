package financeiro

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Extrato importado depois da baixa à mão: a linha pendente também sugere as contas JÁ PAGAS que podem ser ela, e
// "ligar" concilia a linha com uma delas sem mexer no pagamento. Assim ninguém lança a mesma despesa de novo.

// diasDoVencimentoDaPaga é a folga entre o vencimento da conta já paga e as linhas pendentes na busca: não há índice
// pela data do pagamento, e a conta paga com mais atraso ou antecedência do que isso não é sugerida.
const diasDoVencimentoDaPaga = 180

// sugerirPagas escolhe as contas já pagas que podem ser a linha: do mesmo tipo e valor final, pagas até
// diasDaSugestao da data do extrato, neste caixa ou banco ou sem nenhum informado. Fora as compras no cartão (não
// saem do banco) e as já ligadas a outra linha.
func sugerirPagas(l LinhaDoExtrato, pagas []Conta, ligadas map[string]bool) []Conta {
	var livres []Conta
	for _, c := range pagas {
		if podeLigar(l, c, ligadas) == nil {
			livres = append(livres, c)
		}
	}
	return maisProximas(l, livres, func(c Conta) string { return c.DataPagamento })
}

// contasLigadas são as contas que as linhas do extrato já conciliaram.
func contasLigadas(linhas []LinhaDoExtrato) map[string]bool {
	ligadas := map[string]bool{}
	for _, l := range linhas {
		if l.Situacao == LinhaConciliada && l.ContaID != "" {
			ligadas[l.ContaID] = true
		}
	}
	return ligadas
}

// diasPendentes são a primeira e a última data das linhas a conciliar.
func diasPendentes(linhas []LinhaDoExtrato) (de, ate Data, ok bool) {
	for _, l := range linhas {
		d := dataGravada(l.Data)
		if l.Situacao != LinhaPendente || d.Zero() {
			continue
		}
		if !ok || d.Antes(de) {
			de = d
		}
		if !ok || d.Depois(ate) {
			ate = d
		}
		ok = true
	}
	return de, ate, ok
}

// contasJaPagas lê as contas pagas que as linhas a conciliar podem ser: com o pagamento perto delas e o vencimento na
// janela de diasDoVencimentoDaPaga (o filtro roda no banco: só elas voltam).
func (m *Modulo) contasJaPagas(ctx context.Context, e tenant.EmpresaID, linhas []LinhaDoExtrato) ([]Conta, error) {
	inicio, fim, ok := diasPendentes(linhas)
	if !ok {
		return nil, nil
	}
	de, ate := faixa(inicio.MaisDias(-diasDoVencimentoDaPaga), fim.MaisDias(diasDoVencimentoDaPaga))
	itens, err := m.consultar(ctx, &dynamodb.QueryInput{
		KeyConditionExpression: aws.String("PK = :pk AND SK BETWEEN :de AND :ate"),
		FilterExpression:       aws.String("situacao = :pago AND dataPagamento BETWEEN :pagoDe AND :pagoAte"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":de": s(de), ":ate": s(ate), ":pago": s(Pago),
			":pagoDe":  s(inicio.MaisDias(-diasDaSugestao).String()),
			":pagoAte": s(fim.MaisDias(diasDaSugestao).String()),
		},
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, err
	}
	var contas []Conta
	return contas, attributevalue.UnmarshalListOfMaps(itens, &contas)
}

// podeLigar confere se a conta já paga pode ser a linha (a data é só da sugestão: quem escolhe é a pessoa).
func podeLigar(l LinhaDoExtrato, c Conta, ligadas map[string]bool) error {
	switch {
	case c.CartaoID != "":
		return erroDoCartao()
	case c.Situacao != Pago:
		return regra("CONTA_NAO_PAGA", "Esta conta não está paga: concilie com ela em vez de ligar.")
	case c.Tipo != tipoDaLinha(l) || c.liquido() != valorAbsoluto(l.Valor):
		return erroConciliacaoDiferente()
	case c.ContaBancariaID != "" && c.ContaBancariaID != l.ContaBancariaID:
		return regra("CONTA_PAGA_EM_OUTRO_BANCO", "Esta conta foi paga em outro caixa ou banco.")
	case ligadas[c.ID]:
		return regra("CONTA_JA_CONCILIADA", "Esta conta já está ligada a outro lançamento do extrato.")
	}
	return nil
}

// respostaDaJaPaga é uma conta já paga que pode ser a linha ("É esta, já paga").
type respostaDaJaPaga struct {
	ID                      string   `json:"id"`
	Numero                  int64    `json:"numero"`
	Descricao               string   `json:"descricao"`
	Valor                   Dinheiro `json:"valor"`
	DataPagamento           Data     `json:"dataPagamento"`
	Categoria               string   `json:"categoria"`
	FornecedorOuClienteNome *string  `json:"fornecedorOuClienteNome"`
	// SemBanco: foi paga sem caixa ou banco; ligar põe o deste extrato (e o saldo dele muda).
	SemBanco bool `json:"semBanco"`
}

func deJaPagas(contas []Conta) []respostaDaJaPaga {
	lista := make([]respostaDaJaPaga, 0, len(contas))
	for _, c := range contas {
		lista = append(lista, respostaDaJaPaga{ID: c.ID, Numero: c.Numero, Descricao: c.Descricao, Valor: c.liquido(),
			DataPagamento: dataGravada(c.DataPagamento), Categoria: c.Categoria,
			FornecedorOuClienteNome: nulo(c.FornecedorOuClienteNome), SemBanco: c.ContaBancariaID == ""})
	}
	return lista
}

// ligarLinha liga a linha a uma conta que já estava paga, sem mexer no pagamento (nem na data). A paga sem caixa ou
// banco passa a ser a deste extrato, e o valor entra no saldo dele uma vez; a que já era dele não soma de novo. A
// versão da conta sobe sempre: duas linhas não ligam a mesma conta ao mesmo tempo.
func (m *Modulo) ligarLinha(w http.ResponseWriter, r *http.Request) error {
	l, err := m.linhaDoCaminho(r)
	if err != nil {
		return err
	}
	var p pedidoDeConciliacao
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	contaID := p.ContaID.texto()
	if contaID == "" {
		return dadosInvalidos("Escolha a conta a ligar.")
	}
	e := empresa(r)
	ctx := r.Context()
	if _, err := m.contaParaPagar(ctx, e, l.ContaBancariaID); err != nil {
		return err
	}
	_, err = m.alterarContaCom(ctx, e, contaID, func(atual Conta) (Conta, bool, error) {
		linhas, err := m.linhasDoExtrato(ctx, e, l.ContaBancariaID)
		if err != nil {
			return atual, false, err
		}
		for _, x := range linhas {
			if x.ID == l.ID && x.Situacao != LinhaPendente {
				return atual, false, erroLinhaJaResolvida()
			}
		}
		if err := podeLigar(l, atual, contasLigadas(linhas)); err != nil {
			return atual, false, err
		}
		novo := atual
		novo.ContaBancariaID = l.ContaBancariaID
		return novo, true, nil
	}, func(t *transacao, _ Conta) error {
		m.mudarLinha(t, e, l, LinhaPendente, LinhaConciliada, contaID)
		return nil
	})
	if err != nil {
		return err
	}
	l.Situacao, l.ContaID = LinhaConciliada, contaID
	return web.JSON(w, http.StatusOK, deLinha(l, nil))
}
