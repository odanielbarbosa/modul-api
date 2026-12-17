// Package atividade é o módulo Atividade da empresa (no Java, br.com.modul.atividade, código ATIVIDADE): a visão
// POR EMPRESA para o administrador dela, em quatro telas só de leitura:
//
//	GET /atividade/auditoria        trilha de auditoria (quem mudou o quê, quando), filtrada e paginada
//	GET /atividade/auditoria/{id}   um registro da trilha, com as alterações
//	GET /atividade/acessos          último acesso de cada usuário e logins falhos nas contas da empresa
//	GET /atividade/uso-e-plano      plano, módulos liberados, licenças e usuários ativos × limite
//	GET /atividade/erros            erros que afetaram a empresa, por dia e módulo (sem nada técnico)
//
// Módulo de negócio NÃO licenciável: toda empresa usa. Exige ATIVIDADE_VISUALIZAR. O membro vê só a própria empresa;
// o operador da plataforma escolhe a empresa pelo parâmetro empresaId. Não tem tabela: lê os outros módulos pelas
// portas (auditoria, plataforma, licenças e o Console de operação).
package atividade

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// Codigo do módulo.
const Codigo = "ATIVIDADE"

// AcessoVisualizar é o acesso das telas.
const AcessoVisualizar = Codigo + "_VISUALIZAR"

// Usuario da empresa com o último acesso (login ou refresh da sessão; nil = não entrou desde que o dado existe).
type Usuario struct {
	ID             uuid.UUID
	Nome, Email    string
	Ativo          bool
	UltimoAcessoEm *time.Time
}

// Usuarios lê os usuários de uma empresa (dono: módulo plataforma).
type Usuarios interface {
	UsuariosComUltimoAcesso(ctx context.Context, empresa tenant.EmpresaID) ([]Usuario, error)
	// UsuariosNoLimite é quantas pessoas ativas contam no limite do plano: as da conta inteira (a empresa titular e as
	// outras), cada uma uma vez.
	UsuariosNoLimite(ctx context.Context, empresa tenant.EmpresaID) (int, error)
}

// LoginFalho são os logins falhos numa conta da empresa numa hora, de um IP, com o e-mail já mascarado.
type LoginFalho struct {
	Hora       time.Time
	IP, Email  string
	Quantidade int64
}

// LoginsFalhos do período: o total e as linhas (as mais recentes primeiro, até o limite pedido).
type LoginsFalhos struct {
	Total  int64
	Linhas []LoginFalho
}

// ErrosDoDia são os erros que afetaram a empresa num dia (AAAA-MM-DD), num módulo ("" = fora de um módulo).
type ErrosDoDia struct {
	Dia, Modulo string
	Quantidade  int64
}

// Operacao lê os agregados por empresa do Console de operação (no Java, OperacaoApi.loginsFalhos e errosPorDia).
type Operacao interface {
	// LoginsFalhos nas contas da empresa entre inicio (inclusive) e fim (exclusive).
	LoginsFalhos(ctx context.Context, empresa tenant.EmpresaID, inicio, fim time.Time, limite int) (LoginsFalhos, error)
	// ErrosPorDia de primeiroDia a ultimoDia (AAAA-MM-DD, inclusive).
	ErrosPorDia(ctx context.Context, empresa tenant.EmpresaID, primeiroDia, ultimoDia string) ([]ErrosDoDia, error)
}

// SemOperacao é o Console que ainda não existe: nada a mostrar.
type SemOperacao struct{}

// LoginsFalhos não devolve nenhum.
func (SemOperacao) LoginsFalhos(context.Context, tenant.EmpresaID, time.Time, time.Time, int) (LoginsFalhos, error) {
	return LoginsFalhos{}, nil
}

// ErrosPorDia não devolve nenhum.
func (SemOperacao) ErrosPorDia(context.Context, tenant.EmpresaID, string, string) ([]ErrosDoDia, error) {
	return nil, nil
}

// Deps do módulo.
type Deps struct {
	Relogio    relogio.Relogio
	Licencas   licencasapi.Licencas
	Contratado licencasapi.Contratado
	Auditoria  auditoriaapi.Leitura
	Usuarios   Usuarios
	// Operacao: nil = SemOperacao.
	Operacao Operacao
}

// Modulo Atividade da empresa.
type Modulo struct {
	d Deps
}

// Novo cria o módulo.
func Novo(d Deps) *Modulo {
	if d.Operacao == nil {
		d.Operacao = SemOperacao{}
	}
	return &Modulo{d: d}
}

// Tabelas não devolve nenhuma (o módulo não tem dado próprio).
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return nil }

// Rotas do módulo.
func (m *Modulo) Rotas(rt *web.Roteador) {
	proteger := func(h web.Handler) http.Handler {
		return licencasapi.ExigirModulo(m.d.Licencas, Codigo)(auth.ExigirAcesso(AcessoVisualizar)(h))
	}
	rt.Handle("GET /atividade/auditoria", proteger(m.listarAuditoria))
	rt.Handle("GET /atividade/auditoria/{id}", proteger(m.buscarMudanca))
	rt.Handle("GET /atividade/acessos", proteger(m.acessos))
	rt.Handle("GET /atividade/uso-e-plano", proteger(m.usoEPlano))
	rt.Handle("GET /atividade/erros", proteger(m.erros))
}
