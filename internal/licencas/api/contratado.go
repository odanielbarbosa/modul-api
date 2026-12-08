package api

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Contratado diz o que a empresa contratou (no Java, ContratoLicencaApi.planoELicencas): a tela "Uso e plano" do
// módulo atividade.
type Contratado interface {
	PlanoELicencas(ctx context.Context, empresa tenant.EmpresaID) (PlanoELicencas, error)
}

// PlanoELicencas é o que a empresa contratou: o plano (nil = só licenças), os módulos de negócio LICENCIÁVEIS
// liberados agora (plano ou licença vigente) e todas as licenças da empresa, por módulo.
type PlanoELicencas struct {
	Plano    *PlanoResumo
	Modulos  []ModuloLiberado
	Licencas []LicencaDaEmpresa
}

// PlanoResumo é o plano de uma empresa. LimiteDeUsuarios nil = sem limite.
type PlanoResumo struct {
	ID, Codigo, Nome string
	LimiteDeUsuarios *int
	Modulos          []string
}

// ModuloLiberado é um módulo liberado para a empresa: DoPlano = está no plano; LicencaVigente = tem licença
// vigente, com a ValidadeDaLicenca (AAAA-MM-DD; vazia = sem vencimento ou sem licença vigente).
type ModuloLiberado struct {
	Codigo, Nome      string
	DoPlano           bool
	LicencaVigente    bool
	ValidadeDaLicenca string
}

// LicencaDaEmpresa é uma licença em qualquer status; Avulsa = concedida direto pelo operador (sem contrato).
type LicencaDaEmpresa struct {
	Modulo, Nome, Status string
	// Validade AAAA-MM-DD; vazia = sem expiração.
	Validade string
	Vigente  bool
	Avulsa   bool
}
