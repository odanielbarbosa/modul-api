package financeiro

import (
	"context"
	"net/http"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Desfazer o pagamento (POST /contas/{id}/estornar): a conta PAGO volta a PENDENTE, sem data de pagamento nem caixa ou
// banco, e tudo o que a baixa mexeu volta na mesma transação: os resumos (centro de custo e rateio, categoria,
// fornecedor ou cliente), o saldo do caixa ou banco, o do cartão (na fatura) e a linha do extrato conciliada com ela,
// que volta para "A conciliar".
//
//   - O desconto, o acréscimo e a forma postos na baixa voltam ao que eram antes dela (Conta.AntesDaBaixa); na conta
//     paga antes de existir esse campo não se sabe o que veio da baixa, e eles ficam como estão.
//   - A conta criada já paga pelo "Lançar" do extrato também volta a PENDENTE (não some): a linha volta para a
//     conciliação e sugere a própria conta. Quem não a quer, cancela.
//   - A compra no cartão não se estorna (422 CONTA_DO_CARTAO): quem se paga é a fatura, e a fatura, sim, se estorna.
//   - Os comprovantes ficam.

// Baixa são os campos da conta que a baixa pode trocar, como estavam antes dela.
type Baixa struct {
	Desconto         Dinheiro `dynamodbav:"desconto,omitempty"`
	Acrescimo        Dinheiro `dynamodbav:"acrescimo,omitempty"`
	FormaDePagamento string   `dynamodbav:"formaDePagamento,omitempty"`
}

// darBaixa é a conta paga na data, no caixa ou banco ("" = não informado), guardando o que a baixa pode trocar.
func darBaixa(atual Conta, data, banco string) Conta {
	novo := atual
	novo.Situacao, novo.DataPagamento, novo.ContaBancariaID = Pago, data, banco
	novo.AntesDaBaixa = &Baixa{Desconto: atual.Desconto, Acrescimo: atual.Acrescimo, FormaDePagamento: atual.FormaDePagamento}
	return novo
}

// estornar é a conta paga de volta a PENDENTE.
func estornar(atual Conta) (Conta, error) {
	if atual.CartaoID != "" {
		return atual, erroDoCartao()
	}
	if atual.Situacao != Pago {
		return atual, regra("CONTA_NAO_PAGA", "Só dá para desfazer o pagamento de uma conta paga.")
	}
	novo := atual
	novo.Situacao, novo.DataPagamento, novo.ContaBancariaID = Pendente, "", ""
	if b := atual.AntesDaBaixa; b != nil {
		novo.Desconto, novo.Acrescimo, novo.FormaDePagamento = b.Desconto, b.Acrescimo, b.FormaDePagamento
		novo.AntesDaBaixa = nil
	}
	return novo, nil
}

// linhasDaConta são as linhas do extrato conciliadas com a conta.
func linhasDaConta(linhas []LinhaDoExtrato, conta string) []LinhaDoExtrato {
	var dela []LinhaDoExtrato
	for _, l := range linhas {
		if l.Situacao == LinhaConciliada && l.ContaID == conta {
			dela = append(dela, l)
		}
	}
	return dela
}

// soltarLinhas põe na transação a volta das linhas do extrato ligadas à conta para a conciliação. A linha é sempre do
// caixa ou banco em que a conta foi paga.
func (m *Modulo) soltarLinhas(ctx context.Context, t *transacao, e tenant.EmpresaID, paga Conta) error {
	if paga.ContaBancariaID == "" {
		return nil
	}
	linhas, err := m.linhasDoExtrato(ctx, e, paga.ContaBancariaID)
	if err != nil {
		return err
	}
	for _, l := range linhasDaConta(linhas, paga.ID) {
		m.mudarLinha(t, e, l, LinhaConciliada, LinhaPendente, "")
	}
	return nil
}

type pedidoDeEstorno struct {
	Versao *int64 `json:"versao"`
}

func (m *Modulo) estornarConta(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeEstorno
	if err := lerCorpo(r, &p, true, nil); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	l, err := m.alterarContaCom(ctx, e, id, func(atual Conta) (Conta, bool, error) {
		// a situação antes da versão: repetir o pedido diz "não está paga", e não "alguém mudou"
		novo, err := estornar(atual)
		if err == nil {
			err = exigirVersao(p.Versao, atual.Versao)
		}
		return novo, err == nil, err
	}, func(t *transacao, paga Conta) error { return m.soltarLinhas(ctx, t, e, paga) })
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deConta(e, l))
}
