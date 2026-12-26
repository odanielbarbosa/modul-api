package plataforma

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Nome do cookie da sessão (o mesmo do Java) e o header anti-CSRF do refresh e do logout.
const (
	NomeDoCookie   = "modul_sessao"
	HeaderAntiCSRF = "X-Requested-With"
)

// Limites de tentativas (os do application.yml do Java).
var (
	limiteDoLogin          = regraDeLimite{"login", 20, time.Minute}
	limiteDoRefresh        = regraDeLimite{"refresh", 30, time.Minute}
	limiteDaTrocaDeSenha   = regraDeLimite{"trocar-senha", 10, 15 * time.Minute}
	limiteDoLoginPorEmail  = regraDeLimite{"login-por-email", 10, 15 * time.Minute}
	limiteDoLoginPorEmailE = regraDeLimite{"login-por-email-e-ip", 5, 15 * time.Minute}
	// Com o e-mail sob ataque, cada IP sem falhas ainda tenta: este é o teto dessas tentativas por e-mail, para um
	// ataque com muitos IPs não chutar a senha sem fim.
	limiteDoLoginSobAtaque = regraDeLimite{"login-sob-ataque", 30, time.Hour}
	limitePublico          = regraDeLimite{"publico", 10, 10 * time.Minute}
)

type regraDeLimite struct {
	nome   string
	maximo int
	janela time.Duration
}

func (m *Modulo) consumir(ctx context.Context, l regraDeLimite, chave string) error {
	return m.limites.Consumir(ctx, l.nome+"|"+chave, l.maximo, l.janela)
}

func (m *Modulo) devolver(ctx context.Context, l regraDeLimite, chave string) {
	if err := m.limites.Devolver(ctx, l.nome+"|"+chave, l.janela); err != nil {
		slog.WarnContext(ctx, "não deu para devolver a tentativa", "limite", l.nome, "erro", err.Error())
	}
}

// Respostas da API, com os campos do Java.
type respostaDoToken struct {
	Token           string    `json:"token"`
	Tipo            string    `json:"tipo"`
	ExpiraEm        time.Time `json:"expiraEm"`
	SenhaProvisoria bool      `json:"senhaProvisoria"`
}

func doToken(t auth.TokenEmitido) respostaDoToken {
	return respostaDoToken{t.Token, t.Tipo, t.ExpiraEm.UTC(), t.SenhaProvisoria}
}

type respostaDoUsuario struct {
	ID                     string   `json:"id"`
	EmpresaID              *string  `json:"empresaId"`
	Nome                   string   `json:"nome"`
	Usuario                string   `json:"usuario"`
	Email                  string   `json:"email"`
	Acessos                []string `json:"acessos"`
	Situacao               string   `json:"situacao"`
	SenhaProvisoria        bool     `json:"senhaProvisoria"`
	PrimeiroAcessoPendente bool     `json:"primeiroAcessoPendente"`
	Versao                 int64    `json:"versao"`
	Tipo                   string   `json:"tipo"`
	EmailConfirmado        bool     `json:"emailConfirmado"`
	// EmpresaDeOrigemID: a empresa da conta de onde a pessoa veio, quando ela é membro desta por um vínculo (null =
	// é desta empresa). EmpresaDeOrigemNome: o nome dela, nas telas de usuários.
	EmpresaDeOrigemID   *string `json:"empresaDeOrigemId"`
	EmpresaDeOrigemNome *string `json:"empresaDeOrigemNome"`
}

func doUsuario(u Usuario) respostaDoUsuario {
	r := respostaDoUsuario{
		ID: u.ID, Nome: u.Nome, Usuario: u.Login, Email: u.Email, Acessos: u.Acessos, Situacao: u.Situacao,
		SenhaProvisoria: u.SenhaProvisoria, PrimeiroAcessoPendente: u.PrimeiroAcessoPendente, Versao: u.Versao,
		Tipo: u.Tipo, EmailConfirmado: u.EmailConfirmadoEm != 0,
	}
	if r.Acessos == nil {
		r.Acessos = []string{}
	}
	if u.EmpresaID != "" {
		r.EmpresaID = &u.EmpresaID
	}
	if u.DeOutraEmpresa() {
		origem := u.OrigemID()
		r.EmpresaDeOrigemID = &origem
	}
	return r
}

