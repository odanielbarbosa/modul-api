// Package api é a porta do módulo contratos para os outros módulos: o Orçamentos cria o contrato do orçamento ganho.
//
// Quem implementa Contratos é o módulo contratos (*contratos.Modulo); o main entrega a implementação a quem precisa.
// Tudo no escopo da empresa informada; quem chama já confere se a empresa tem o módulo CONTRATOS e se a pessoa pode
// editar contratos.
package api

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Contratos é o que os outros módulos usam dos Contratos.
type Contratos interface {
	// CriarContratoComCliente cria um contrato com cliente (tipo CLIENTE, valor único, começando em DataInicio) com
	// as mesmas regras da tela. O ID vem de quem chama: chamar de novo com o mesmo ID devolve o contrato que já
	// existe, sem criar outro (repetir depois de uma falha no meio não duplica). Dado inválido devolve o erro de
	// negócio dos Contratos (CONTRATOS.DADOS_INVALIDOS, COMUM.CPF_OU_CNPJ_INVALIDO...).
	CriarContratoComCliente(ctx context.Context, empresa tenant.EmpresaID, c NovoContrato) (ContratoCriado, error)
	// LigarCentroDeCusto liga o contrato ao centro de custo (a obra aberta no Financeiro) se ele ainda não tem um. O
	// contrato que já tem centro de custo, está encerrado ou não existe mais não muda (sem erro).
	LigarCentroDeCusto(ctx context.Context, empresa tenant.EmpresaID, contratoID, centroDeCustoID string) error
}

// NovoContrato são os dados do contrato a criar.
type NovoContrato struct {
	// ID do contrato (UUID), escolhido por quem chama.
	ID string
	// Titulo é o objeto do contrato ("Do que se trata").
	Titulo         string
	ParteNome      string
	ParteDocumento string
	ParteEmail     string
	// Centavos do valor; nil = sem valor.
	Centavos *int64
	// DataInicio em AAAA-MM-DD.
	DataInicio  string
	Observacoes string
	// CentroDeCustoID é a obra do Financeiro já conferida por quem chama (vazio = sem centro de custo).
	CentroDeCustoID string
}

// ContratoCriado é o contrato que ficou gravado.
type ContratoCriado struct {
	ID     string
	Numero int64
}
