package financeiro

import (
	"context"
	"sort"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

var _ api.VencimentosDosContratos = (*Modulo)(nil)

// ContasVivasDoContrato são as contas do contrato que não foram canceladas, por vencimento.
func (m *Modulo) ContasVivasDoContrato(ctx context.Context, e tenant.EmpresaID, contrato string) ([]api.ContaViva, error) {
	contas, err := m.contasLancadas(ctx, e, contrato)
	if err != nil {
		return nil, err
	}
	var vivas []api.ContaViva
	for _, c := range contas {
		if c.Situacao != Cancelado {
			vivas = append(vivas, api.ContaViva{Vencimento: c.DataVencimento, Centavos: int64(c.Valor), Paga: c.Situacao == Pago})
		}
	}
	sort.SliceStable(vivas, func(i, j int) bool { return vivas[i].Vencimento < vivas[j].Vencimento })
	return vivas, nil
}
