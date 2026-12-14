package api

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// ContasDasMedicoes é o que os Contratos usa do Financeiro para a medição aprovada (boletim de medição): uma conta
// por medição, a receber (contrato com cliente) ou a pagar (com fornecedor), ligada ao contrato.
type ContasDasMedicoes interface {
	// LancarContaDaMedicao lança a conta PENDENTE da medição (o fornecedor ou cliente achado pelo nome da parte, ou
	// cadastrado; a categoria do cadastro; o centro de custo do contrato) e põe o id dela nas contas do contrato.
	// O id da conta sai do id da medição: chamar de novo com a mesma medição não lança outra, devolve a que existe.
	LancarContaDaMedicao(ctx context.Context, empresa tenant.EmpresaID, c ContaDaMedicao) (string, error)
	// CancelarContaDaMedicao cancela a conta se ainda está PENDENTE (cancelada ou que não existe: nada a fazer).
	// Paga: não muda e devolve paga = true.
	CancelarContaDaMedicao(ctx context.Context, empresa tenant.EmpresaID, contaID string) (paga bool, err error)
	// SituacoesDasContas é a situação de cada conta (PENDENTE, PAGO, CANCELADO); a que não existe não vem.
	SituacoesDasContas(ctx context.Context, empresa tenant.EmpresaID, contaIDs []string) (map[string]string, error)
}

// ContaDaMedicao é a conta de uma medição aprovada.
type ContaDaMedicao struct {
	MedicaoID  string
	ContratoID string
	// Receita: true = a receber (contrato com cliente); false = a pagar.
	Receita bool
	// Descricao, ex.: "Medição 3 — Reforma da escola".
	Descricao string
	Categoria string
	// CentroDeCustoID é o do contrato (vazio = sem centro de custo).
	CentroDeCustoID string
	// ParteNome vira o fornecedor ou cliente da conta (achado pelo nome ou cadastrado).
	ParteNome string
	// ParteDocumento é o CPF ou CNPJ da parte (opcional), só para o cadastro novo.
	ParteDocumento string
	// Vencimento em AAAA-MM-DD.
	Vencimento string
	// Centavos do valor líquido da medição.
	Centavos int64
}
