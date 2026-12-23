package plataforma

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // o fuso de São Paulo também na imagem sem tzdata

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/visita"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// Limites dos fluxos de entrada (os do application.yml do Java).
var (
	limiteDoEsqueciPorEmail   = regraDeLimite{"esqueci-senha-por-email", 3, time.Hour}
	limiteDaConfirmacao       = regraDeLimite{"confirmacao-de-email", 5, time.Hour}
	diasDeTrial               = 30
	nomeDoAdministradorAntigo = "Administrador"
)

// fuso do sistema (RelogioConfig do Java): as datas (trial) são as de São Paulo.
var fuso = func() *time.Location {
	l, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		panic(err)
	}
	return l
}()

var (
	errTokenInvalido = erros.Novo(erros.RequisicaoInvalida, "IDENTIDADE_ACESSO.TOKEN_INVALIDO",
		"Link de redefinição inválido ou expirado. Peça um novo.")
	errLinkDeConfirmacaoInvalido = erros.Novo(erros.RequisicaoInvalida, "IDENTIDADE_ACESSO.LINK_DE_CONFIRMACAO_INVALIDO",
		"Link de confirmação inválido ou expirado. Entre no ModuLIA e peça um novo.")
	errDominioAcessoNegado = erros.Novo(erros.AcessoNegado, "PLATAFORMA.DOMINIO_ACESSO_NEGADO",
		"Apenas quem gerencia a empresa pode alterar o domínio.")
)

func errFluxo(mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "PLATAFORMA.DADOS_INVALIDOS", mensagem)
}

func (m *Modulo) rotasDoCadastro(rt *web.Roteador) {
	rt.HandleFunc("POST /cadastro", m.cadastrar)
	rt.HandleFunc("POST /cadastro/teste-gratis", m.cadastrarTesteGratis)
	rt.HandleFunc("POST /esqueci-senha", m.esqueciSenha)
	rt.HandleFunc("POST /redefinir-senha", m.redefinirSenha)
	rt.Handle("POST /primeiro-acesso", auth.Exigir(web.Handler(m.primeiroAcesso)))
	rt.HandleFunc("POST /auth/confirmar-email", m.confirmarEmail)
	rt.Handle("POST /auth/confirmar-email/reenviar", auth.Exigir(web.Handler(m.reenviarConfirmacao)))
	rt.Handle("PUT /auth/email", auth.Exigir(web.Handler(m.trocarMeuEmail)))
	rt.HandleFunc("POST /auth/google", m.entrarComGoogle)
}

// gerarSenhaProvisoria: 12 bytes aleatórios em base64url (16 caracteres), como a SenhaProvisoria do Java.
func gerarSenhaProvisoria() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (m *Modulo) publico(r *http.Request, rota string) error {
	return m.consumir(r.Context(), limitePublico, rota+"|"+web.IPDoCliente(r))
}

type pedidoDeCadastro struct {
	Empresa *struct {
		RazaoSocial  string `json:"razaoSocial" validate:"naovazio" msg:"naovazio:razaoSocial é obrigatória"`
		NomeFantasia string `json:"nomeFantasia"`
		Cnpj         string `json:"cnpj" validate:"naovazio" msg:"naovazio:cnpj é obrigatório"`
	} `json:"empresa" validate:"required" msg:"required:empresa é obrigatória"`
	Email            string  `json:"email" validate:"omitempty,email" msg:"email:e-mail inválido"`
	Nome             string  `json:"nome" validate:"max=150" msg:"max:nome deve ter no máximo 150 caracteres"`
	Senha            *string `json:"senha" validate:"omitnil,min=8,max=72" msg:"min,max:senha deve ter de 8 a 72 caracteres"`
	CredencialGoogle string  `json:"credencialGoogle" validate:"max=4096" msg:"max:credencial grande demais"`
	VersaoDosTermos  *string `json:"versaoDosTermos" validate:"omitnil,max=20" msg:"max:versaoDosTermos deve ter no máximo 20 caracteres"`
}