var (
	errCredenciaisInvalidas = erros.Novo(erros.NaoAutorizado, "IDENTIDADE_ACESSO.CREDENCIAIS_INVALIDAS", "Credenciais inválidas.")
	errEmpresaInativa       = erros.Novo(erros.AcessoNegado, "IDENTIDADE_ACESSO.EMPRESA_INATIVA",
		"A empresa desta conta está inativa. Fale com o suporte.")
	errSessaoInvalida = erros.Novo(erros.NaoAutorizado, "IDENTIDADE_ACESSO.SESSAO_INVALIDA",
		"Sessão expirada ou encerrada. Entre de novo.")
	errSessaoReutilizada = erros.Novo(erros.NaoAutorizado, "IDENTIDADE_ACESSO.SESSAO_REUTILIZADA",
		"Esta sessão já tinha sido renovada: por segurança, ela foi encerrada em todos os lugares. Entre de novo.")
	errSessaoUsuarioInativo = erros.Novo(erros.NaoAutorizado, "COMUM.USUARIO_INATIVO",
		"Este usuário foi inativado. Fale com o administrador da sua empresa.")
	errSessaoEmpresaInativa = erros.Novo(erros.NaoAutorizado, "COMUM.EMPRESA_INATIVA",
		"A empresa desta conta está inativa. Fale com o suporte.")
	errSoOperadorNoComercial = erros.Novo(erros.AcessoNegado, "IDENTIDADE_ACESSO.SO_OPERADOR",
		"Este endereço é só para o operador da plataforma.")
	errSenhaProvisoriaNoComercial = erros.Novo(erros.AcessoNegado, "IDENTIDADE_ACESSO.SENHA_PROVISORIA",
		"Sua senha é provisória. Entre primeiro na Operação para criar a definitiva.")
	errSemHeaderAntiCSRF = erros.Novo(erros.AcessoNegado, "IDENTIDADE_ACESSO.X_REQUESTED_WITH_AUSENTE",
		"Requisição recusada: envie o header "+HeaderAntiCSRF+" (ex.: XMLHttpRequest).")
)

// pedidoDeLogin: o e-mail e a senha. "usuario" é o campo de quando se entrava por usuário (joao.silva): segue aceito,
// para o front antigo e para as contas que ainda não têm e-mail. Nos dois, com @ é o e-mail; sem, o usuário.
type pedidoDeLogin struct {
	Usuario string `json:"usuario"`
	Email   string `json:"email"`
	Senha   string `json:"senha" validate:"naovazio" msg:"naovazio:senha é obrigatória"`
}

// identificacao é o que a pessoa digitou para entrar.
func (p pedidoDeLogin) identificacao() string {
	if strings.TrimSpace(p.Usuario) != "" {
		return p.Usuario
	}
	return p.Email
}

var errEmailObrigatorio = &web.CamposInvalidos{Campos: []erros.CampoInvalido{{Campo: "email",
	Mensagem: "e-mail é obrigatório"}}}

// Anotações do login falho para o Console de Operação (web.Anotar): o e-mail digitado e a empresa da conta, quando
// a senha não confere num e-mail de membro.
const (
	AnotacaoLoginFalho     = "loginFalho"
	AnotacaoEmpresaDoLogin = "loginEmpresa"
)

// login: e-mail e senha → token de acesso no corpo e a sessão no cookie. Além do limite por IP, limita as senhas
// ERRADAS por e-mail (ver reservarLogin).
func (m *Modulo) login(w http.ResponseWriter, r *http.Request) error {
	u, err := m.entrarComSenha(r)
	if err != nil {
		return err
	}
	return m.abrirSessaoDoLogin(r.Context(), w, u)
}

