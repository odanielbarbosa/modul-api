// Package licencas é o módulo dono de contratos, licenças, planos e da chave liga/desliga dos módulos (no Java,
// contratolicenca). Responde o que a empresa pode usar e, pelo subpacote api, bloqueia as rotas dos módulos de
// negócio sem licença.
//
// Tabela licencas (uma por módulo):
//   - EMPRESA#<e> / CONTRATACAO: as licenças da empresa (um mapa por módulo) e o plano dela, num item só (são
//     poucas e sempre lidas juntas). Com plano, GSI1 = PLANO#<id> / <empresa>, para contar as empresas do plano;
//   - EMPRESA#<e> / CONTRATO#<id>: os contratos (histórico);
//   - PLANOS / PLANO#<id> e PLANOS / CODIGO#<codigo>: os planos da plataforma (poucos, numa partição) e o código
//     único de cada um;
//   - EMPRESA#<titular> / EMPRESA_EXTRA#<id>: as empresas extras liberadas para a conta (empresas_extras.go);
//   - MODULOS_DESLIGADOS / <codigo>: os módulos que o operador desligou para todas as empresas.
package licencas

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	"github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// Tabela do módulo: GSI1 conta as empresas de cada plano.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "licencas", Indices: 1}

// Acessos das rotas de gestão (recurso LICENCAS do catálogo, só do operador da plataforma).
const (
	acessoVisualizar = "LICENCAS_VISUALIZAR"
	acessoEditar     = "LICENCAS_EDITAR"
)

// fuso das datas de validade: o "hoje" do Java é o de São Paulo (sem horário de verão desde 2019).
var fuso = time.FixedZone("America/Sao_Paulo", -3*60*60)

// tempoDoCache: a resposta "a empresa pode usar o módulo?" vale por até 60 s, como no Java. As mudanças feitas
// por esta instância limpam o cache na hora.
const tempoDoCache = time.Minute

// Empresas diz se a empresa existe e está ativa. Quem implementa é o módulo plataforma (ainda sem api): sem ela, a
// checagem fica de fora (ver o roteiro, fase 2).
type Empresas interface {
	EmpresaAtiva(ctx context.Context, empresa tenant.EmpresaID) (bool, error)
	// Titular é a titular da conta da empresa (ela mesma, se é a titular): a secundária herda o plano e as licenças.
	Titular(ctx context.Context, empresa tenant.EmpresaID) (tenant.EmpresaID, error)
}

// Config do módulo.
type Config struct {
	// DesligadosPorAmbiente são os módulos desligados neste ambiente (MODUL_MODULOS_DESLIGADOS).
	DesligadosPorAmbiente []string
}

// Deps do módulo.
type Deps struct {
	Dynamo  *dynamo.Cliente
	Relogio relogio.Relogio
	// Empresas é opcional até a integração com a plataforma.
	Empresas Empresas
	// Auditoria grava a trilha das licenças, contratos e plano da empresa; nil = auditoriaapi.Desligada.
	Auditoria auditoriaapi.Trilha
}

// Modulo licencas. Implementa api.Licencas.
type Modulo struct {
	relogio   relogio.Relogio
	empresas  Empresas
	trilha    auditoriaapi.Trilha
	s         store
	ambiente  map[string]bool
	acesso    *cache[string, bool]
	desligado *cache[struct{}, map[string]desligado]
}

var _ api.Licencas = (*Modulo)(nil)