var padraoDaVersaoDosTermos = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])-(0[1-9]|[12]\d|3[01])$`)

type respostaDoCadastro struct {
	Token           string    `json:"token"`
	Tipo            string    `json:"tipo"`
	ExpiraEm        time.Time `json:"expiraEm"`
	SenhaProvisoria bool      `json:"senhaProvisoria"`
	EmpresaID       string    `json:"empresaId"`
	Usuario         string    `json:"usuario"`
	Email           string    `json:"email"`
	Modulos         []string  `json:"modulos"`
	TrialAte        string    `json:"trialAte"`
}

// gestor de uma empresa nova no cadastro (fluxos novos: com o próprio e-mail).
type gestor struct {
	nome, email, senha string
	viaGoogle          bool
	// senhaPeloEmail: a senha é provisória e vai só no e-mail de boas-vindas (cadastro do teste grátis).
	senhaPeloEmail bool
}

// cadastrar é o cadastro self-service: a empresa (domínio derivado da razão social), o gestor e já entra (token no
// corpo e cookie da sessão). Três jeitos, como no Java: Google (credencialGoogle), senha escolhida (nome, email e
// senha) ou o antigo (só email: login adm@<domínio> com senha provisória mandada para o e-mail).
//
// O trial (todos os licenciáveis por 30 dias) e o plano padrão são gravados pelo módulo de licenças, na mesma
// transação que cria a empresa.
func (m *Modulo) cadastrar(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.publico(r, "cadastro"); err != nil {
		return err
	}
	var pedido pedidoDeCadastro
	if err := web.LerJSONDeSessao(r, &pedido); err != nil {
		return err
	}
	if pedido.VersaoDosTermos != nil && !padraoDaVersaoDosTermos.MatchString(*pedido.VersaoDosTermos) {
		return &web.CamposInvalidos{Campos: []erros.CampoInvalido{{Campo: "versaoDosTermos",
			Mensagem: "versaoDosTermos deve ser uma data no formato aaaa-mm-dd"}}}
	}
	// Quem é o gestor primeiro: credencial do Google inválida não cria empresa nenhuma.
	g, err := m.gestorDoCadastro(ctx, pedido)
	if err != nil {
		return err
	}
	cnpj := SomenteDigitos(pedido.Empresa.Cnpj)
	if !CnpjValido(cnpj) {
		return errCnpjInvalido(pedido.Empresa.Cnpj)
	}
	if usado, err := m.empresas.existe(ctx, dynamo.Global("CNPJ", cnpj)); err != nil || usado {
		if err != nil {
			return err
		}
		return errCnpjJaCadastrado(cnpj)
	}
	empresa := Empresa{
		RazaoSocial: strings.TrimSpace(pedido.Empresa.RazaoSocial), NomeFantasia: strings.TrimSpace(pedido.Empresa.NomeFantasia),
		Cnpj: cnpj,
	}
	u, empresa, trial, trialAte, err := m.criarEmpresaDoCadastro(ctx, empresa, pedido.VersaoDosTermos, g, pedido.Email)
	if err != nil {
		return err
	}
	token, sessao, err := m.iniciarSessao(ctx, u)
	if err != nil {
		return err
	}
	m.escreverCookie(w, sessao)
	return web.JSON(w, http.StatusCreated, respostaDoCadastro{
		Token: token.Token, Tipo: token.Tipo, ExpiraEm: token.ExpiraEm.UTC(), SenhaProvisoria: token.SenhaProvisoria,
		EmpresaID: empresa.ID, Usuario: u.Login, Email: u.Email, Modulos: trial.Modulos,
		TrialAte: trialAte,
	})
}

// criarEmpresaDoCadastro cria a empresa do cadastro self-service (ativa, com o trial de todos os licenciáveis e o
// domínio derivado da razão social, tentando de novo se outro cadastro pegou o domínio no meio) e o gestor. Devolve
// o gestor, a empresa gravada, o trial e o último dia dele (aaaa-mm-dd, São Paulo).
func (m *Modulo) criarEmpresaDoCadastro(ctx context.Context, empresa Empresa, versaoDosTermos *string, g *gestor,
	contato string) (Usuario, Empresa, licencasapi.EmpresaNova, string, error) {
	agora := m.relogio.Agora()
	idDaEmpresa := uuid.New()
	empresa.ID, empresa.Situacao, empresa.CriadaEm = idDaEmpresa.String(), EmpresaAtiva, agora.UnixMilli()
	if versaoDosTermos != nil {
		empresa.TermosVersao, empresa.TermosAceitosEm = strings.TrimSpace(*versaoDosTermos), agora.UnixMilli()
	}
	trialAte := agora.In(fuso).AddDate(0, 0, diasDeTrial).Format(time.DateOnly)
	trial, err := m.trialDoCadastro(ctx, tenant.DoCadastro(idDaEmpresa), trialAte)
	if err != nil {
		return Usuario{}, Empresa{}, licencasapi.EmpresaNova{}, "", err
	}
	var u Usuario
	for tentativa := 0; ; tentativa++ {
		if empresa.Dominio, err = m.empresas.dominioLivre(ctx, empresa.RazaoSocial); err != nil {
			return Usuario{}, Empresa{}, licencasapi.EmpresaNova{}, "", err
		}
		u, err = m.gravarCadastro(ctx, empresa, tenant.DoCadastro(idDaEmpresa), g, contato, trial.Itens...)
		if !errors.Is(err, errDominioOcupado) || tentativa == 3 {
			break
		}
	}
	if err != nil {
		return Usuario{}, Empresa{}, licencasapi.EmpresaNova{}, "", err
	}
	return u, empresa, trial, trialAte, nil
}

type pedidoDoTesteGratis struct {
	Email           string `json:"email" validate:"naovazio,email,max=254" msg:"naovazio:e-mail é obrigatório|email,max:e-mail inválido"`
	Nome            string `json:"nome" validate:"naovazio,max=150" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 150 caracteres"`
	Telefone        string `json:"telefone" validate:"naovazio,max=30" msg:"naovazio:telefone é obrigatório|max:informe DDD e número (10 ou 11 dígitos)"`
	Empresa         string `json:"empresa" validate:"naovazio,max=150" msg:"naovazio:nome da empresa é obrigatório|max:nome da empresa deve ter no máximo 150 caracteres"`
	VersaoDosTermos string `json:"versaoDosTermos" validate:"naovazio,max=20" msg:"naovazio:aceite os termos de uso|max:versaoDosTermos deve ser uma data no formato aaaa-mm-dd"`
	Verificacao     string `json:"verificacao" validate:"max=4096" msg:"max:verificação inválida"`
	// Origem: o anúncio ou link de onde a pessoa veio (opcional).
	Origem *OrigemDoCadastro `json:"origem"`
}

