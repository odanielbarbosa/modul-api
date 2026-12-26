// Package plataforma é o módulo dono de usuários, empresas, sessões de login e setup (no Java: identidadeacesso,
// empresa e plataforma). Implementa também a conferência do token que o middleware de autenticação usa a cada
// requisição.
package plataforma

import (
	"context"
	"crypto/rand"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/limite"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// Tabela do módulo: GSI1 lista usuários por empresa e empresas por nome.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "plataforma", Indices: 1}

// Config do módulo (vem do config da API).
type Config struct {
	ValidadeDaSessao      time.Duration
	DuracaoMaximaDaSessao time.Duration
	CaminhoDoCookie       string
	CookieSeguro          bool
	TokenDeSetup          string
	GoogleClientID        string
	// URLDoApp é a URL pública do front, base dos links dos e-mails.
	URLDoApp string
	// URLDasChavesDoGoogle (JWKS) do "Entrar com o Google"; vazio = a do Google.
	URLDasChavesDoGoogle string
	// ChaveDoMFA (32 bytes) cifra o segredo do MFA do operador (ver mfa.go). Vazia = uma chave aleatória (testes).
	ChaveDoMFA []byte
	// SegredoDoTurnstile confere o "não sou um robô" do cadastro do teste grátis (Cloudflare Turnstile); vazio =
	// verificação desligada (dev e testes).
	SegredoDoTurnstile string
	// URLDoTurnstile é o siteverify da Cloudflare; vazio = o padrão.
	URLDoTurnstile string
	// URLDoCep é a base do ViaCEP (busca de endereço por CEP); vazio = https://viacep.com.br/ws.
	URLDoCep string
}

// Deps do módulo.
type Deps struct {
	Dynamo  *dynamo.Cliente
	Relogio relogio.Relogio
	Emissor *auth.Emissor
	Limites *limite.Limites
	// Fila leva os e-mails (e, depois, os eventos) junto com a gravação.
	Fila *fila.Fila
	// Licencas grava o contrato e as licenças da empresa nova (setup, provisionamento). Nil nos testes da plataforma.
	Licencas licencasapi.Licencas
	// Planos diz o plano e o fim do teste de cada empresa (aviso_do_teste.go). Nil = sem os avisos do fim do teste.
	Planos situacaoDosPlanos
	// Auditoria grava a trilha das mudanças em empresa e usuário, na mesma transação. Nil = desligada (não grava).
	Auditoria auditoriaapi.Trilha
	// Arquivos guarda o logo da empresa. Nil = sem envio de logo (503 EMPRESA.ARQUIVOS_INDISPONIVEIS).
	Arquivos arquivos.Arquivos
}

// Modulo plataforma.
type Modulo struct {
	cfg      Config
	relogio  relogio.Relogio
	emissor  *auth.Emissor
	limites  *limite.Limites
	usuarios usuarios
	empresas empresas
	sessoes  sessoes
	c        *dynamo.Cliente
	tabela   string
	senhas   *senhas
	fila     *fila.Fila
	google   *verificadorGoogle
	limpezas []limpezaRegistrada
	licencas licencasapi.Licencas
	planos   situacaoDosPlanos
	trilha   auditoriaapi.Trilha
	arquivos arquivos.Arquivos

	// turnstile: o "não sou um robô" do cadastro do teste grátis.
	turnstile *verificadorTurnstile
}

// Novo cria o módulo.
func Novo(d Deps, cfg Config) *Modulo {
	if cfg.ValidadeDaSessao == 0 {
		cfg.ValidadeDaSessao = time.Hour
	}
	if cfg.DuracaoMaximaDaSessao == 0 {
		cfg.DuracaoMaximaDaSessao = 8 * time.Hour
	}
	if len(cfg.ChaveDoMFA) == 0 {
		cfg.ChaveDoMFA = make([]byte, 32)
		_, _ = rand.Read(cfg.ChaveDoMFA)
	}
	if cfg.CaminhoDoCookie == "" {
		cfg.CaminhoDoCookie = "/api/auth"
	}
	tabela := d.Dynamo.Tabela(Tabela.Nome)
	m := &Modulo{
		cfg: cfg, relogio: d.Relogio, emissor: d.Emissor, limites: d.Limites, c: d.Dynamo, tabela: tabela,
		usuarios: usuarios{d.Dynamo, tabela}, empresas: empresas{d.Dynamo, tabela}, sessoes: sessoes{d.Dynamo, tabela},
		senhas: novasSenhas(),
	}
	m.fila = d.Fila
	m.licencas = d.Licencas
	m.planos = d.Planos
	m.trilha = d.Auditoria
	m.arquivos = d.Arquivos
	if m.trilha == nil {
		m.trilha = auditoriaapi.Desligada{}
	}
	m.google = novoVerificadorGoogle(cfg.GoogleClientID, cfg.URLDasChavesDoGoogle, d.Relogio)
	m.turnstile = novoVerificadorTurnstile(cfg.SegredoDoTurnstile, cfg.URLDoTurnstile)
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

// Rotas do módulo.
func (m *Modulo) Rotas(rt *web.Roteador) {
	rt.HandleFunc("POST /auth/login", m.login)
	rt.HandleFunc("POST /auth/login/comercial", m.loginDoComercial)
	rt.HandleFunc("POST /auth/mfa", m.confirmarMFA)
	rt.HandleFunc("POST /auth/mfa/cadastro", m.cadastroDoMFA)
	rt.HandleFunc("POST /auth/refresh", m.refresh)
	rt.HandleFunc("POST /auth/logout", m.logout)
	rt.HandleFunc("GET /auth/opcoes", m.opcoes)
	rt.Handle("POST /auth/sair-de-todos", auth.Exigir(web.Handler(m.sairDeTodos)))
	rt.Handle("GET /auth/me", auth.Exigir(web.Handler(m.me)))
	rt.Handle("POST /auth/trocar-senha", auth.Exigir(web.Handler(m.trocarSenha)))
	rt.Handle("GET /acessos/catalogo", auth.Exigir(web.Handler(m.catalogoDeAcessos)))
	rt.HandleFunc("POST /setup", m.setup)
	m.rotasDoCadastro(rt)
	m.rotasDeUsuarios(rt)
	m.rotasDeEmpresas(rt)
	m.rotasDeMultiempresa(rt)
}

// RotasSemIdempotencia devolve os prefixos que não usam Idempotency-Key (no Java, @SemIdempotencia): no login e na
// sessão, repetir a resposta guardada não gravaria o cookie de novo.
func (m *Modulo) RotasSemIdempotencia() []string {
	return []string{"/auth/", "/setup", "/cadastro", "/esqueci-senha", "/redefinir-senha", "/primeiro-acesso", "/convites/"}
}

// RotaComSenhaProvisoria diz o que um token de senha provisória pode chamar (trocar a senha, ler o próprio usuário,
// sair). O resto responde 403 COMUM.TROCA_DE_SENHA_OBRIGATORIA.
func (m *Modulo) RotaComSenhaProvisoria(r *http.Request) bool {
	switch r.Method + " " + r.URL.Path {
	case "POST /auth/trocar-senha", "POST /auth/sair-de-todos", "GET /auth/me", "POST /primeiro-acesso":
		return true
	}
	return false
}

// Conferir confere, a cada requisição, se o usuário do token ainda pode usá-lo: a empresa do token está ativa, o
// usuário existe, é membro dela (a de origem ou um vínculo ativo; ou é operador), está ativo e a versão é a do token.
func (m *Modulo) Conferir(ctx context.Context, u auth.Usuario) (auth.Situacao, error) {
	chaves := []map[string]types.AttributeValue{chaveDoUsuario(u.ID.String())}
	if !u.Operador() {
		chaves = append(chaves, chaveDaEmpresa(u.Empresa), chaveDoVinculo(u.Empresa, u.ID.String()))
	}
	out, err := m.c.API.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{
		RequestItems: map[string]types.KeysAndAttributes{m.tabela: {
			Keys:                 chaves,
			ProjectionExpression: aws.String("PK, SK, tipo, empresaId, situacao, versao"),
		}},
	})
	if err != nil {
		return 0, err
	}
	if len(out.UnprocessedKeys) > 0 {
		// Sem ler tudo não dá para decidir; o 503 manda o front tentar de novo.
		return 0, &types.ProvisionedThroughputExceededException{Message: aws.String("leitura incompleta da conferência")}
	}
	var usuario, doVinculo *Usuario
	empresaAtiva := false
	for _, item := range out.Responses[m.tabela] {
		var lido Usuario
		if err := attributevalue.UnmarshalMap(item, &lido); err != nil {
			return 0, err
		}
		pk, _ := item[dynamo.PK].(*types.AttributeValueMemberS)
		switch {
		case ehVinculo(item):
			doVinculo = &lido
		case !u.Operador() && pk != nil && pk.Value == dynamo.DaEmpresa(u.Empresa):
			empresaAtiva = lido.Situacao == EmpresaAtiva
		default:
			usuario = &lido
		}
	}
	if !u.Operador() && !empresaAtiva {
		return auth.EmpresaInativa, nil
	}
	if usuario == nil || !usuario.Ativo() || usuario.Operador() != u.Operador() {
		return auth.UsuarioInativo, nil
	}
	if !u.Operador() && usuario.EmpresaID != u.Empresa.String() && (doVinculo == nil || !doVinculo.Ativo()) {
		return auth.UsuarioInativo, nil
	}
	if u.Versao == nil || *u.Versao != usuario.Versao {
		return auth.Desatualizado, nil
	}
	return auth.Vigente, nil
}

// iniciarSessao abre uma família nova (login, troca de senha) e emite o token de acesso.
func (m *Modulo) iniciarSessao(ctx context.Context, u Usuario) (auth.TokenEmitido, SessaoEmitida, error) {
	return m.iniciarSessaoComEscopo(ctx, u, "")
}

// comEscopo restringe o token ao escopo da sessão (vazio = a inteira).
func comEscopo(d auth.DadosDoToken, escopo string) auth.DadosDoToken {
	d.Escopo = escopo
	return d
}

func (m *Modulo) iniciarSessaoComEscopo(ctx context.Context, u Usuario, escopo string) (auth.TokenEmitido, SessaoEmitida, error) {
	agora := m.relogio.Agora()
	emitida := novaSessao(u, escopo, uuid.NewString(), agora, agora, m.cfg.ValidadeDaSessao, m.cfg.DuracaoMaximaDaSessao)
	if err := m.sessoes.gravar(ctx, emitida); err != nil {
		return auth.TokenEmitido{}, SessaoEmitida{}, err
	}
	token, err := m.emissor.Emitir(comEscopo(u.DadosDoToken(), escopo))
	return token, emitida, err
}
