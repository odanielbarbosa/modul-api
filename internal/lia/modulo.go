// Package lia é a Lia, a assistente da plataforma (botão flutuante no front). Transforma um
// pedido em texto numa AJUDA (como usar telas e configurações) ou numa PROPOSTA de ação de outro módulo (ação +
// valores + faltando, que o front abre no formulário real do módulo). Nunca grava dado de negócio.
//
// "Meio a meio", como no Java: a ajuda é de todo membro de empresa, sem licença (GET /lia/status e
// POST /lia/interpretar pedem só autenticação e o módulo ligado); as ações são da licença LIA e de quem
// tem LIA_VISUALIZAR. Com a licença, cada pedido gasta 1 do SALDO DA LIA (a franquia do mês do plano, depois os
// pacotes extras que a gestão do ModuLIA lança); a cota diária vira só trava técnica.
//
// Modelagem (docs/MODELAGEM.md), na partição da empresa (PK = EMPRESA#<id>):
//
//	SK = USO#<AAAA-MM-DD>       pedidos e tokens de entrada e saída do dia (TTL de 400 dias); GSI1 = USO / dia#empresa
//	SK = FRANQUIA#<AAAA-MM>     quanto da franquia do mês foi gasto
//	SK = PACOTE#<id>            pacote extra de pedidos (quantidade, restante, validade, valor em centavos)
package lia

import (
	"context"
	"net/http"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Codigo do módulo (licença e acessos).
const Codigo = "LIA"

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "lia", Indices: 1}