// loginDoComercial é o login do comercial.modul.ia.br: só o operador, com e-mail e senha, sem o MFA (decisão do dono,
// 26/12/2026). Em troca, a sessão é restrita (auth.EscopoComercial): não abre a gestão nem o console, nem troca a
// senha. Os limites de tentativas são os mesmos do /auth/login, no mesmo contador.
func (m *Modulo) loginDoComercial(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	u, err := m.entrarComSenha(r)
	if err != nil {
		return err
	}
	if !u.Operador() {
		return errSoOperadorNoComercial
	}
	if u.SenhaProvisoria {
		return errSenhaProvisoriaNoComercial
	}
	if err := m.usuarios.registrarAcesso(ctx, u.ID, m.relogio.Agora()); err != nil {
		return err
	}
	token, sessao, err := m.iniciarSessaoComEscopo(ctx, u, auth.EscopoComercial)
	if err != nil {
		return err
	}
	m.escreverCookie(w, sessao)
	return web.JSON(w, http.StatusOK, doToken(token))
}

// entrarComSenha confere e-mail e senha, com os limites de tentativas.
func (m *Modulo) entrarComSenha(r *http.Request) (Usuario, error) {
	ctx := r.Context()
	ip := web.IPDoCliente(r)
	if err := m.consumir(ctx, limiteDoLogin, ip); err != nil {
		return Usuario{}, err
	}
	var pedido pedidoDeLogin
	if err := web.LerJSONDeSessao(r, &pedido); err != nil {
		return Usuario{}, err
	}
	if strings.TrimSpace(pedido.identificacao()) == "" {
		return Usuario{}, errEmailObrigatorio
	}
	tentativa, err := m.reservarLogin(ctx, strings.ToLower(pedido.identificacao()), ip)
	if err != nil {
		return Usuario{}, err
	}
	u, err := m.autenticar(ctx, pedido)
	if !errors.Is(err, errCredenciaisInvalidas) {
		tentativa.naoConta(ctx)
	}
	if err != nil {
		if e, ok := erros.Como(err); ok {
			slog.InfoContext(ctx, "login falho", "codigo", e.Codigo)
			// para o Console de Operação: evento LOGIN_FALHO com o e-mail (mascarado lá) e a empresa da conta
			web.Anotar(ctx, AnotacaoLoginFalho, pedido.identificacao())
			if errors.Is(err, errCredenciaisInvalidas) && u.EmpresaID != "" {
				web.Anotar(ctx, AnotacaoEmpresaDoLogin, u.EmpresaID)
			}
		}
		return Usuario{}, err
	}
	return u, nil
}

// abrirSessaoDoLogin abre a sessão de quem passou pela senha ou pelo Google. O operador ainda passa pelo MFA (o
// desafio sai como 401 MFA_NECESSARIO; o acesso é registrado quando o código confere).
func (m *Modulo) abrirSessaoDoLogin(ctx context.Context, w http.ResponseWriter, u Usuario) error {
	if u.Operador() {
		return m.desafiarMFA(ctx, u)
	}
	// A pessoa entra na última empresa que usou (ou na de origem, ou noutra ativa da conta).
	u, err := m.empresaDoLogin(ctx, u)
	if err != nil {
		return err
	}
	if err := m.usuarios.registrarAcesso(ctx, u.ID, m.relogio.Agora()); err != nil {
		return err
	}
	token, sessao, err := m.iniciarSessao(ctx, u)
	if err != nil {
		return err
	}
	m.escreverCookie(w, sessao)
	return web.JSON(w, http.StatusOK, doToken(token))
}

// autenticar confere e-mail (ou o usuário das contas antigas) e senha. Desconhecido ou inativo também passa por uma
// comparação BCrypt. A situação da empresa só é revelada a quem acertou a senha.
func (m *Modulo) autenticar(ctx context.Context, pedido pedidoDeLogin) (Usuario, error) {
	u, existe, err := m.usuarios.buscarPorIdentificacao(ctx, pedido.identificacao())
	if err != nil {
		return Usuario{}, err
	}
	hash := ""
	if existe && u.Ativo() {
		hash = u.SenhaHash
	}
	if !m.senhas.confere(pedido.Senha, hash) {
		// o usuário (se existe) volta só para o login saber a empresa da conta atingida
		return Usuario{ID: u.ID, EmpresaID: u.EmpresaID}, errCredenciaisInvalidas
	}
	// A empresa (ativa) em que a pessoa entra é escolhida na abertura da sessão (empresaDoLogin).
	return u, nil
}

// tentativaDeLogin é a tentativa reservada: senha errada fica contada; qualquer outro desfecho devolve.
type tentativaDeLogin struct {
	m               *Modulo
	email, par      string
	gastouDoEmail   bool
	gastouSobAtaque bool
}

