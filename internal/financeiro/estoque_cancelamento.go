package financeiro

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// A porta internal/financeiro/api.CancelamentoDoEstoque: o Estoque cancela a entrada inteira de uma nota e, na mesma
// transação, as contas a pagar pendentes que ela gerou.

var _ api.CancelamentoDoEstoque = (*Modulo)(nil)

// PrepararCancelamentoDaEntrada monta (sem gravar) as trocas das contas PENDENTES da entrada por canceladas, com os
// resumos e a auditoria delas.
func (m *Modulo) PrepararCancelamentoDaEntrada(ctx context.Context, e tenant.EmpresaID, entrada string) (api.CancelamentoDaEntrada, error) {
	var r api.CancelamentoDaEntrada
	contas, err := m.contasDaLista(ctx, e, skDaEntrada(entrada))
	if err != nil {
		return r, err
	}
	t := m.novaTransacao()
	for _, atual := range contas {
		if atual.Situacao == Pago {
			r.Pagas++
			continue
		}
		novo, gravar, err := cancelar(atual)
		if err != nil {
			return r, err
		}
		if !gravar {
			continue
		}
		r.Pendentes++
		novo.Versao = atual.Versao + 1
		if err := m.trocarConta(ctx, t, e, &atual, novo); err != nil {
			return r, err
		}
	}
	if len(t.resumos) > 0 {
		t.resumos.aplicar(m, t.empresa, t)
	}
	t.aplicarEtiquetas(m)
	r.Itens = t.itens
	return r, nil
}
