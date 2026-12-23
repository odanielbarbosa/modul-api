// Package operacao é o Console de Operação da plataforma (no Java, br.com.modul.operacao): erros agrupados,
// desempenho, segurança, logs, Web Vitals, backups, deploys, saúde, alertas por e-mail, as filas de e-mails e de
// eventos, o uso das empresas e o gasto da Lia. O front são as telas em /console do modul-operacao
// (operacao.modul.ia.br/console; o antigo console.modulai.com.br só redireciona para lá), que também usa
// /operacao/empresas e /operacao/assistente na gestão do ModuLIA.
//
// Regra de ouro, a mesma do Java: nada é gravado por requisição. Requisições, erros, eventos de segurança, Web
// Vitals e logs são capturados em memória (pelos ganchos do internal/comum: web.Medida, logs.Copiar) e gravados em
// lote pela rotina de gravação (Rodar). Tudo tem retenção (expiraEm); como o DynamoDB Local de produção não apaga
// item vencido sozinho, a rotina diária de retenção apaga (e as leituras ignoram o que venceu).
//
// Modelagem (docs/MODELAGEM.md), na tabela operacao (GSI1):
//
//	REQMIN#<hora>      / <minuto>#<modulo>             requisições por minuto e módulo (14 dias)
//	REQHORA#<dia>      / <hora>#<modulo>               requisições por hora e módulo (90 dias)
//	REQDIA#<mês>       / <dia SP>#<modulo>             requisições por dia (São Paulo) e módulo (90 dias)
//	REQEND#<dia>       / <hora>#<método>#<rota>        requisições por hora e endpoint (90 dias)
//	REQENDDIA#<mês>    / <dia>#<método>#<rota>         requisições por dia e endpoint (90 dias)
//	ERRO#<id>          / ERRO                          grupo de erro; GSI1 = ERROS / <id>
//	ERRO#<id>          / AFETADA#<empresa>             empresa afetada pelo grupo
//	ERROFP#<fp>        / ERROFP                        fingerprint → grupo (único)
//	SEG#<dia>          / <hora>#<tipo>#...             eventos de segurança por hora (90 dias)
//	WV#<dia>           / <hora>#<rota>#<versão>#<m>    Web Vitals por hora (histograma, 90 dias)
//	LOG#<hora>         / <instante>#<seq>              linha de log (7 dias); GSI1 = TRACE#<4 primeiros> / <traceId>#...
//	BATIMENTO#<dia>    / <minuto>                      saúde por minuto (90 dias); BATIMENTOS / <dia> = resumo do dia
//	BACKUP#<id>        / BACKUP                        execução do backup (365 dias); GSI1 = BACKUPS / <fim>#<id>
//	DEPLOY#<id>        / DEPLOY                        deploy; GSI1 = DEPLOYS / <início>#<id>
//	DISPARO#<id>       / DISPARO                       e-mail de alerta (90 dias); GSI1 = DISPAROS / <quando>#<id>
//	ALERTAS            / CONFIG                        regras de alerta, resumo diário e destinatários
//	VISITAS#<mês SP>   / <dia SP>#<id do evento>       o que os visitantes fazem no site (13 meses)
//	CAMPANHA#CUSTOS    / <dia>_<uuid v5 do link>       o gasto de cada campanha por dia (sem prazo)
//	EMPRESA#<e>        / MARCOS                        1ª obra, 1ª mensagem e 1º lançamento da LIA, dias de uso, teste
//	EMPRESA#<e>        / QUALIFICACAO                  as respostas do Início (papel, obras, como controla)
//	EMPRESA#<e>        / ERRODIA#<dia>#<modulo>        erros da empresa por dia (90 dias, tela da Atividade)
//	EMPRESA#<e>        / LOGINFALHO#<hora>#<ip>#<email> logins falhos da empresa por hora (90 dias)
//	EMPRESA#<e>        / ERROAFETADO#<grupo>           espelho de AFETADA, para a exclusão da empresa
package operacao

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/limite"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/trava"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Codigo do módulo (acessos OPERACAO_VISUALIZAR / OPERACAO_EDITAR).
const Codigo = "OPERACAO"

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "operacao", Indices: 1}

// Acessos das rotas, os do Java.
const (
	acessoVisualizar       = "OPERACAO_VISUALIZAR"
	acessoEditar           = "OPERACAO_EDITAR"
	acessoGestaoVisualizar = "GESTAO_DO_NEGOCIO_VISUALIZAR"
	acessoGestaoEditar     = "GESTAO_DO_NEGOCIO_EDITAR"
)

