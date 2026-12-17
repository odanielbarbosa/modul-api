package api

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// VencimentosDosContratos é o que os Contratos usam do Financeiro para lançar o que falta de um contrato (depois de
// renovar, de um aditivo) sem repetir parcela.
type VencimentosDosContratos interface {
	// ContasVivasDoContrato são as contas lançadas a partir do contrato, pagas e pendentes (sem as canceladas), por
	// vencimento.
	ContasVivasDoContrato(ctx context.Context, empresa tenant.EmpresaID, contratoID string) ([]ContaViva, error)
}

// ContaViva é uma conta do contrato que não foi cancelada.
type ContaViva struct {
	// Vencimento em AAAA-MM-DD.
	Vencimento string
	// Centavos do valor lançado (sem juros, multa nem desconto do pagamento).
	Centavos int64
	Paga     bool
}