type respostaDoTesteGratis struct {
	Usuario  string `json:"usuario"`
	Email    string `json:"email"`
	TrialAte string `json:"trialAte"`
}

// cadastrarTesteGratis é o cadastro curto do site (o modal do teste grátis): e-mail, nome, telefone, nome da empresa,
// o aceite dos termos e o "não sou um robô" (Turnstile). Sem senha e sem CNPJ: a senha provisória vai para o e-mail
// (que fica confirmado quando a pessoa a troca no primeiro acesso) e o CNPJ é pedido depois, em Minha Empresa, antes
// de assinar. Não abre sessão: 201 com o usuário, o e-mail e o fim do trial.
func (m *Modulo) cadastrarTesteGratis(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.publico(r, "cadastro"); err != nil {
		return err
	}
	var pedido pedidoDoTesteGratis
	if err := web.LerJSONDeSessao(r, &pedido); err != nil {
		return err
	}
	versao := strings.TrimSpace(pedido.VersaoDosTermos)
	if !padraoDaVersaoDosTermos.MatchString(versao) {
		return &web.CamposInvalidos{Campos: []erros.CampoInvalido{{Campo: "versaoDosTermos",
			Mensagem: "versaoDosTermos deve ser uma data no formato aaaa-mm-dd"}}}
	}
	telefone, err := normalizarTelefone(pedido.Telefone)
	if err == nil && telefone == "" {
		err = errDadosDaEmpresa("telefone", "informe DDD e número (10 ou 11 dígitos)")
	}
	if err != nil {
		return err
	}
	if _, err := NormalizarEmail(pedido.Email); err != nil {
		return err
	}
	if err := m.turnstile.verificar(ctx, pedido.Verificacao, web.IPDoCliente(r)); err != nil {
		return err
	}
	g := &gestor{nome: strings.TrimSpace(pedido.Nome), email: strings.TrimSpace(pedido.Email),
		senha: gerarSenhaProvisoria(), senhaPeloEmail: true}
	empresa := Empresa{RazaoSocial: strings.TrimSpace(pedido.Empresa), Telefone: telefone, Origem: pedido.Origem.limpa()}
	empresa.comAVisita(visita.Ler(r), m.relogio.Agora().UnixMilli())
	u, _, _, trialAte, err := m.criarEmpresaDoCadastro(ctx, empresa, &versao, g, "")
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, respostaDoTesteGratis{Usuario: u.Login, Email: u.Email, TrialAte: trialAte})
}