func (t tentativaDeLogin) naoConta(ctx context.Context) {
	ctx = context.WithoutCancel(ctx)
	t.m.devolver(ctx, limiteDoLoginPorEmailE, t.par)
	if t.gastouDoEmail {
		t.m.devolver(ctx, limiteDoLoginPorEmail, t.email)
	}
	if t.gastouSobAtaque {
		t.m.devolver(ctx, limiteDoLoginSobAtaque, t.email)
	}
}

// reservarLogin reserva a tentativa ANTES de conferir a senha, em dois baldes de falhas (como o LimiteDeLogin do
// Java):
//   - e-mail + IP (5 em 15 min): o IP que errou demais a senha deste e-mail para;
//   - e-mail (10 em 15 min, qualquer IP): passou disso, o e-mail está sob ataque distribuído e só entra quem vem de
//     um IP que não errou para ele nesta janela. Assim ninguém tranca o dono, que entra do IP de sempre.
//   - sob ataque, essas tentativas de IPs sem falhas têm um teto por e-mail (30 por hora): com muitos IPs, o atacante
//     não chuta sem fim. Passou do teto, nem o dono entra até a hora virar (ou entra pelo "Esqueci a senha").
func (m *Modulo) reservarLogin(ctx context.Context, email, ip string) (tentativaDeLogin, error) {
	email = strings.TrimSpace(email)
	par := email + "|" + ip
	ipSemFalhas, err := m.limites.Intacto(ctx, limiteDoLoginPorEmailE.nome+"|"+par, limiteDoLoginPorEmailE.janela)
	if err != nil {
		return tentativaDeLogin{}, err
	}
	if err := m.consumir(ctx, limiteDoLoginPorEmailE, par); err != nil {
		return tentativaDeLogin{}, err
	}
	errDoEmail := m.consumir(ctx, limiteDoLoginPorEmail, email)
	if _, excedeu := erros.Como(errDoEmail); errDoEmail != nil && !excedeu {
		m.devolver(ctx, limiteDoLoginPorEmailE, par)
		return tentativaDeLogin{}, errDoEmail
	}
	if errDoEmail != nil && !ipSemFalhas {
		m.devolver(ctx, limiteDoLoginPorEmailE, par)
		return tentativaDeLogin{}, errDoEmail
	}
	if errDoEmail != nil {
		if err := m.consumir(ctx, limiteDoLoginSobAtaque, email); err != nil {
			m.devolver(ctx, limiteDoLoginPorEmailE, par)
			return tentativaDeLogin{}, err
		}
	}
	return tentativaDeLogin{m: m, email: email, par: par, gastouDoEmail: errDoEmail == nil, gastouSobAtaque: errDoEmail != nil}, nil
}

// refresh: novo token de acesso pela sessão (cookie), relendo usuário e empresa do banco. Rotaciona o cookie, exceto
// quando outra aba acabou de rotacionar o mesmo. Recusa → 401 e o cookie é apagado.
func (m *Modulo) refresh(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.exigirAntiCSRF(r); err != nil {
		return err
	}
	if err := m.consumir(ctx, limiteDoRefresh, web.IPDoCliente(r)); err != nil {
		return err
	}
	token, nova, err := m.renovar(ctx, m.lerCookie(r))
	if e, ok := erros.Como(err); ok && e.Tipo == erros.NaoAutorizado {
		m.apagarCookie(w)
		if e == errSessaoReutilizada {
			slog.WarnContext(ctx, "refresh token reutilizado: sessão encerrada em todos os lugares")
		}
	}
	if err != nil {
		return err
	}
	if nova != nil {
		m.escreverCookie(w, *nova)
	}
	return web.JSON(w, http.StatusOK, doToken(token))
}