// Novo cria o módulo. Como no Java, módulo desconhecido ou sem rota própria em DesligadosPorAmbiente impede a
// subida.
func Novo(d Deps, cfg Config) (*Modulo, error) {
	ambiente := map[string]bool{}
	for _, codigo := range cfg.DesligadosPorAmbiente {
		if catalogo.Retirado(codigo) {
			slog.Warn("MODUL_MODULOS_DESLIGADOS: módulo retirado do catálogo, ignorado", "modulo", codigo)
			continue
		}
		m, ok := catalogo.Buscar(codigo)
		if !ok {
			return nil, fmt.Errorf("MODUL_MODULOS_DESLIGADOS: módulo desconhecido %s", codigo)
		}
		if m.PrefixoAPI == "" {
			return nil, fmt.Errorf("MODUL_MODULOS_DESLIGADOS: %s não tem rota própria e não pode ser desligado", m.Codigo)
		}
		ambiente[m.Codigo] = true
	}
	trilha := d.Auditoria
	if trilha == nil {
		trilha = auditoriaapi.Desligada{}
	}
	m := &Modulo{
		relogio: d.Relogio, empresas: d.Empresas, trilha: trilha, ambiente: ambiente,
		s:         store{c: d.Dynamo, tabela: d.Dynamo.Tabela(Tabela.Nome)},
		acesso:    novoCache[string, bool](d.Relogio, tempoDoCache),
		desligado: novoCache[struct{}, map[string]desligado](d.Relogio, tempoDoCache),
	}
	m.s.auditar = m.auditarContratacao
	return m, nil
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

// Rotas do módulo. As de gestão são do operador da plataforma (LICENCAS_*); /modulos é da empresa do token.
func (m *Modulo) Rotas(rt *web.Roteador) {
	rt.Handle("GET /plataforma/modulos", m.doOperador(acessoVisualizar, m.listarModulosDaPlataforma))
	rt.Handle("PUT /plataforma/modulos/{codigo}", m.doOperador(acessoEditar, m.ligarModulo))

	rt.Handle("GET /modulos", auth.ExigirEmpresa(web.Handler(m.meusModulos)))
	rt.Handle("GET /modulos/catalogo", auth.Exigir(web.Handler(m.catalogoDeModulos)))

	rt.Handle("GET /empresas/{empresaId}/licencas", m.doOperador(acessoVisualizar, m.listarLicencas))
	rt.Handle("POST /empresas/{empresaId}/licencas", m.doOperador(acessoEditar, m.concederLicenca))
	rt.Handle("POST /empresas/{empresaId}/licencas/{modulo}/suspender", m.doOperador(acessoEditar, m.suspenderLicenca))
	rt.Handle("POST /empresas/{empresaId}/licencas/{modulo}/reativar", m.doOperador(acessoEditar, m.reativarLicenca))

	rt.Handle("GET /empresas/{empresaId}/empresas-extras", m.doOperador(acessoVisualizar, m.consultarEmpresasExtras))
	rt.Handle("POST /empresas/{empresaId}/empresas-extras", m.doOperador(acessoEditar, m.liberarEmpresasExtras))
	rt.Handle("POST /empresas/{empresaId}/empresas-extras/{id}/revogar", m.doOperador(acessoEditar, m.revogarEmpresaExtra))

	rt.Handle("GET /empresas/{empresaId}/plano", m.doOperador(acessoVisualizar, m.buscarPlanoDaEmpresa))
	rt.Handle("PUT /empresas/{empresaId}/plano", m.doOperador(acessoEditar, m.atribuirPlano))
	rt.Handle("DELETE /empresas/{empresaId}/plano", m.doOperador(acessoEditar, m.removerPlanoDaEmpresa))

	rt.Handle("POST /contratos-de-licenca", m.doOperador(acessoEditar, m.criarContrato))

	rt.Handle("GET /planos", m.doOperador(acessoVisualizar, m.listarPlanos))
	rt.Handle("POST /planos", m.doOperador(acessoEditar, m.criarPlano))
	rt.Handle("GET /planos/{id}", m.doOperador(acessoVisualizar, m.buscarPlano))
	rt.Handle("PUT /planos/{id}", m.doOperador(acessoEditar, m.editarPlano))
	rt.Handle("DELETE /planos/{id}", m.doOperador(acessoEditar, m.excluirPlano))

	// público: os planos à venda, para a landing
	rt.Handle("GET /site/planos", web.Handler(m.planosNoSite))
}

var errSoOperador = erros.Novo(erros.AcessoNegado, "COMUM.ACESSO_NEGADO",
	"Seu usuário não tem permissão para esta operação.")

// doOperador: o acesso (403 COMUM.ACESSO_NEGADO sem ele, como a regra de rota do Java) e, além do Java, só o
// operador da plataforma: é quem escolhe a empresa do caminho (tenant.ParaOperador).
func (m *Modulo) doOperador(acesso string, h web.Handler) http.Handler {
	return auth.ExigirAcesso(acesso)(web.Handler(func(w http.ResponseWriter, r *http.Request) error {
		if u, _ := auth.UsuarioDoContexto(r.Context()); !u.Operador() {
			return errSoOperador
		}
		return h(w, r)
	}))
}

var errIDInvalido = func(nome, valor string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
		"Parâmetro '"+nome+"' inválido: "+valor)
}