// gestorDoCadastro decide o fluxo: Google, senha escolhida ou (nil) o antigo, que exige o e-mail de contato.
func (m *Modulo) gestorDoCadastro(ctx context.Context, p pedidoDeCadastro) (*gestor, error) {
	if strings.TrimSpace(p.CredencialGoogle) != "" {
		conta, err := m.google.verificar(ctx, p.CredencialGoogle)
		if err != nil {
			return nil, err
		}
		nome := conta.Nome
		if strings.TrimSpace(nome) == "" {
			nome = p.Nome
		}
		if strings.TrimSpace(nome) == "" {
			nome, _, _ = strings.Cut(conta.Email, "@")
		}
		return &gestor{nome: strings.TrimSpace(nome), email: conta.Email, senha: gerarSenhaProvisoria(), viaGoogle: true}, nil
	}
	if strings.TrimSpace(p.Email) == "" {
		return nil, errFluxo("Informe o e-mail ou entre com o Google.")
	}
	if p.Senha == nil {
		return nil, nil
	}
	if strings.TrimSpace(p.Nome) == "" {
		return nil, errFluxo("Informe o seu nome.")
	}
	return &gestor{nome: strings.TrimSpace(p.Nome), email: strings.TrimSpace(p.Email), senha: *p.Senha}, nil
}