func (m *Modulo) renovar(ctx context.Context, cookie string) (auth.TokenEmitido, *SessaoEmitida, error) {
	var nada auth.TokenEmitido
	if cookie == "" {
		return nada, nil, errSessaoInvalida
	}
	agora := m.relogio.Agora()
	sessao, encontrada, encerrada, err := m.sessoes.buscar(ctx, cookie)
	if err != nil {
		return nada, nil, err
	}
	if !encontrada || encerrada || !sessao.Vale(agora, m.cfg.ValidadeDaSessao, m.cfg.DuracaoMaximaDaSessao) {
		return nada, nil, errSessaoInvalida
	}
	u, existe, err := m.usuarios.buscar(ctx, sessao.UsuarioID)
	if err != nil {
		return nada, nil, err
	}
	if existe && u.GeracaoDeSessoes != sessao.Geracao {
		return nada, nil, errSessaoInvalida // sair de todos, troca de senha
	}
	encerrar := func(motivo error) (auth.TokenEmitido, *SessaoEmitida, error) {
		if err := m.sessoes.encerrarFamilia(ctx, sessao, agora, m.cfg.DuracaoMaximaDaSessao); err != nil {
			return nada, nil, err
		}
		return nada, nil, motivo
	}
	abaConcorrente := sessao.UsadaHaPouco(agora)
	if sessao.Usada() && !abaConcorrente {
		return encerrar(errSessaoReutilizada)
	}
	if !existe || !u.Ativo() {
		return encerrar(errSessaoUsuarioInativo)
	}
	if !u.Operador() && sessao.EmpresaID != "" {
		// A sessão é de uma empresa: a pessoa precisa continuar membro dela, com o vínculo ativo.
		visao, membro, err := m.usuarios.naEmpresa(ctx, u, sessao.EmpresaID)
		if err != nil {
			return nada, nil, err
		}
		if !membro || !visao.Ativo() {
			return encerrar(errSessaoUsuarioInativo)
		}
		u = visao
	}
	if !u.Operador() {
		ativa, err := m.empresas.ativa(ctx, u.Empresa())
		if err != nil {
			return nada, nil, err
		}
		if !ativa {
			return encerrar(errSessaoEmpresaInativa)
		}
	}
	if err := m.usuarios.registrarAcesso(ctx, u.ID, agora); err != nil {
		return nada, nil, err
	}
	token, err := m.emissor.Emitir(comEscopo(u.DadosDoToken(), sessao.Escopo))
	if err != nil || abaConcorrente {
		return token, nil, err
	}
	marcou, err := m.sessoes.marcarUsada(ctx, cookie, agora)
	if err != nil || !marcou {
		// Outra aba rotacionou no mesmo instante: o cookie novo já foi para o navegador.
		return token, nil, err
	}
	proxima := novaSessao(u, sessao.Escopo, sessao.Familia, time.UnixMilli(sessao.IniciadaEm), agora,
		m.cfg.ValidadeDaSessao, m.cfg.DuracaoMaximaDaSessao)
	if err := m.sessoes.gravar(ctx, proxima); err != nil {
		return nada, nil, err
	}
	return token, &proxima, nil
}

