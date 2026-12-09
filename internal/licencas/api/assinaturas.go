package api

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Assinaturas é o que o módulo de cobrança usa das licenças: os planos à venda e o prazo do plano pago da empresa.
type Assinaturas interface {
	// PlanosAVenda são os planos ativos com algum preço, por nome.
	PlanosAVenda(ctx context.Context) ([]PlanoAVenda, error)
	// SituacaoDoPlano é o plano da empresa e os prazos dele e do teste.
	SituacaoDoPlano(ctx context.Context, empresa tenant.EmpresaID) (SituacaoDoPlano, error)
	// RenovarPlanoPago põe o plano na empresa valendo até ate (AAAA-MM-DD, inclusive); nunca encurta o prazo que já
	// havia. Idempotente.
	RenovarPlanoPago(ctx context.Context, empresa tenant.EmpresaID, planoID, ate string) error
	// EncerrarPlanoPago faz o plano pago vencer ontem (estorno, chargeback). Plano sem prazo não muda.
	EncerrarPlanoPago(ctx context.Context, empresa tenant.EmpresaID) error
}

// PlanoAVenda é um plano que a empresa pode assinar. Preço em centavos; nil = não vendido nesse ciclo.
type PlanoAVenda struct {
	ID, Codigo, Nome, Descricao string
	Modulos                     []string
	LimiteDeUsuarios            *int
	PrecoMensal, PrecoAnual     *int64
}

// SituacaoDoPlano é o retrato do plano da empresa. Datas em AAAA-MM-DD; vazio = não há.
type SituacaoDoPlano struct {
	// PlanoID do plano da empresa (vigente ou vencido); vazio = sem plano.
	PlanoID string
	// ValidoAte: até quando o plano pago vale; vazio = sem prazo (atribuído pelo operador).
	ValidoAte string
	// TesteAte: a maior validade das licenças ativas (o teste do cadastro).
	TesteAte string
}
