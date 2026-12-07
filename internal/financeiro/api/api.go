// Package api é a porta do módulo financeiro para os outros módulos (no Java, GestaoFinanceiraApi): a Gestão de
// Contratos liga o contrato a uma obra e lança as parcelas dele como contas a receber ou a pagar.
//
// Quem implementa Financeiro é o módulo financeiro (*financeiro.Modulo); o main entrega a implementação a quem precisa.
// Tudo no escopo da empresa informada; quem chama já confere se a empresa tem o módulo GESTAO_FINANCEIRA.
package api

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Financeiro é o que os outros módulos usam da Gestão Financeira.
type Financeiro interface {
	// NomeDaObra é o nome atual da obra (centro de custo) da empresa; falso = não existe na empresa.
	NomeDaObra(ctx context.Context, empresa tenant.EmpresaID, obraID string) (string, bool, error)
	// LancarParcelasDoContrato lança as parcelas como contas PENDENTES (com o fornecedor ou cliente achado pelo nome
	// da parte, ou cadastrado; a categoria do cadastro; a obra do contrato) e devolve o resumo das contas do contrato
	// depois disso.
	LancarParcelasDoContrato(ctx context.Context, empresa tenant.EmpresaID, p ParcelasDoContrato) (LancamentosDoContrato, error)
	// LancamentosDoContrato é o resumo das contas lançadas a partir do contrato (sem as canceladas).
	LancamentosDoContrato(ctx context.Context, empresa tenant.EmpresaID, contratoID string) (LancamentosDoContrato, error)
	// CancelarContasDoContratoDepoisDe cancela as contas PENDENTES do contrato que vencem depois de data (AAAA-MM-DD,
	// o encerramento do contrato); as que vencem até ela continuam em aberto e as pagas não mudam. Devolve quantas
	// foram canceladas.
	CancelarContasDoContratoDepoisDe(ctx context.Context, empresa tenant.EmpresaID, contratoID, data string) (int, error)
}

// ParcelasDoContrato são as parcelas de um contrato a lançar no financeiro.
type ParcelasDoContrato struct {
	ContratoID string
	// Receita: true = contas a receber (contrato com cliente); false = a pagar.
	Receita bool
	// Descricao, ex.: "Contrato nº 12 — Reforma da escola"; com mais de uma parcela, cada uma ganha " (k/N)".
	Descricao string
	Categoria string
	// ObraID é a obra do contrato (vazio = sem obra).
	ObraID string
	// ParteNome vira o fornecedor ou cliente da conta (achado pelo nome ou cadastrado).
	ParteNome string
	// ParteDocumento é o CPF ou CNPJ da parte (opcional), só para o cadastro novo.
	ParteDocumento string
	Parcelas       []Parcela
}

// Parcela é uma conta a lançar: quando vence (AAAA-MM-DD) e quanto vale, em centavos.
type Parcela struct {
	Vencimento string
	Centavos   int64
}

// LancamentosDoContrato são as contas que a Gestão Financeira tem de um contrato (sem as canceladas). Valores em
// centavos.
type LancamentosDoContrato struct {
	Quantidade    int64
	Pendentes     int64
	ValorPendente int64
	Pagas         int64
	ValorPago     int64
	// ProximoVencimento é o vencimento (AAAA-MM-DD) da próxima conta pendente; vazio = nenhuma pendente.
	ProximoVencimento string
}