// logout encerra a sessão deste navegador (a família do cookie) e apaga o cookie. Sem sessão, 204 do mesmo jeito.
func (m *Modulo) logout(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.exigirAntiCSRF(r); err != nil {
		return err
	}
	if err := m.consumir(ctx, limiteDoRefresh, web.IPDoCliente(r)); err != nil {
		return err
	}
	if cookie := m.lerCookie(r); cookie != "" {
		sessao, encontrada, _, err := m.sessoes.buscar(ctx, cookie)
		if err != nil {
			return err
		}
		if encontrada {
			if err := m.sessoes.encerrarFamilia(ctx, sessao, m.relogio.Agora(), m.cfg.DuracaoMaximaDaSessao); err != nil {
				return err
			}
		}
	}
	m.apagarCookie(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// sairDeTodos encerra todas as sessões do usuário e apaga o cookie deste navegador. Os tokens de acesso já emitidos
// valem até expirar (no máximo 15 min).
func (m *Modulo) sairDeTodos(w http.ResponseWriter, r *http.Request) error {
	u, _ := auth.UsuarioDoContexto(r.Context())
	if err := m.usuarios.encerrarSessoes(r.Context(), u.ID.String()); err != nil {
		return err
	}
	m.apagarCookie(w)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// me devolve o usuário autenticado.
func (m *Modulo) me(w http.ResponseWriter, r *http.Request) error {
	quem, _ := auth.UsuarioDoContexto(r.Context())
	u, existe, err := m.usuarios.buscar(r.Context(), quem.ID.String())
	if err != nil {
		return err
	}
	if !existe {
		return erros.Novo(erros.NaoEncontrado, "IDENTIDADE_ACESSO.USUARIO_NAO_ENCONTRADO",
			"Usuário não encontrado: "+quem.ID.String())
	}
	// Os acessos e a empresa são os da empresa do token (a pessoa pode ser membro de várias da conta).
	if u, err = m.naEmpresaOuOrigem(r.Context(), u, quem.Empresa); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, doUsuario(u))
}

type pedidoDeTrocaDeSenha struct {
	SenhaAtual string `json:"senhaAtual" validate:"naovazio" msg:"naovazio:senha atual é obrigatória"`
	NovaSenha  string `json:"novaSenha" validate:"naovazio,min=8,max=72" msg:"naovazio:nova senha é obrigatória|min,max:nova senha deve ter de 8 a 72 caracteres"`
}

// trocarSenha troca a própria senha (inclusive a provisória do primeiro login), encerra todas as sessões do usuário
// e abre uma nova para este navegador. O token usado aqui fica desatualizado (a versão subiu): o front renova pelo
// cookie novo. Limite por usuário: com um token roubado, chutar a senha atual para.
func (m *Modulo) trocarSenha(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	quem, _ := auth.UsuarioDoContexto(ctx)
	if err := m.consumir(ctx, limiteDaTrocaDeSenha, quem.ID.String()); err != nil {
		return err
	}
	var pedido pedidoDeTrocaDeSenha
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	u, existe, err := m.usuarios.buscar(ctx, quem.ID.String())
	if err != nil {
		return err
	}
	if !existe || !m.senhas.confere(pedido.SenhaAtual, u.SenhaHash) {
		return errCredenciaisInvalidas
	}
	if err := exigirNovaSenhaValida(pedido.NovaSenha); err != nil {
		return err
	}
	hash, err := m.senhas.codificar(pedido.NovaSenha)
	if err != nil {
		return err
	}
	// Senha nova, sem a provisória, versão + 1 (o token atual deixa de valer) e todas as sessões encerradas, com a
	// trilha na mesma transação. Condição na versão lida: duas trocas ao mesmo tempo não se sobrepõem.
	depois := u
	depois.SenhaHash, depois.SenhaProvisoria = hash, false
	depois.trocouASenhaDoEmail(m.relogio.Agora().UnixMilli())
	depois.GeracaoDeSessoes++
	u, err = m.salvarUsuario(ctx, u, depois)
	if err != nil {
		return err
	}
	if u, err = m.naEmpresaOuOrigem(ctx, u, quem.Empresa); err != nil {
		return err
	}
	_, sessao, err := m.iniciarSessao(ctx, u)
	if err != nil {
		return err
	}
	m.escreverCookie(w, sessao)
	return web.JSON(w, http.StatusOK, doUsuario(u))
}

type respostaDasOpcoes struct {
	GoogleClientID *string `json:"googleClientId"`
}

// opcoes: como se pode entrar neste ambiente. googleClientId nulo = sem o botão "Entrar com o Google".
func (m *Modulo) opcoes(w http.ResponseWriter, _ *http.Request) error {
	var r respostaDasOpcoes
	if m.cfg.GoogleClientID != "" {
		r.GoogleClientID = &m.cfg.GoogleClientID
	}
	return web.JSON(w, http.StatusOK, r)
}

type operacaoDoCatalogo struct {
	Codigo   string `json:"codigo"`
	Operacao string `json:"operacao"`
}

type recursoDoCatalogo struct {
	Recurso                   string               `json:"recurso"`
	Rotulo                    string               `json:"rotulo"`
	Operacoes                 []operacaoDoCatalogo `json:"operacoes"`
	ConcedidoAoAdminDaEmpresa bool                 `json:"concedidoAoAdminDaEmpresa"`
	// Telas do recurso para o acesso personalizado (vazio = só o acesso ao módulo inteiro).
	Telas []telaDoCatalogo `json:"telas"`
}

// telaDoCatalogo é uma tela do módulo com os acessos dela (<RECURSO>.<TELA>_VISUALIZAR/_EDITAR).
type telaDoCatalogo struct {
	Codigo    string               `json:"codigo"`
	Rotulo    string               `json:"rotulo"`
	Caminho   string               `json:"caminho"`
	Operacoes []operacaoDoCatalogo `json:"operacoes"`
}

// catalogoDeAcessos: a matriz de acessos (recurso × VISUALIZAR/EDITAR) para a tela de usuários, sem os recursos dos
// módulos desligados (pelo ambiente ou pelo operador), como o CatalogoDeModulos.recursos() do Java.
func (m *Modulo) catalogoDeAcessos(w http.ResponseWriter, r *http.Request) error {
	desligados, err := m.recursosDesligados(r.Context())
	if err != nil {
		return err
	}
	lista := []recursoDoCatalogo{}
	for _, rec := range catalogo.Recursos() {
		if desligados[rec.Codigo] {
			continue
		}
		lista = append(lista, recursoDoCatalogo{
			Recurso: rec.Codigo, Rotulo: rec.Rotulo, ConcedidoAoAdminDaEmpresa: rec.ConcedidoAoAdminDaEmpresa,
			Operacoes: []operacaoDoCatalogo{
				{rec.AcessoVisualizar(), catalogo.Visualizar}, {rec.AcessoEditar(), catalogo.Editar},
			},
			Telas: telasDoCatalogo(rec.Codigo),
		})
	}
	return web.JSON(w, http.StatusOK, lista)
}

// recursosDesligados são os recursos dos módulos desligados agora. Sem o módulo de licenças (testes da plataforma),
// nenhum.
func (m *Modulo) recursosDesligados(ctx context.Context) (map[string]bool, error) {
	desligados := map[string]bool{}
	if m.licencas == nil {
		return desligados, nil
	}
	for _, mod := range catalogo.Modulos() {
		if len(mod.Recursos) == 0 {
			continue
		}
		ligado, err := m.licencas.ModuloLigado(ctx, mod.Codigo)
		if err != nil {
			return nil, err
		}
		for _, rec := range mod.Recursos {
			if !ligado {
				desligados[rec.Codigo] = true
			}
		}
	}
	return desligados, nil
}

func (m *Modulo) exigirAntiCSRF(r *http.Request) error {
	if strings.TrimSpace(r.Header.Get(HeaderAntiCSRF)) == "" {
		return errSemHeaderAntiCSRF
	}
	return nil
}

func (m *Modulo) lerCookie(r *http.Request) string {
	for _, c := range r.CookiesNamed(NomeDoCookie) {
		if strings.TrimSpace(c.Value) != "" {
			return c.Value
		}
	}
	return ""
}

// escreverCookie grava o refresh token: HttpOnly, SameSite=Strict, Secure e Path restrito às rotas de auth. Vive até
// o vencimento da sessão (segundos arredondados para cima, como no Java).
func (m *Modulo) escreverCookie(w http.ResponseWriter, s SessaoEmitida) {
	restante := s.VenceEm().Sub(m.relogio.Agora())
	segundos := int((restante.Milliseconds() + 999) / 1000)
	if segundos <= 0 {
		segundos = -1
	}
	http.SetCookie(w, m.cookie(s.Token, segundos))
}

func (m *Modulo) apagarCookie(w http.ResponseWriter) { http.SetCookie(w, m.cookie("", -1)) }

func (m *Modulo) cookie(valor string, maxAge int) *http.Cookie {
	// Secure vem da config: false só em dev sem https.
	return &http.Cookie{ //nolint:gosec // G124: Secure configurável
		Name: NomeDoCookie, Value: valor, Path: m.cfg.CaminhoDoCookie, MaxAge: maxAge,
		HttpOnly: true, Secure: m.cfg.CookieSeguro, SameSite: http.SameSiteStrictMode,
	}
}

func telasDoCatalogo(recurso string) []telaDoCatalogo {
	telas := []telaDoCatalogo{}
	for _, t := range catalogo.TelasDoRecurso(recurso) {
		telas = append(telas, telaDoCatalogo{Codigo: t.Codigo, Rotulo: t.Rotulo, Caminho: t.Caminho,
			Operacoes: []operacaoDoCatalogo{
				{t.AcessoVisualizar(recurso), catalogo.Visualizar}, {t.AcessoEditar(recurso), catalogo.Editar},
			}})
	}
	return telas
}