// empresaDoCaminho é a empresa sobre a qual o operador age ({empresaId} do caminho).
func empresaDoCaminho(r *http.Request) (tenant.EmpresaID, error) {
	valor := r.PathValue("empresaId")
	id, err := uuid.Parse(valor)
	if err != nil || id == uuid.Nil {
		return tenant.EmpresaID{}, errIDInvalido("empresaId", valor)
	}
	return tenant.ParaOperador(id), nil
}

func idDoCaminho(r *http.Request) (uuid.UUID, error) {
	valor := r.PathValue("id")
	id, err := uuid.Parse(valor)
	if err != nil {
		return uuid.Nil, errIDInvalido("id", valor)
	}
	return id, nil
}

// hoje no fuso de São Paulo, como AAAA-MM-DD.
func (m *Modulo) hoje() string { return m.relogio.Agora().In(fuso).Format(time.DateOnly) }

// exigirEmpresaAtiva: 422 CONTRATO_LICENCA.EMPRESA_INATIVA, quando a plataforma diz (ver Deps.Empresas).
func (m *Modulo) exigirEmpresaAtiva(ctx context.Context, e tenant.EmpresaID) error {
	if m.empresas == nil {
		return nil
	}
	ativa, err := m.empresas.EmpresaAtiva(ctx, e)
	if err != nil {
		return err
	}
	if !ativa {
		return dadosInvalidos("EMPRESA_INATIVA", "Empresa inexistente ou inativa.")
	}
	return nil
}

// normalizar: maiúsculo e sem espaços; vazio → 422 CONTRATO_LICENCA.DADOS_INVALIDOS. Não exige que o módulo exista
// (licenças antigas continuam gerenciáveis).
func normalizar(modulo string) (string, error) {
	if strings.TrimSpace(modulo) == "" {
		return "", dadosInvalidos("DADOS_INVALIDOS", "Módulo é obrigatório.")
	}
	return strings.ToUpper(strings.TrimSpace(modulo)), nil
}

// exigirModuloDeNegocio normaliza e exige um módulo de NEGÓCIO ligado do catálogo.
func (m *Modulo) exigirModuloDeNegocio(ctx context.Context, modulo string) (string, error) {
	codigo, err := normalizar(modulo)
	if err != nil {
		return "", err
	}
	negocio, err := m.negocioLigados(ctx)
	if err != nil {
		return "", err
	}
	aceitos := make([]string, 0, len(negocio))
	for _, n := range negocio {
		if n.Codigo == codigo {
			return codigo, nil
		}
		aceitos = append(aceitos, n.Codigo)
	}
	return "", dadosInvalidos("MODULO_INVALIDO",
		"Módulo inválido: "+modulo+". Valores aceitos: "+strings.Join(aceitos, ", ")+".")
}

// negocioLigados são os módulos de NEGÓCIO ligados agora, na ordem do catálogo (o que /modulos lista).
func (m *Modulo) negocioLigados(ctx context.Context) ([]catalogo.Modulo, error) {
	var lista []catalogo.Modulo
	for _, mod := range catalogo.Modulos() {
		if mod.Tipo != catalogo.Negocio {
			continue
		}
		ligado, err := m.ModuloLigado(ctx, mod.Codigo)
		if err != nil {
			return nil, err
		}
		if ligado {
			lista = append(lista, mod)
		}
	}
	return lista, nil
}

func dadosInvalidos(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "CONTRATO_LICENCA."+codigo, mensagem)
}

// titularDe é a empresa cujo plano e licenças valem para e: a titular da conta (sem a plataforma, a própria e).
func (m *Modulo) titularDe(ctx context.Context, e tenant.EmpresaID) (tenant.EmpresaID, error) {
	if m.empresas == nil || !e.Valida() {
		return e, nil
	}
	return m.empresas.Titular(ctx, e)
}

// contratacaoQueVale é a contratação que vale para a empresa: a da titular da conta.
func (m *Modulo) contratacaoQueVale(ctx context.Context, e tenant.EmpresaID) (contratacao, error) {
	titular, err := m.titularDe(ctx, e)
	if err != nil {
		return contratacao{}, err
	}
	c, _, err := m.s.lerContratacao(ctx, titular, false)
	return c, err
}