// Licencas é o que o assistente pergunta ao módulo licencas (o main entrega o próprio licencas.Modulo).
type Licencas interface {
	// ModuloLigado: o módulo não está desligado (pelo ambiente nem pelo operador).
	ModuloLigado(ctx context.Context, modulo string) (bool, error)
	// EmpresaTemAcessoAoModulo: plano ou licença vigente.
	EmpresaTemAcessoAoModulo(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
	// PedidosDaLiaPorMes do plano da empresa; nil = vale a franquia padrão.
	PedidosDaLiaPorMes(ctx context.Context, empresa tenant.EmpresaID) (*int, error)
}

// Empresas dá a razão social de uma empresa (o main entrega o módulo plataforma); falso = não existe.
type Empresas interface {
	RazaoSocial(ctx context.Context, empresa tenant.EmpresaID) (string, bool, error)
}

// Categorias dá as categorias ativas do Financeiro da empresa (o main entrega o módulo financeiro).
type Categorias interface {
	CategoriasAtivas(ctx context.Context, empresa tenant.EmpresaID) ([]Categoria, error)
}

// Deps do módulo.
type Deps struct {
	Dynamo        *dynamo.Cliente
	Relogio       relogio.Relogio
	Licencas      Licencas
	Empresas      Empresas
	Interpretador Interpretador
	// Categorias é opcional: sem ele, a Lia deduz a categoria pelo assunto.
	Categorias Categorias
}

// Config do módulo (modul.cognitivo do Java).
type Config struct {
	// PedidosPorDia: trava técnica por dia da empresa COM a licença (MODUL_LIA_COTA_DIARIA, padrão 200).
	PedidosPorDia int
	// PedidosDeAjudaPorDia: cota diária da empresa SEM a licença (MODUL_LIA_AJUDA_POR_DIA, padrão 20).
	PedidosDeAjudaPorDia int
	// TamanhoMaximoDoTexto do pedido (1000).
	TamanhoMaximoDoTexto int
	// FranquiaPadraoPorMes: saldo da Lia por mês da empresa cujo plano não diz (MODUL_LIA_FRANQUIA_PADRAO, 300).
	FranquiaPadraoPorMes int
	// PedidosGlobaisPorDia: teto de pedidos ao provedor por dia somando TODAS as empresas (MODUL_LIA_TETO_DIARIO,
	// padrão 3000). Os limites acima são por empresa; sem este, um script criando empresas em trial faria a conta do
	// provedor crescer sem fim. 0 = sem teto.
	PedidosGlobaisPorDia int
	// Precos do provedor, para o custo estimado no Console (decimais em texto, sem ponto flutuante).
	Precos Precos
}

// Precos do provedor: US$ por 1 milhão de tokens de entrada e de saída e a cotação (R$ por US$), como texto decimal
// (MODUL_LIA_PRECO_ENTRADA_USD 0.30, MODUL_LIA_PRECO_SAIDA_USD 2.50, MODUL_LIA_COTACAO_DOLAR 5.40).
type Precos struct {
	EntradaPorMilhaoUSD string
	SaidaPorMilhaoUSD   string
	CotacaoDolar        string
}

// ConfigPadrao são os valores padrão do Java.
func ConfigPadrao() Config {
	return Config{PedidosPorDia: 200, PedidosDeAjudaPorDia: 20, TamanhoMaximoDoTexto: 1000, FranquiaPadraoPorMes: 300,
		PedidosGlobaisPorDia: 3000, Precos: Precos{EntradaPorMilhaoUSD: "0.30", SaidaPorMilhaoUSD: "2.50", CotacaoDolar: "5.40"}}
}

// Modulo Lia.
type Modulo struct {
	c             *dynamo.Cliente
	tabela        string
	relogio       relogio.Relogio
	licencas      Licencas
	empresas      Empresas
	interpretador Interpretador
	categorias    Categorias
	cfg           Config
}

// Novo cria o módulo.
func Novo(d Deps, cfg Config) *Modulo {
	padrao := ConfigPadrao()
	if cfg.TamanhoMaximoDoTexto <= 0 {
		cfg.TamanhoMaximoDoTexto = padrao.TamanhoMaximoDoTexto
	}
	if cfg.Precos == (Precos{}) {
		cfg.Precos = padrao.Precos
	}
	return &Modulo{c: d.Dynamo, tabela: d.Dynamo.Tabela(Tabela.Nome), relogio: d.Relogio, licencas: d.Licencas,
		empresas: d.Empresas, interpretador: d.Interpretador, categorias: d.Categorias, cfg: cfg}
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

const (
	rotaStatus      = "/lia/status"
	rotaInterpretar = "/lia/interpretar"
)

// Acessos da gestão do ModuLIA (recurso GESTAO_DO_NEGOCIO do módulo OPERACAO).
const (
	acessoGestaoVisualizar = "GESTAO_DO_NEGOCIO_VISUALIZAR"
	acessoGestaoEditar     = "GESTAO_DO_NEGOCIO_EDITAR"
)

// Rotas do módulo:
//   - GET /lia/status e POST /lia/interpretar: todo membro autenticado (sem licença), com o módulo
//     ligado (senão 404 COMUM.NAO_ENCONTRADO); o operador, sem empresa, leva 403 COMUM.OPERADOR_SEM_EMPRESA;
//   - GET /operacao/empresas/{empresaId}/lia e POST .../lia/pacotes: a gestão do ModuLIA (no Java, no módulo
//     operacao), com GESTAO_DO_NEGOCIO_VISUALIZAR / _EDITAR e só o operador da plataforma.
func (m *Modulo) Rotas(rt *web.Roteador) {
	rt.Handle("GET "+rotaStatus, m.daEmpresa(m.status))
	rt.Handle("POST "+rotaInterpretar, m.daEmpresa(m.interpretar))
	rt.Handle("GET /operacao/empresas/{empresaId}/lia", m.doOperador(acessoGestaoVisualizar, m.consultarLia))
	rt.Handle("POST /operacao/empresas/{empresaId}/lia/pacotes", m.doOperador(acessoGestaoEditar, m.lancarPacote))
}

// RotasSemIdempotencia diz que pedir à Lia não grava dado de negócio (o @SemIdempotencia do Java).
func (m *Modulo) RotasSemIdempotencia() []string { return []string{rotaInterpretar} }

// daEmpresa: autenticado → módulo ligado (404) → membro de empresa (403 para o operador). Sem licença: a ajuda é
// gratuita.
func (m *Modulo) daEmpresa(h web.Handler) http.Handler {
	return auth.Exigir(web.Handler(func(w http.ResponseWriter, r *http.Request) error {
		ligado, err := m.licencas.ModuloLigado(r.Context(), Codigo)
		if err != nil {
			return err
		}
		if !ligado {
			return erros.Novo(erros.NaoEncontrado, "COMUM.NAO_ENCONTRADO", "Módulo "+Codigo+" desligado.")
		}
		if _, ok := tenant.DoContexto(r.Context()); !ok {
			return erros.OperadorSemEmpresa
		}
		return h(w, r)
	}))
}

var errSoOperador = erros.Novo(erros.AcessoNegado, "COMUM.ACESSO_NEGADO",
	"Seu usuário não tem permissão para esta operação.")

// doOperador: o acesso (403 COMUM.ACESSO_NEGADO sem ele) e, além do Java, só o operador da plataforma: é quem escolhe
// a empresa do caminho (tenant.ParaOperador).
func (m *Modulo) doOperador(acesso string, h web.Handler) http.Handler {
	return auth.ExigirAcesso(acesso)(web.Handler(func(w http.ResponseWriter, r *http.Request) error {
		if u, _ := auth.UsuarioDoContexto(r.Context()); !u.Operador() {
			return errSoOperador
		}
		return h(w, r)
	}))
}

// regra é um 422 LIA.<codigo>.
func regra(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, Codigo+"."+codigo, mensagem)
}

// ---------------------------------------------------------------------------------------------------------------
// Datas no fuso do negócio

// fuso das datas de negócio ("hoje", mês da franquia), o mesmo do Java.
var fuso = carregarFuso()

func carregarFuso() *time.Location {
	l, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		return time.FixedZone("BRT", -3*60*60)
	}
	return l
}

const formatoDeDia = "2006-01-02"

// hoje no fuso do negócio (meia-noite UTC por dentro).
func (m *Modulo) hoje() time.Time {
	l := m.relogio.Agora().In(fuso)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, time.UTC)
}

