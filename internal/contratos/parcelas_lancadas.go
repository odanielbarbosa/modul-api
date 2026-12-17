package contratos

import (
	"context"
	"net/http"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// O que o contrato já tem lançado no Financeiro (contas pagas e pendentes; a cancelada não conta) e o que falta: é
// daqui que "Lançar no financeiro" continua depois de uma renovação ou de um aditivo, sem repetir parcela.

// lancadas são as contas vivas do contrato, por vencimento.
type lancadas []financeiroapi.ContaViva

// contasVivas lê as contas vivas do contrato (sem a porta do Financeiro: nenhuma).
func (m *Modulo) contasVivas(ctx context.Context, e tenant.EmpresaID, contrato string) (lancadas, error) {
	porta, ok := m.financeiro.(financeiroapi.VencimentosDosContratos)
	if !ok {
		return nil, nil
	}
	return porta.ContasVivasDoContrato(ctx, e, contrato)
}

func (l lancadas) pagas() int {
	n := 0
	for _, c := range l {
		if c.Paga {
			n++
		}
	}
	return n
}

func (l lancadas) total() Dinheiro {
	var t Dinheiro
	for _, c := range l {
		t += Dinheiro(c.Centavos)
	}
	return t
}

func (l lancadas) primeira() Data { return dataGravada(l[0].Vencimento) }
func (l lancadas) ultima() Data   { return dataGravada(l[len(l)-1].Vencimento) }

// tem diz se já há conta do contrato com este vencimento.
func (l lancadas) tem(vencimento Data) bool {
	for _, c := range l {
		if c.Vencimento == vencimento.String() {
			return true
		}
	}
	return false
}

// proximoVencimento é o da parcela seguinte à última lançada, na série que começa na primeira (o dia 31 volta a ser 31
// depois de fevereiro). A última pode ter sido remarcada no Financeiro: vale a parcela da série mais perto dela.
func (l lancadas) proximoVencimento(inicio Data, passo int) Data {
	if len(l) == 0 {
		return inicio
	}
	primeira, ultima := l.primeira(), l.ultima()
	i := 0
	for !primeira.MaisMeses((i + 1) * passo).Depois(ultima) {
		i++
	}
	// a última está entre a parcela i e a i+1
	if distancia(ultima, primeira.MaisMeses((i+1)*passo)) < distancia(primeira.MaisMeses(i*passo), ultima) {
		i++
	}
	return primeira.MaisMeses((i + 1) * passo)
}

func distancia(de, ate Data) int { return int(ate.t.Sub(de.t).Hours() / 24) }

// quantidadeQueFalta é quantas parcelas cabem de primeira até o fim do contrato; zero = já foram todas lançadas. O
// valor ÚNICO é uma parcela do que falta do valor.
func quantidadeQueFalta(c Contrato, l lancadas, primeira Data, passo int) int {
	switch {
	case len(l) == 0:
		return quantidadePadrao(c, primeira, passo)
	case c.Periodicidade == Unico:
		if c.temValor() && l.total() >= *c.Valor {
			return 0
		}
		return 1
	case c.DataFim != "" && primeira.Depois(c.fim()):
		return 0
	}
	return quantidadePadrao(c, primeira, passo)
}

func erroTudoLancado() error {
	return regra("PARCELAS_JA_LANCADAS", "Todas as parcelas do contrato já foram lançadas no financeiro. Para lançar "+
		"mais, renove o contrato ou faça um aditivo antes.")
}

// exigirSemRepetir recusa a parcela com vencimento em que o contrato já tem conta.
func (l lancadas) exigirSemRepetir(parcelas []financeiroapi.Parcela, proximo Data) error {
	for _, p := range parcelas {
		if v := dataGravada(p.Vencimento); l.tem(v) {
			return regra("PARCELA_JA_LANCADA", "Já existe conta deste contrato com vencimento em "+v.br()+
				". A próxima parcela a lançar vence em "+proximo.br()+".")
		}
	}
	return nil
}

// podeComPendentes: com contas ainda pendentes, só entra o que vem depois da última lançada e, no contrato com fim,
// até ele (a continuação depois de renovar). Sem fim, só depois de resolver as pendentes: cada "lançar" somaria outro ano.
func (l lancadas) podeComPendentes(c Contrato, parcelas []financeiroapi.Parcela) bool {
	if len(parcelas) == 0 || !dataGravada(parcelas[0].Vencimento).Depois(l.ultima()) {
		return false
	}
	return c.Periodicidade == Unico ||
		(c.DataFim != "" && !dataGravada(parcelas[len(parcelas)-1].Vencimento).Depois(c.fim()))
}

// respostaDoQueFalta é o que falta lançar do contrato, para a tela já abrir preenchida.
type respostaDoQueFalta struct {
	Lancadas         int  `json:"lancadas"`
	Pagas            int  `json:"pagas"`
	Pendentes        int  `json:"pendentes"`
	UltimoVencimento Data `json:"ultimoVencimento"`
	// PrimeiroVencimento e Quantidade do que falta (quantidade 0 = nada a lançar).
	PrimeiroVencimento Data `json:"primeiroVencimento"`
	Quantidade         int  `json:"quantidade"`
	// ValorQueFalta só no valor ÚNICO que já teve parte lançada.
	ValorQueFalta *Dinheiro `json:"valorQueFalta"`
}

func sugestaoDeParcelas(c Contrato, l lancadas) respostaDoQueFalta {
	passo := mesesDoPeriodo(c.Periodicidade)
	r := respostaDoQueFalta{Lancadas: len(l), Pagas: l.pagas(), PrimeiroVencimento: l.proximoVencimento(c.inicio(), passo)}
	r.Pendentes = r.Lancadas - r.Pagas
	r.Quantidade = quantidadeQueFalta(c, l, r.PrimeiroVencimento, passo)
	if len(l) > 0 {
		r.UltimoVencimento = l.ultima()
		if c.Periodicidade == Unico && c.temValor() {
			falta := max(*c.Valor-l.total(), 0)
			r.ValorQueFalta = &falta
		}
	}
	return r
}

// sugerirParcelas: GET /contratos/{contratoId}/contas/sugestao.
func (m *Modulo) sugerirParcelas(w http.ResponseWriter, r *http.Request) error {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	ok, err := m.temFinanceiro(ctx, e)
	if err != nil {
		return err
	}
	var l lancadas
	if ok {
		if l, err = m.contasVivas(ctx, e, c.ID); err != nil {
			return err
		}
	}
	return web.JSON(w, http.StatusOK, sugestaoDeParcelas(c, l))
}