// Empresa é o que o console lê de uma empresa (o main entrega o módulo plataforma).
type Empresa struct {
	ID           string
	RazaoSocial  string
	NomeFantasia string
	Cnpj         string
	Situacao     string
	// Telefone: só dígitos, DDD + número; vazio = não informado.
	Telefone string
	CriadaEm time.Time
	// ExclusaoPedidaEm: quando o operador pediu a exclusão (situação EXCLUINDO).
	ExclusaoPedidaEm time.Time
	// Secundaria: é outra empresa de uma conta que já existia (multiempresa).
	Secundaria bool
	// Origem é o último link antes do cadastro; Primeira, o que trouxe a pessoa ao site (vazia = o mesmo).
	Origem, Primeira Origem
}

// Origem é o anúncio ou link de onde veio o cadastro (vazia = não se sabe).
type Origem struct {
	Fonte, Midia, Campanha, Anuncio string
	// DaMeta e DoGoogle: o link trouxe o identificador de clique da rede (fbclid, gclid).
	DaMeta, DoGoogle bool
}

// Usuario é o que o console lê de um usuário.
type Usuario struct {
	Email          string
	Ativo          bool
	Acessos        []string
	UltimoAcessoEm time.Time
}

// Plataforma é o que o console pergunta ao módulo plataforma.
type Plataforma interface {
	// Empresas: todas, inclusive em exclusão.
	Empresas(ctx context.Context) ([]Empresa, error)
	// Usuarios de uma empresa.
	Usuarios(ctx context.Context, empresa tenant.EmpresaID) ([]Usuario, error)
	// Operadores da plataforma (os usuários sem empresa).
	Operadores(ctx context.Context) ([]Usuario, error)
}