// gravarCadastro grava, numa transação, a empresa (CNPJ, se houver, e domínio únicos), o administrador, os e-mails e o trial.
func (m *Modulo) gravarCadastro(ctx context.Context, empresa Empresa, id tenant.EmpresaID, g *gestor, contato string,
	licencas ...types.TransactWriteItem) (Usuario, error) {
	agora := m.relogio.Agora().UnixMilli()
	u := Usuario{
		ID: uuid.NewString(), Tipo: auth.TipoMembro, EmpresaID: empresa.ID,
		Acessos: NormalizarAcessos(catalogo.AcessosDoAdminDaEmpresa()), Situacao: UsuarioAtivo, CriadoEm: agora,
	}
	senha := gerarSenhaProvisoria()
	if g == nil {
		u.Nome, u.Email, u.SenhaProvisoria, u.PrimeiroAcessoPendente = nomeDoAdministradorAntigo, "adm@"+empresa.Dominio, true, true
		dominio, _, _ := strings.Cut(empresa.Dominio, ".")
		login, err := m.usuarios.loginLivre(ctx, baseDoLogin("adm "+dominio), nil)
		if err != nil {
			return Usuario{}, err
		}
		u.Login = login
	} else {
		email, err := NormalizarEmail(g.email)
		if err != nil {
			return Usuario{}, err
		}
		if err := exigirTamanhoMaximoDaSenha(g.senha); err != nil {
			return Usuario{}, err
		}
		u.Nome, u.Email, senha = g.nome, email, g.senha
		if g.viaGoogle {
			u.EmailConfirmadoEm = agora
		}
		if g.senhaPeloEmail {
			u.SenhaProvisoria, u.PrimeiroAcessoPendente, u.SenhaPeloEmail = true, true, true
		}
		login, err := m.usuarios.loginLivre(ctx, SugerirLogin(g.nome), nil)
		if err != nil {
			return Usuario{}, err
		}
		u.Login = login
	}
	if _, existe, err := m.usuarios.buscarPorEmail(ctx, u.Email); err != nil || existe {
		if err != nil {
			return Usuario{}, err
		}
		return Usuario{}, errUsuarioJaExisteCom(u.Email)
	}
	hash, err := m.senhas.codificar(senha)
	if err != nil {
		return Usuario{}, err
	}
	u.SenhaHash = hash
	var extras []types.TransactWriteItem
	var assunto, html, para string
	switch {
	case g == nil:
		// Credenciais para o e-mail de contato, só se tudo for gravado.
		para = strings.TrimSpace(contato)
		assunto, html = emailBoasVindas(u.ComoEntra(), senha, m.cfg.URLDoApp)
	case g.senhaPeloEmail:
		// O e-mail fica confirmado quando a pessoa trocar esta senha no primeiro acesso.
		para = u.Email
		assunto, html = emailBoasVindasDoTesteGratis(u.Nome, u.ComoEntra(), senha, diasDeTrial, m.cfg.URLDoApp)
	default:
		// Sem "confirme o seu e-mail" automático: a pessoa confirma depois, pelo aviso no app, quando quiser.
		para = u.Email
		assunto, html = emailBoasVindasDoGestor(u.Nome, u.ComoEntra(), g.viaGoogle, m.cfg.URLDoApp)
	}
	boasVindas, err := m.emailNaFila(para, assunto, html)
	if err != nil {
		return Usuario{}, err
	}
	extras = append(append(extras, boasVindas), licencas...)
	daEmpresa, posicoes, err := m.itensParaCriarEmpresa(empresa, id)
	if err != nil {
		return Usuario{}, err
	}
	doUsuario, err := m.usuarios.itensParaCriar(u)
	if err != nil {
		return Usuario{}, err
	}
	trilha, err := m.itensDaTrilha(m.registroDaEmpresa(ctx, nil, &empresa), m.registroDoUsuario(ctx, nil, &u))
	if err != nil {
		return Usuario{}, err
	}
	itens := append(append(append(daEmpresa, doUsuario...), extras...), trilha...)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	// Posições: CNPJ (se houver) e domínio (posicoes), a empresa, depois os do usuário.
	switch i := indiceRecusado(err); i {
	case -1:
		return u, err
	case posicoes.cnpj:
		return Usuario{}, errCnpjJaCadastrado(empresa.Cnpj)
	case posicoes.dominio:
		return Usuario{}, errDominioOcupado
	default:
		return Usuario{}, errDeUnicidade(itens, i, u)
	}
}

// pedidoDeEsqueciSenha: o e-mail; "usuario" é o campo do login antigo, ainda aceito.
type pedidoDeEsqueciSenha struct {
	Usuario string `json:"usuario"`
	Email   string `json:"email"`
}

