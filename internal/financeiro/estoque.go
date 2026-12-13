package financeiro

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// A porta internal/financeiro/api.ContasDoEstoque: a entrada de material com custo vira conta a pagar. As contas de
// uma entrada ficam listadas no item ENTRADACONTA#<entrada> (gravado na mesma transação que as contas, como as do
// contrato); cada conta guarda o entradaEstoqueId.

var _ api.ContasDoEstoque = (*Modulo)(nil)

func skDaEntrada(entrada string) string { return "ENTRADACONTA#" + entrada }

// LancarContasDaEntrada lança as parcelas como contas a pagar PENDENTES (com mais de uma, um parcelamento). Se a
// entrada já tem contas, devolve as que existem (repetir não lança de novo).
func (m *Modulo) LancarContasDaEntrada(ctx context.Context, e tenant.EmpresaID, p api.ContasDaEntrada) ([]string, error) {
	var lista contasDoContrato
	ok, err := m.obter(ctx, e, skDaEntrada(p.EntradaID), &lista)
	if err != nil {
		return nil, err
	}
	if ok && len(lista.IDs) > 0 {
		return lista.IDs, nil
	}
	if len(p.Parcelas) == 0 {
		return nil, nil
	}
	entrada := p.EntradaID
	return m.lancarParcelas(ctx, e, api.ParcelasDoContrato{
		Descricao: p.Descricao, Categoria: p.Categoria, CentroDeCustoID: p.CentroDeCustoID,
		ParteNome: p.FornecedorNome, ParteDocumento: p.FornecedorDocumento, Parcelas: p.Parcelas,
	}, skDaEntrada(entrada), func(l *Conta) { l.EntradaEstoqueID = entrada })
}

// CancelarContasDaEntrada cancela as contas PENDENTES da entrada; as pagas e as já canceladas não mudam.
func (m *Modulo) CancelarContasDaEntrada(ctx context.Context, e tenant.EmpresaID, entrada string) (int, error) {
	contas, err := m.contasDaLista(ctx, e, skDaEntrada(entrada))
	if err != nil {
		return 0, err
	}
	canceladas := 0
	for _, c := range contas {
		if c.Situacao != Pendente {
			continue
		}
		cancelou := false
		_, err := m.alterarConta(ctx, e, c.ID, func(atual Conta) (Conta, bool, error) {
			if atual.Situacao != Pendente {
				return atual, false, nil
			}
			novo, gravar, err := cancelar(atual)
			cancelou = gravar
			return novo, gravar, err
		})
		if err != nil {
			return canceladas, err
		}
		if cancelou {
			canceladas++
		}
	}
	return canceladas, nil
}
