// Package api é a porta do Estoque para os outros módulos (hoje, as Compras: receber o pedido vira a entrada com nota).
package api

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// EntradasDeCompra registra no Estoque a entrada de um pedido de compra recebido.
type EntradasDeCompra interface {
	// EstoqueLiberado diz se a empresa tem o Estoque (licença vigente).
	EstoqueLiberado(ctx context.Context, empresa tenant.EmpresaID) (bool, error)
	// RegistrarEntradaDeCompra grava a entrada (com a conta a pagar, se pedida) com o ID dado: o mesmo ID de novo
	// devolve a entrada já gravada, sem gravar outra (é assim que repetir o recebimento não duplica o estoque).
	// Erros de validação são os do POST /estoque/entradas (local inativo, material inativo...).
	RegistrarEntradaDeCompra(ctx context.Context, empresa tenant.EmpresaID, entrada EntradaDeCompra) (EntradaRegistrada, error)
}

// EntradaDeCompra é a nota do pedido recebido. Valores em centavos, quantidades em milésimos, datas AAAA-MM-DD.
type EntradaDeCompra struct {
	ID                  string
	LocalID             string
	Data                string
	NumeroNota          string
	FornecedorNome      string
	FornecedorDocumento string
	Frete               int64
	Desconto            int64
	Observacao          string
	Itens               []ItemDaEntradaDeCompra
	// Conta a pagar gerada junto (nil = não gera).
	Conta *ContaDaEntradaDeCompra
}

// ItemDaEntradaDeCompra é um material recebido.
type ItemDaEntradaDeCompra struct {
	MaterialID    string
	Quantidade    int64
	CustoUnitario int64
}

// ContaDaEntradaDeCompra é a conta a pagar da nota: as parcelas somam o total da entrada.
type ContaDaEntradaDeCompra struct {
	CentroDeCustoID string
	Categoria       string
	Parcelas        []ParcelaDaEntradaDeCompra
}

// ParcelaDaEntradaDeCompra é uma parcela da conta a pagar.
type ParcelaDaEntradaDeCompra struct {
	Vencimento string
	Valor      int64
}

// EntradaRegistrada é o que ficou gravado.
type EntradaRegistrada struct {
	ID         string
	ContaIDs   []string
	ValorTotal int64
}