// esqueciSenha manda o link de redefinição (30 min, uso único) para o e-mail CONFIRMADO da conta, ou para o que já
// recebeu a senha provisória (SenhaPeloEmail): quem perdeu aquele e-mail antes do primeiro acesso não fica de fora, e
// o link não dá a esse endereço nada que a provisória já não desse. Sempre 204: desconhecido, inativo, sem e-mail
// confirmado ou o limite por conta (3 por hora) respondem igual, sem e-mail. Os outros sem e-mail confirmado pedem ao
// gestor ("Resetar senha").
func (m *Modulo) esqueciSenha(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.publico(r, "esqueci-senha"); err != nil {
		return err
	}
	var pedido pedidoDeEsqueciSenha
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	identificacao := strings.ToLower(strings.TrimSpace(pedido.Usuario))
	if identificacao == "" {
		identificacao = strings.ToLower(strings.TrimSpace(pedido.Email))
	}
	if identificacao == "" {
		return &web.CamposInvalidos{Campos: []erros.CampoInvalido{{Campo: "email", Mensagem: "e-mail é obrigatório"}}}
	}
	if err := m.consumir(ctx, limiteDoEsqueciPorEmail, identificacao); err != nil {
		if e, ok := erros.Como(err); ok && e.Tipo == erros.MuitasTentativas {
			slog.InfoContext(ctx, "esqueci-senha ignorado (limite de pedidos para o mesmo e-mail)")
			return semConteudo(w)
		}
		return err
	}
	u, existe, err := m.usuarios.buscarPorIdentificacao(ctx, identificacao)
	if err != nil {
		return err
	}
	if !existe || !u.Ativo() {
		slog.InfoContext(ctx, "esqueci-senha ignorado (usuário desconhecido ou inativo)")
		return semConteudo(w)
	}
	if u.Email == "" || (u.EmailConfirmadoEm == 0 && !u.SenhaPeloEmail) {
		slog.InfoContext(ctx, "esqueci-senha ignorado (sem e-mail confirmado)")
		return semConteudo(w)
	}
	token, hash, item := m.emitirLink(linkDeRedefinicao, u.ID, validadeRedefinir)
	assunto, html := emailRedefinicao(m.cfg.URLDoApp + "/redefinir-senha?token=" + url.QueryEscape(token))
	mensagem, err := m.emailNaFila(u.Email, assunto, html)
	if err != nil {
		return err
	}
	if _, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		item, m.marcarLinkVigente(linkDeRedefinicao, u.ID, hash), mensagem,
	}}); err != nil {
		return err
	}
	return semConteudo(w)
}

type pedidoDeRedefinicao struct {
	Token     string `json:"token" validate:"naovazio,max=200" msg:"naovazio:token é obrigatório|max:token inválido"`
	NovaSenha string `json:"novaSenha" validate:"naovazio,min=8,max=72" msg:"naovazio:novaSenha é obrigatória|min,max:novaSenha deve ter de 8 a 72 caracteres"`
}

// redefinirSenha pelo link do e-mail: a senha nova é definitiva, o link vale uma vez, todas as sessões caem e o
// e-mail fica confirmado (o link chegou nele).
func (m *Modulo) redefinirSenha(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.publico(r, "redefinir-senha"); err != nil {
		return err
	}
	var pedido pedidoDeRedefinicao
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	if err := exigirNovaSenhaValida(pedido.NovaSenha); err != nil {
		return err
	}
	u, hash, valido, err := m.lerLink(ctx, linkDeRedefinicao, pedido.Token)
	if err != nil {
		return err
	}
	if !valido {
		return errTokenInvalido
	}
	senha, err := m.senhas.codificar(pedido.NovaSenha)
	if err != nil {
		return err
	}
	depois := u
	depois.SenhaHash, depois.SenhaProvisoria, depois.RedefinicaoAtual, depois.SenhaPeloEmail = senha, false, "", false
	depois.PrimeiroAcessoPendente = false
	depois.GeracaoDeSessoes++
	if depois.EmailConfirmadoEm == 0 {
		depois.EmailConfirmadoEm = m.relogio.Agora().UnixMilli()
	}
	if _, err := m.salvarUsuario(ctx, u, depois, m.apagarLink(linkDeRedefinicao, hash)); err != nil {
		return err
	}
	return semConteudo(w)
}