func primeiroDoMes(dia time.Time) time.Time {
	return time.Date(dia.Year(), dia.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// maisMeses é o plusMonths do Java: o dia que não existe no mês vira o último dia dele (31/01 + 1 = 28/02).
func maisMeses(dia time.Time, meses int) time.Time {
	primeiro := time.Date(dia.Year(), dia.Month()+time.Month(meses), 1, 0, 0, 0, 0, time.UTC)
	ultimo := primeiro.AddDate(0, 1, -1).Day()
	return time.Date(primeiro.Year(), primeiro.Month(), min(dia.Day(), ultimo), 0, 0, 0, 0, time.UTC)
}

// ---------------------------------------------------------------------------------------------------------------
// Saldo da Lia

// Saldo de pedidos da Lia de uma empresa agora: a franquia do mês (renova todo dia 1º, não acumula), quanto já foi
// usado, o que resta dela, o que resta em pacotes e o total disponível.
type Saldo struct {
	FranquiaDoMes int    `json:"franquiaDoMes"`
	UsadosDoMes   int    `json:"usadosDoMes"`
	RestanteDoMes int    `json:"restanteDoMes"`
	EmPacotes     int    `json:"emPacotes"`
	Disponivel    int    `json:"disponivel"`
	RenovaEm      string `json:"renovaEm"`
}

// franquiaDoMes: a do plano da empresa; sem plano ou sem o número, a padrão.
func (m *Modulo) franquiaDoMes(ctx context.Context, e tenant.EmpresaID) (int, error) {
	n, err := m.licencas.PedidosDaLiaPorMes(ctx, e)
	if err != nil {
		return 0, err
	}
	if n == nil {
		return m.cfg.FranquiaPadraoPorMes, nil
	}
	return *n, nil
}

// saldo da empresa em hoje.
func (m *Modulo) saldo(ctx context.Context, e tenant.EmpresaID, hoje time.Time, lista []pacote) (Saldo, error) {
	mes := primeiroDoMes(hoje)
	franquia, err := m.franquiaDoMes(ctx, e)
	if err != nil {
		return Saldo{}, err
	}
	usados, err := m.usadosDaFranquia(ctx, e, mes)
	if err != nil {
		return Saldo{}, err
	}
	if lista == nil {
		if lista, err = m.pacotes(ctx, e); err != nil {
			return Saldo{}, err
		}
	}
	restante := max(0, franquia-usados)
	emPacotes := restanteEmPacotes(lista, hoje.Format(formatoDeDia))
	return Saldo{FranquiaDoMes: franquia, UsadosDoMes: usados, RestanteDoMes: restante, EmPacotes: emPacotes,
		Disponivel: restante + emPacotes, RenovaEm: maisMeses(mes, 1).Format(formatoDeDia)}, nil
}

// gasto diz de onde saiu o pedido, para devolver ao mesmo lugar se o provedor falhar. Pacote vazio = da franquia.
type gasto struct {
	mes    time.Time
	pacote string
}

// gastar 1 pedido: primeiro a franquia do mês, depois o pacote que vence antes. Falso = saldo zerado.
func (m *Modulo) gastar(ctx context.Context, e tenant.EmpresaID, hoje time.Time) (gasto, bool, error) {
	mes := primeiroDoMes(hoje)
	franquia, err := m.franquiaDoMes(ctx, e)
	if err != nil {
		return gasto{}, false, err
	}
	ok, err := m.gastarDaFranquia(ctx, e, mes, franquia)
	if err != nil || ok {
		return gasto{mes: mes}, ok, err
	}
	id, err := m.gastarDePacote(ctx, e, hoje.Format(formatoDeDia))
	if err != nil || id == "" {
		return gasto{}, false, err
	}
	return gasto{mes: mes, pacote: id}, true, nil
}

func (m *Modulo) devolver(ctx context.Context, e tenant.EmpresaID, g gasto) error {
	if g.pacote == "" {
		return m.devolverAFranquia(ctx, e, g.mes)
	}
	return m.devolverAoPacote(ctx, e, g.pacote)
}

// PrecosDoAssistente é o modelo em uso e quanto ele custa (para o Console estimar).
type PrecosDoAssistente struct {
	Modelo              string
	EntradaPorMilhaoUSD string
	SaidaPorMilhaoUSD   string
	CotacaoDolar        string
}

// Precos do provedor configurados, para o Console de Operação.
func (m *Modulo) Precos() PrecosDoAssistente {
	modelo := ""
	if m.interpretador != nil {
		modelo = m.interpretador.Modelo()
	}
	return PrecosDoAssistente{Modelo: modelo, EntradaPorMilhaoUSD: m.cfg.Precos.EntradaPorMilhaoUSD,
		SaidaPorMilhaoUSD: m.cfg.Precos.SaidaPorMilhaoUSD, CotacaoDolar: m.cfg.Precos.CotacaoDolar}
}