// Licencas diz se a empresa tem acesso a um módulo (plano ou licença vigente).
type Licencas interface {
	EmpresaTemAcessoAoModulo(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
}

// Cobranca é o que o console pergunta ao módulo cobranca.
type Cobranca interface {
	// Recebido é quanto a empresa já pagou de assinatura, em centavos, sem o que foi estornado.
	Recebido(ctx context.Context, empresa tenant.EmpresaID) (int64, error)
}

// UsoDoAssistente é o uso da Lia por empresa e dia.
type UsoDoAssistente struct {
	EmpresaID     string
	Dia           string
	Pedidos       int64
	TokensEntrada int64
	TokensSaida   int64
}

// PrecosDoAssistente são os preços do provedor (texto decimal) e o modelo.
type PrecosDoAssistente struct {
	Modelo              string
	EntradaPorMilhaoUSD string
	SaidaPorMilhaoUSD   string
	CotacaoDolar        string
}

// Assistente é o que o console pergunta ao módulo lia.
type Assistente interface {
	UsoEntre(ctx context.Context, de, ate string) ([]UsoDoAssistente, error)
	Precos() PrecosDoAssistente
}

// Deps do módulo.
type Deps struct {
	Dynamo     *dynamo.Cliente
	Relogio    relogio.Relogio
	Fila       *fila.Fila
	Travas     *trava.Travas
	Limites    *limite.Limites
	Plataforma Plataforma
	Licencas   Licencas
	Assistente Assistente
	Cobranca   Cobranca
}

// Config do módulo (modul.operacao do Java).
type Config struct {
	// Versao no ar (MODUL_VERSAO): a do deploy e a que resolve um erro do backend.
	Versao string
	// TokenDeBackup (BACKUP_NOTIFICAR_TOKEN): autentica o POST /operacao/backups; vazio = endpoint desligado (404).
	TokenDeBackup string
	// URLDoConsole: o link dos e-mails de alerta, as telas do console no modul-operacao (MODUL_CONSOLE_URL;
	// em prod, https://<OPERACAO_DOMAIN>/console).
	URLDoConsole string
	// EmailConfigurado: há servidor SMTP (sem ele, os e-mails só vão para o log).
	EmailConfigurado bool
	// LogsLigados: as linhas de log vão para a aba Logs (MODUL_LOGS_NO_CONSOLE, padrão ligado).
	LogsLigados bool
	// CookieSeguro: os cookies da visita ao site só vão por https (falso só em dev).
	CookieSeguro bool
	// CaminhoDoDisco medido pela saúde ("/" se vazio).
	CaminhoDoDisco string
}

// Limites em memória e tetos por hora (os padrões do application.yml do Java).
const (
	capacidadeDeErros             = 1000
	limiteDeChaves                = 10_000
	novasLinhasDeSegurancaPorHora = 1000
	novosErrosDoFrontPorHora      = 20
	novasChavesDeWebVitalsPorHora = 200
	capacidadeDeLogs              = 20_000
)

// Modulo Console de Operação.
type Modulo struct {
	c          *dynamo.Cliente
	tabela     string
	relogio    relogio.Relogio
	fila       *fila.Fila
	travas     *trava.Travas
	limites    *limite.Limites
	plataforma Plataforma
	licencas   Licencas
	assistente Assistente
	cobranca   Cobranca
	cfg        Config

	requisicoes *capturaDeRequisicoes
	erros       *capturaDeErros
	seguranca   *capturaDeSeguranca
	webVitals   *capturaDeWebVitals
	visitas     *capturaDeVisitas
	marcos      *capturaDeMarcos
	logs        *capturaDeLogs
	excluidas   *empresasExcluidas
	alertas     *avaliador
	saude       sonda
}

// Novo cria o módulo.
func Novo(d Deps, cfg Config) *Modulo {
	if cfg.Versao == "" {
		cfg.Versao = "dev"
	}
	if cfg.CaminhoDoDisco == "" {
		cfg.CaminhoDoDisco = "/"
	}
	m := &Modulo{c: d.Dynamo, tabela: d.Dynamo.Tabela(Tabela.Nome), relogio: d.Relogio, fila: d.Fila,
		travas: d.Travas, limites: d.Limites, plataforma: d.Plataforma, licencas: d.Licencas,
		assistente: d.Assistente, cobranca: d.Cobranca, cfg: cfg}
	m.excluidas = novasEmpresasExcluidas(d.Relogio)
	m.requisicoes = novaCapturaDeRequisicoes()
	m.erros = novaCapturaDeErros()
	m.seguranca = novaCapturaDeSeguranca(m.excluidas)
	m.webVitals = novaCapturaDeWebVitals()
	m.visitas = &capturaDeVisitas{}
	m.marcos = novaCapturaDeMarcos()
	m.logs = novaCapturaDeLogs(cfg.LogsLigados)
	m.alertas = &avaliador{}
	m.saude = sondaPadrao{m: m}
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

// Rotas públicas (sem token): o backup.sh, a telemetria do navegador e os erros do front.
const (
	rotaBackups    = "/operacao/backups"
	rotaWebVitals  = "/operacao/web-vitals"
	rotaCsp        = "/operacao/csp"
	rotaErrosFront = "/erros-front"
)

// Rotas do módulo, com os acessos do Java (OperacaoModulo): GET /operacao/empresas, /operacao/campanhas e /operacao/assistente pedem
// GESTAO_DO_NEGOCIO_VISUALIZAR; o resto de /operacao, OPERACAO_VISUALIZAR (GET) ou OPERACAO_EDITAR (escrita). Além do
// Java, só o operador da plataforma (sem empresa) entra: um membro de empresa com o acesso recebe 403. As rotas da Lia
// por empresa (/operacao/empresas/{empresaId}/lia) ficam no módulo lia.
func (m *Modulo) Rotas(rt *web.Roteador) {
	ver, editar := m.doOperador(acessoVisualizar), m.doOperador(acessoEditar)
	rt.Handle("GET /operacao/visao-geral", ver(m.visaoGeral))
	rt.Handle("GET /operacao/desempenho", ver(m.desempenho))
	rt.Handle("GET /operacao/consultas-lentas", ver(m.consultasLentas))
	rt.Handle("GET /operacao/seguranca", ver(m.painelDeSeguranca))
	rt.Handle("GET /operacao/erros", ver(m.listarErros))
	rt.Handle("GET /operacao/erros/{id}", ver(m.buscarErro))
	rt.Handle("PUT /operacao/erros/{id}/status", editar(m.alterarStatusDoErro))
	rt.Handle("GET /operacao/logs", ver(m.listarLogs))
	rt.Handle("GET /operacao/logs/trace/{traceId}", ver(m.buscarTrace))
	rt.Handle("GET "+rotaWebVitals, ver(m.consultarWebVitals))
	rt.Handle("POST "+rotaWebVitals, web.Handler(m.registrarWebVitals))
	rt.Handle("POST "+rotaCsp, web.Handler(m.registrarCsp))
	rt.Handle("GET "+rotaBackups, ver(m.listarBackups))
	rt.Handle("POST "+rotaBackups, web.Handler(m.registrarBackup))
	rt.Handle("GET /operacao/deploys", ver(m.listarDeploys))
	rt.Handle("GET /operacao/tarefas", ver(m.listarTarefas))
	rt.Handle("GET /operacao/alertas", ver(m.consultarAlertas))
	rt.Handle("PUT /operacao/alertas", editar(m.alterarAlertas))
	rt.Handle("POST /operacao/alertas/teste", editar(m.enviarAlertaDeTeste))
	rt.Handle("GET /operacao/alertas/disparos", ver(m.listarDisparos))
	rt.Handle("GET /operacao/emails", ver(m.listarEmails))
	rt.Handle("POST /operacao/emails/{id}/reenviar", editar(m.reenviarEmail))
	rt.Handle("GET /operacao/eventos", ver(m.listarEventos))
	rt.Handle("POST /operacao/eventos/{id}/reprocessar", editar(m.reprocessarEvento))
	rt.Handle("GET /operacao/exclusoes-de-empresas", ver(m.listarExclusoes))
	gestao := m.doOperador(acessoGestaoVisualizar)
	rt.Handle("GET /operacao/empresas", gestao(m.listarEmpresas))
	rt.Handle("GET /operacao/campanhas", gestao(m.listarCampanhas))
	rt.Handle("PUT /operacao/campanhas/empresas/{empresaId}/teste", m.doOperador(acessoGestaoEditar)(m.marcarEmpresaDeTeste))
	rt.Handle("POST /operacao/campanhas/custos", m.doOperador(acessoGestaoEditar)(m.lancarCusto))
	rt.Handle("DELETE /operacao/campanhas/custos/{id}", m.doOperador(acessoGestaoEditar)(m.excluirCusto))
	rt.Handle("POST "+rotaEventosDoSite, web.Handler(m.registrarEventoDoSite))
	rt.Handle("POST "+rotaLancamentoDaLia, auth.ExigirEmpresa(web.Handler(m.registrarLancamentoDaLia)))
	daMinhaEmpresa := func(h web.Handler) http.Handler {
		return auth.ExigirAcesso(acessoDaMinhaEmpresa)(auth.ExigirEmpresa(h))
	}
	rt.Handle("GET "+rotaDaQualificacao, daMinhaEmpresa(m.lerQualificacao))
	rt.Handle("PUT "+rotaDaQualificacao, daMinhaEmpresa(m.gravarQualificacao))
	rt.Handle("GET /operacao/assistente", gestao(m.consultarAssistente))
	rt.Handle("POST "+rotaErrosFront, web.Handler(m.registrarErroDoFront))
}

// RotasSemIdempotencia são as do @SemIdempotencia do Java (backup.sh, telemetria e erros do navegador).
func (m *Modulo) RotasSemIdempotencia() []string {
	return []string{rotaBackups, rotaWebVitals, rotaCsp, rotaErrosFront, rotaEventosDoSite, rotaLancamentoDaLia}
}

var errSoOperador = erros.Novo(erros.AcessoNegado, "COMUM.ACESSO_NEGADO",
	"Seu usuário não tem permissão para esta operação.")

// doOperador exige o acesso (403 COMUM.ACESSO_NEGADO sem ele) e o operador da plataforma.
func (m *Modulo) doOperador(acesso string) func(web.Handler) http.Handler {
	return func(h web.Handler) http.Handler {
		return auth.ExigirAcesso(acesso)(web.Handler(func(w http.ResponseWriter, r *http.Request) error {
			if u, _ := auth.UsuarioDoContexto(r.Context()); !u.Operador() {
				return errSoOperador
			}
			return h(w, r)
		}))
	}
}

// dadosInvalidos é o 422 OPERACAO.DADOS_INVALIDOS (DadosInvalidosException do Java).
func dadosInvalidos(mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "OPERACAO.DADOS_INVALIDOS", mensagem)
}

func naoEncontrado(codigo, mensagem string) error {
	return erros.Novo(erros.NaoEncontrado, "OPERACAO."+codigo, mensagem)
}

// requisicaoInvalida é o 400 COMUM.REQUISICAO_INVALIDA do Spring (parâmetro de tipo errado).
func requisicaoInvalida(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", mensagem)
}

// vazio diz se o texto não tem nada além de espaços.
func vazio(s string) bool { return strings.TrimSpace(s) == "" }