type pedidoDePrimeiroAcesso struct {
	SenhaAtual string `json:"senhaAtual" validate:"naovazio" msg:"naovazio:senhaAtual é obrigatória"`
	NovaSenha  string `json:"novaSenha" validate:"naovazio,min=8,max=72" msg:"naovazio:novaSenha é obrigatória|min,max:novaSenha deve ter de 8 a 72 caracteres"`
	Dominio    string `json:"dominio"`
}

type respostaDoPrimeiroAcesso struct {
	Token           string    `json:"token"`
	Tipo            string    `json:"tipo"`
	ExpiraEm        time.Time `json:"expiraEm"`
	SenhaProvisoria bool      `json:"senhaProvisoria"`
	Email           string    `json:"email"`
	Dominio         *string   `json:"dominio"`
}

// primeiroAcesso: troca a senha provisória e, se mudar, o domínio de e-mail da empresa (os logins migram junto).
// Devolve um token novo e grava o cookie de uma sessão nova (a troca de senha encerrou as outras).
func (m *Modulo) primeiroAcesso(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.publico(r, "primeiro-acesso"); err != nil {
		return err
	}
	var pedido pedidoDePrimeiroAcesso
	if err := web.LerJSONDeSessao(r, &pedido); err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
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
	var dominio *string
	if !u.Operador() {
		empresa, achou, err := m.empresas.buscar(ctx, u.EmpresaID)
		if err != nil {
			return err
		}
		if !achou {
			return errEmpresaNaoEncontrada(u.EmpresaID)
		}
		desejado := empresa.Dominio
		if strings.TrimSpace(pedido.Dominio) != "" {
			if desejado, err = NormalizarDominio(pedido.Dominio); err != nil {
				return err
			}
		}
		if desejado != empresa.Dominio {
			if !contem(u.Acessos, "MINHA_EMPRESA_EDITAR") {
				return errDominioAcessoNegado
			}
			if _, _, err := m.alterarDominio(ctx, empresa, desejado); err != nil {
				return err
			}
			// O login pode ter migrado: relê.
			if u, _, err = m.usuarios.buscar(ctx, u.ID); err != nil {
				return err
			}
		}
		dominio = &desejado
	}
	senha, err := m.senhas.codificar(pedido.NovaSenha)
	if err != nil {
		return err
	}
	depois := u
	depois.SenhaHash, depois.SenhaProvisoria, depois.PrimeiroAcessoPendente = senha, false, false
	depois.trocouASenhaDoEmail(m.relogio.Agora().UnixMilli())
	depois.GeracaoDeSessoes++
	if u, err = m.salvarUsuario(ctx, u, depois); err != nil {
		return err
	}
	if u, err = m.naEmpresaOuOrigem(ctx, u, quem.Empresa); err != nil {
		return err
	}
	token, sessao, err := m.iniciarSessao(ctx, u)
	if err != nil {
		return err
	}
	m.escreverCookie(w, sessao)
	return web.JSON(w, http.StatusOK, respostaDoPrimeiroAcesso{Token: token.Token, Tipo: token.Tipo,
		ExpiraEm: token.ExpiraEm.UTC(), SenhaProvisoria: token.SenhaProvisoria, Email: u.Email, Dominio: dominio})
}

type pedidoDeConfirmacao struct {
	Token string `json:"token" validate:"naovazio,max=200" msg:"naovazio:token é obrigatório|max:token grande demais"`
}

