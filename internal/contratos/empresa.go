package contratos

import (
	"context"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// DadosDaEmpresa são os dados da empresa que vão no boletim de medição.
type DadosDaEmpresa struct {
	RazaoSocial  string
	NomeFantasia string
	// Cnpj só com os dígitos (vazio = ainda não informado).
	Cnpj     string
	Telefone string
	// Endereco numa linha (vazio = sem endereço).
	Endereco string
	// LogoAtualizadoEm: quando o logo da empresa mudou (nil = sem logo). O front busca a imagem em
	// GET /minha-empresa/logo?v=<isto>.
	LogoAtualizadoEm *time.Time
}

// Empresas dá os dados da empresa (dono: módulo plataforma).
type Empresas interface {
	Dados(ctx context.Context, empresa tenant.EmpresaID) (DadosDaEmpresa, bool, error)
}

// respostaDaEmpresa é o cabeçalho do boletim.
type respostaDaEmpresa struct {
	Nome        string  `json:"nome"`
	RazaoSocial string  `json:"razaoSocial"`
	Cnpj        *string `json:"cnpj"`
	Telefone    *string `json:"telefone"`
	Endereco    *string `json:"endereco"`
	// LogoAtualizadoEm: versão do logo (null = sem logo); a imagem vem de GET /minha-empresa/logo.
	LogoAtualizadoEm *time.Time `json:"logoAtualizadoEm"`
}

// empresaDoBoletim lê os dados da empresa (sem a porta ou sem cadastro: só vazios).
func (m *Modulo) empresaDoBoletim(ctx context.Context, e tenant.EmpresaID) (respostaDaEmpresa, error) {
	var dados DadosDaEmpresa
	if m.empresas != nil {
		var err error
		if dados, _, err = m.empresas.Dados(ctx, e); err != nil {
			return respostaDaEmpresa{}, err
		}
	}
	nome := dados.NomeFantasia
	if nome == "" {
		nome = dados.RazaoSocial
	}
	r := respostaDaEmpresa{Nome: nome, RazaoSocial: dados.RazaoSocial, Telefone: nulo(dados.Telefone),
		Endereco: nulo(dados.Endereco), LogoAtualizadoEm: dados.LogoAtualizadoEm}
	if d := dados.Cnpj; len(d) == 14 {
		r.Cnpj = nulo(d[:2] + "." + d[2:5] + "." + d[5:8] + "/" + d[8:12] + "-" + d[12:])
	} else {
		r.Cnpj = nulo(d)
	}
	return r, nil
}
