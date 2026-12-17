package api

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// CancelamentoDoEstoque é o que o Estoque usa do Financeiro, além de ContasDoEstoque, para cancelar a entrada inteira
// de uma nota com as contas a pagar que ela gerou.
type CancelamentoDoEstoque interface {
	// PrepararCancelamentoDaEntrada lê as contas da entrada e monta as gravações que cancelam as PENDENTES, sem gravar
	// nada: quem chama as põe na transação dele (elas conferem a versão lida; recusadas, é ler e montar de novo).
	PrepararCancelamentoDaEntrada(ctx context.Context, empresa tenant.EmpresaID, entradaID string) (CancelamentoDaEntrada, error)
	// SituacoesDasContas é a situação de cada conta (PENDENTE, PAGO, CANCELADO); a que não existe não vem.
	SituacoesDasContas(ctx context.Context, empresa tenant.EmpresaID, contaIDs []string) (map[string]string, error)
}

// CancelamentoDaEntrada são as contas vivas da entrada e as gravações que cancelam as pendentes.
type CancelamentoDaEntrada struct {
	Pendentes int
	Pagas     int
	Itens     []types.TransactWriteItem
}

// Situações das contas em SituacoesDasContas.
const (
	ContaPendente  = "PENDENTE"
	ContaPaga      = "PAGO"
	ContaCancelada = "CANCELADO"
)