// confirmarEmail pelo link (público): 204 ou 400 LINK_DE_CONFIRMACAO_INVALIDO. Não abre sessão.
func (m *Modulo) confirmarEmail(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.publico(r, "confirmar-email"); err != nil {
		return err
	}
	var pedido pedidoDeConfirmacao
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	u, hash, valido, err := m.lerLink(ctx, linkDeConfirmacao, pedido.Token)
	if err != nil {
		return err
	}
	if !valido {
		return errLinkDeConfirmacaoInvalido
	}
	depois := u
	depois.ConfirmacaoAtual = ""
	if depois.EmailConfirmadoEm == 0 {
		depois.EmailConfirmadoEm = m.relogio.Agora().UnixMilli()
	}
	if _, err := m.salvarUsuario(ctx, u, depois, m.apagarLink(linkDeConfirmacao, hash)); err != nil {
		return err
	}
	return semConteudo(w)
}

// reenviarConfirmacao manda o "confirme o seu e-mail" a quem está logado, quando a pessoa pede (o aviso no app). 204
// sempre; já confirmado ou sem e-mail não recebe nada.
func (m *Modulo) reenviarConfirmacao(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.publico(r, "confirmar-email/reenviar"); err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	if err := m.consumir(ctx, limiteDaConfirmacao, quem.ID.String()); err != nil {
		return err
	}
	u, existe, err := m.usuarios.buscar(ctx, quem.ID.String())
	if err != nil {
		return err
	}
	if !existe {
		return erros.Novo(erros.NaoEncontrado, "IDENTIDADE_ACESSO.USUARIO_NAO_ENCONTRADO", "Usuário não encontrado: "+quem.ID.String())
	}
	if u.EmailConfirmadoEm != 0 || u.Email == "" {
		return semConteudo(w)
	}
	token, hash, item := m.emitirLink(linkDeConfirmacao, u.ID, validadeConfirmar)
	assunto, html := emailConfirmacao(u.Nome, u.Email, m.cfg.URLDoApp+"/confirmar-email/"+token, 7)
	mensagem, err := m.emailNaFila(u.Email, assunto, html)
	if err != nil {
		return err
	}
	if _, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		item, m.marcarLinkVigente(linkDeConfirmacao, u.ID, hash), mensagem,
	}}); err != nil {
		return err
	}
	return semConteudo(w)
}

type pedidoDeMeuEmail struct {
	Email string `json:"email" validate:"naovazio,email" msg:"naovazio:e-mail é obrigatório|email:e-mail inválido"`
}

// trocarMeuEmail: quem está logado cadastra (ou troca) o próprio e-mail, pelo aviso no app, e já recebe o link de
// confirmação nele. Até confirmar, o e-mail não serve para redefinir a senha. Devolve o usuário.
func (m *Modulo) trocarMeuEmail(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeMeuEmail
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	if err := m.consumir(ctx, limiteDaConfirmacao, quem.ID.String()); err != nil {
		return err
	}
	u, existe, err := m.usuarios.buscar(ctx, quem.ID.String())
	if err != nil {
		return err
	}
	if !existe {
		return erros.Novo(erros.NaoEncontrado, "IDENTIDADE_ACESSO.USUARIO_NAO_ENCONTRADO", "Usuário não encontrado: "+quem.ID.String())
	}
	depois := u
	if err := trocarEmail(&depois, pedido.Email); err != nil {
		return err
	}
	if depois.Email == u.Email && u.EmailConfirmadoEm != 0 {
		return web.JSON(w, http.StatusOK, doUsuario(u))
	}
	var extras []types.TransactWriteItem
	if depois.EmailConfirmadoEm == 0 {
		token, hash, item := m.emitirLink(linkDeConfirmacao, u.ID, validadeConfirmar)
		depois.ConfirmacaoAtual = hash
		assunto, html := emailConfirmacao(u.Nome, depois.Email, m.cfg.URLDoApp+"/confirmar-email/"+token, 7)
		mensagem, err := m.emailNaFila(depois.Email, assunto, html)
		if err != nil {
			return err
		}
		extras = append(extras, item, mensagem)
	}
	salvo, err := m.salvarUsuario(ctx, u, depois, extras...)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, doUsuario(salvo))
}

func semConteudo(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func contem(lista []string, valor string) bool {
	for _, v := range lista {
		if v == valor {
			return true
		}
	}
	return false
}
