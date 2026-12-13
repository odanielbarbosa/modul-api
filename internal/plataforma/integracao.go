package plataforma

import (
	"context"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// licencasDaEmpresaNova devolve o que a empresa nova passa a usar: os itens do contrato e das licenças, para a mesma
// transação que a cria, e os módulos liberados. Sem o módulo de licenças (testes da plataforma), nada a gravar e os
// módulos pedidos ou os do contrato padrão.
func (m *Modulo) licencasDaEmpresaNova(ctx context.Context, empresa tenant.EmpresaID, pedidos []string) (licencasapi.EmpresaNova, error) {
	if m.licencas == nil {
		modulos := pedidos
		if len(modulos) == 0 {
			modulos = catalogo.DoContratoPadrao()
		}
		return licencasapi.EmpresaNova{Modulos: modulos}, nil
	}
	return m.licencas.ItensDaEmpresaNova(ctx, empresa, pedidos)
}

// EmpresaAtiva diz se a empresa existe e está ativa (para o módulo de licenças).
func (m *Modulo) EmpresaAtiva(ctx context.Context, empresa tenant.EmpresaID) (bool, error) {
	return m.empresas.ativa(ctx, empresa)
}

// BuscarUsuario acha o usuário pelo id (para os avisos do financeiro).
func (m *Modulo) BuscarUsuario(ctx context.Context, id string) (Usuario, bool, error) {
	return m.usuarios.buscar(ctx, id)
}

// UsuarioNaEmpresa acha o usuário pelo id visto na empresa: os acessos e a situação de lá, se ele é membro por um
// vínculo; quem não é membro dela volta como o cadastro de origem (EmpresaID diferente: quem chama confere).
func (m *Modulo) UsuarioNaEmpresa(ctx context.Context, e tenant.EmpresaID, id string) (Usuario, bool, error) {
	u, ok, err := m.usuarios.buscar(ctx, id)
	if err != nil || !ok {
		return u, ok, err
	}
	u, err = m.naEmpresaOuOrigem(ctx, u, e)
	return u, err == nil, err
}

// trialDoCadastro devolve o trial do cadastro (todos os licenciáveis até fim, mais o plano padrão) para a transação
// que cria a empresa. Sem o módulo de licenças (testes da plataforma), nada a gravar e os licenciáveis.
func (m *Modulo) trialDoCadastro(ctx context.Context, empresa tenant.EmpresaID, fim string) (licencasapi.EmpresaNova, error) {
	if m.licencas == nil {
		return licencasapi.EmpresaNova{Modulos: catalogo.Licenciaveis()}, nil
	}
	return m.licencas.ItensDoCadastro(ctx, empresa, catalogo.Licenciaveis(), fim)
}

// UsuariosDaEmpresa lista os usuários da empresa (para os destinatários dos avisos dos Contratos).
func (m *Modulo) UsuariosDaEmpresa(ctx context.Context, e tenant.EmpresaID) ([]Usuario, error) {
	return m.usuarios.daEmpresa(ctx, e)
}

// RazaoSocial devolve a razão social da empresa (qualquer situação); falso = a empresa não existe (para a gestão do
// saldo da Lia no módulo lia).
func (m *Modulo) RazaoSocial(ctx context.Context, empresa tenant.EmpresaID) (string, bool, error) {
	e, ok, err := m.empresas.buscar(ctx, empresa.String())
	return e.RazaoSocial, ok, err
}

// Empresa devolve o cadastro da empresa (qualquer situação); falso = não existe (para a cobrança: razão social e CNPJ
// do pagador).
func (m *Modulo) Empresa(ctx context.Context, empresa tenant.EmpresaID) (Empresa, bool, error) {
	return m.empresas.buscar(ctx, empresa.String())
}

// Empresas lista todas as empresas, em qualquer situação (para o Console de Operação).
func (m *Modulo) Empresas(ctx context.Context) ([]Empresa, error) { return m.empresas.todas(ctx) }

// Operadores lista os operadores da plataforma (destinatários dos alertas do Console de Operação).
func (m *Modulo) Operadores(ctx context.Context) ([]Usuario, error) {
	return m.usuarios.consultarIndice(ctx, dynamo.Global("OPERADORES"))
}
