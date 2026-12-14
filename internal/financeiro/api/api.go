// Package api é a porta do módulo financeiro para os outros módulos (no Java, GestaoFinanceiraApi): a Gestão de
// Contratos liga o contrato a um centro de custo e lança as parcelas dele como contas a receber ou a pagar.
//
// Quem implementa Financeiro é o módulo financeiro (*financeiro.Modulo); o main entrega a implementação a quem precisa.
// Tudo no escopo da empresa informada; quem chama já confere se a empresa tem o módulo FINANCEIRO.
package api

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Financeiro é o que os outros módulos usam do Financeiro.
type Financeiro interface {
	// NomeDoCentroDeCusto é o nome atual do centro de custo da empresa; falso = não existe na empresa.
	NomeDoCentroDeCusto(ctx context.Context, empresa tenant.EmpresaID, centroDeCustoID string) (string, bool, error)
	// LancarParcelasDoContrato lança as parcelas como contas PENDENTES (com o fornecedor ou cliente achado pelo nome da
	// parte, ou cadastrado; a categoria do cadastro; o centro de custo do contrato) e devolve o resumo das contas do
	// contrato depois disso.
	LancarParcelasDoContrato(ctx context.Context, empresa tenant.EmpresaID, p ParcelasDoContrato) (ContasDoContrato, error)
	// ContasDoContrato é o resumo das contas lançadas a partir do contrato (sem as canceladas).
	ContasDoContrato(ctx context.Context, empresa tenant.EmpresaID, contratoID string) (ContasDoContrato, error)
	// CancelarContasDoContratoDepoisDe cancela as contas PENDENTES do contrato que vencem depois de data (AAAA-MM-DD,
	// o encerramento do contrato); as que vencem até ela continuam em aberto e as pagas não mudam. Devolve quantas
	// foram canceladas.
	CancelarContasDoContratoDepoisDe(ctx context.Context, empresa tenant.EmpresaID, contratoID, data string) (int, error)
}

// ContasDoEstoque é o que o Estoque usa do Financeiro: a entrada de material com custo vira conta a pagar.
type ContasDoEstoque interface {
	// NomeDoCentroDeCusto é o nome atual do centro de custo da empresa; falso = não existe na empresa.
	NomeDoCentroDeCusto(ctx context.Context, empresa tenant.EmpresaID, centroDeCustoID string) (string, bool, error)
	// LancarContasDaEntrada lança as parcelas da entrada como contas a pagar PENDENTES (o fornecedor achado pelo nome
	// ou cadastrado; a categoria do cadastro; o centro de custo informado), cada uma com a referência da entrada.
	// Chamar de novo com a mesma entrada não lança outra vez: devolve as contas já lançadas. Devolve os ids.
	LancarContasDaEntrada(ctx context.Context, empresa tenant.EmpresaID, p ContasDaEntrada) ([]string, error)
	// CancelarContasDaEntrada cancela as contas PENDENTES da entrada (as pagas não mudam); devolve quantas.
	CancelarContasDaEntrada(ctx context.Context, empresa tenant.EmpresaID, entradaID string) (int, error)
}

// ContasDaEntrada são as contas a pagar de uma entrada de material no estoque.
type ContasDaEntrada struct {
	EntradaID string
	// Descricao, ex.: "Nota 123 — Casa do Construtor"; com mais de uma parcela, cada uma ganha " (k/N)".
	Descricao       string
	Categoria       string
	CentroDeCustoID string
	// FornecedorNome vira o fornecedor da conta (achado pelo nome ou cadastrado); vazio = sem fornecedor.
	FornecedorNome string
	// FornecedorDocumento é o CNPJ ou CPF (opcional), só para o cadastro novo.
	FornecedorDocumento string
	Parcelas            []Parcela
}

// ParcelasDoContrato são as parcelas de um contrato a lançar no financeiro.
type ParcelasDoContrato struct {
	ContratoID string
	// Receita: true = contas a receber (contrato com cliente); false = a pagar.
	Receita bool
	// Descricao, ex.: "Contrato nº 12 — Reforma da escola"; com mais de uma parcela, cada uma ganha " (k/N)".
	Descricao string
	Categoria string
	// CentroDeCustoID é o centro de custo do contrato (vazio = sem centro de custo).
	CentroDeCustoID string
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

// ContasDoContrato são as contas que o Financeiro tem de um contrato (sem as canceladas). Valores em
// centavos.
type ContasDoContrato struct {
	Quantidade    int64
	Pendentes     int64
	ValorPendente int64
	Pagas         int64
	ValorPago     int64
	// ProximoVencimento é o vencimento (AAAA-MM-DD) da próxima conta pendente; vazio = nenhuma pendente.
	ProximoVencimento string
}

// ObrasDoOrcamento é o que os Orçamentos usam do Financeiro: o orçamento ganho abre a obra (o centro de custo do tipo
// OBRA) no Financeiro.
type ObrasDoOrcamento interface {
	// AbrirObraDoOrcamento cria o centro de custo do tipo OBRA, em andamento, com o ID de quem chama: chamar de novo
	// com o mesmo ID devolve a obra que já existe, sem criar outra. O nome é o Nome; se outro centro de custo já usa
	// esse nome, vira "Nome (Referencia)". Os dois em uso devolvem o 409 FINANCEIRO.CENTRO_DE_CUSTO_JA_EXISTE.
	AbrirObraDoOrcamento(ctx context.Context, empresa tenant.EmpresaID, o NovaObra) (ObraAberta, error)
}

// NovaObra são os dados da obra a abrir a partir de um orçamento ganho.
type NovaObra struct {
	// ID do centro de custo (UUID), escolhido por quem chama.
	ID string
	// Nome é o título ou a obra do orçamento (cortado em 150 caracteres).
	Nome string
	// Referencia desempata o nome em uso, ex.: "orçamento nº 12".
	Referencia string
	// Cliente é o nome do cliente (cortado em 150 caracteres).
	Cliente string
	// Centavos do valor contratado.
	Centavos int64
	// DataInicio em AAAA-MM-DD.
	DataInicio string
}

// ObraAberta é o centro de custo que ficou gravado.
type ObraAberta struct {
	ID   string
	Nome string
}
