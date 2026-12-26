// Package config lê a configuração das variáveis de ambiente. Nada de arquivo de configuração: o mesmo binário roda
// em dev, na VPS e na AWS, só mudando o ambiente.
package config

import (
	"errors"
	"fmt"
	"math/big"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Config é a configuração da API.
type Config struct {
	// Porta da API (MODUL_PORTA, padrão 8081, a mesma do backend em Java).
	Porta string
	// Porta de gestão: saúde e métricas, fora do Caddy (MANAGEMENT_PORT, padrão 8082).
	PortaDeGestao string
	// Ambiente: "dev" ou "prod" (MODUL_AMBIENTE). Em dev o log sai em texto.
	Ambiente string
	// Versão publicada (MODUL_VERSAO), vai nos logs e nos erros.
	Versao string

	// Segredo do JWT (JWT_SECRET), o mesmo do backend em Java: tokens dos dois valem nos dois.
	SegredoDoJWT string
	// Validade do token de acesso (MODUL_JWT_EXPIRACAO_MINUTOS, padrão 15).
	ExpiracaoDoJWT time.Duration

	// Endereço do DynamoDB (DYNAMODB_ENDPOINT). Vazio = DynamoDB da AWS; na VPS, o DynamoDB Local.
	EnderecoDoDynamo string
	// Região da AWS (AWS_REGION, padrão sa-east-1).
	Regiao string
	// Prefixo dos nomes das tabelas (MODUL_TABELA_PREFIXO, padrão "modul-").
	PrefixoDasTabelas string
	// Cria as tabelas que faltam na subida (MODUL_CRIAR_TABELAS). Padrão: ligado com DynamoDB Local.
	CriarTabelas bool

	// Origens liberadas no CORS (MODUL_CORS_ALLOWED_ORIGINS, separadas por vírgula). Vazio = sem CORS.
	OrigensDoCORS []string
	// Tempo máximo de uma requisição (MODUL_TEMPO_DA_REQUISICAO_SEGUNDOS, padrão 20, abaixo dos 30 s do front).
	TempoDaRequisicao time.Duration

	// Sessão de login (refresh token no cookie), iguais ao Java:
	//   - ValidadeDaSessao (MODUL_AUTH_VALIDADE_DA_SESSAO, padrão 1h): parado mais que isso, entra de novo;
	//   - DuracaoMaximaDaSessao (MODUL_AUTH_DURACAO_MAXIMA_DA_SESSAO, padrão 8h): teto desde o login;
	//   - CaminhoDoCookie (MODUL_AUTH_COOKIE_PATH, padrão /api/auth; em dev, /auth);
	//   - CookieSeguro (MODUL_AUTH_COOKIE_SECURE, padrão true; false só em dev sem https).
	ValidadeDaSessao      time.Duration
	DuracaoMaximaDaSessao time.Duration
	CaminhoDoCookie       string
	CookieSeguro          bool

	// Serviço de arquivos compatível com S3 (comprovantes e anexos):
	//   - EnderecoDoS3 (MODUL_S3_ENDPOINT): na VPS, o Garage do compose; vazio = S3 da AWS;
	//   - RegiaoDoS3 (MODUL_S3_REGIAO, padrão AWS_REGION) e BucketDoS3 (MODUL_S3_BUCKET, padrão modul);
	//   - ChaveDoS3 e SegredoDoS3 (MODUL_S3_CHAVE, MODUL_S3_SEGREDO): vazias = credenciais padrão da AWS.
	EnderecoDoS3 string
	RegiaoDoS3   string
	BucketDoS3   string
	ChaveDoS3    string
	SegredoDoS3  string

	// Token do POST /setup (MODUL_SETUP_TOKEN). Vazio = setup desligado.
	TokenDeSetup string
	// Client id do "Entrar com o Google" (MODUL_GOOGLE_CLIENT_ID). Vazio = desligado.
	GoogleClientID string
	// Segredo do Cloudflare Turnstile ("não sou um robô" do cadastro do teste grátis, MODUL_TURNSTILE_SECRET).
	// Vazio = verificação desligada (dev e testes).
	SegredoDoTurnstile string

	// E-mail transacional, com as variáveis do Java (Spring Mail): SMTP em SPRING_MAIL_HOST, SPRING_MAIL_PORT (padrão
	// 587, STARTTLS), SPRING_MAIL_USERNAME e SPRING_MAIL_PASSWORD; remetente em MODUL_EMAIL_REMETENTE (padrão
	// no-reply@modul.com.br). Sem host, os e-mails só vão para o log (em prod a API não sobe).
	EmailHost      string
	EmailPorta     int
	EmailUsuario   string
	EmailSenha     string
	EmailRemetente string
	// URL pública do front (MODUL_APP_URL), base dos links dos e-mails. Obrigatória em prod; em dev,
	// http://localhost:4200.
	URLDoApp string
	// Módulos desligados neste ambiente (MODUL_MODULOS_DESLIGADOS, códigos separados por vírgula, ex.: ESTOQUE), como no
	// Java: somem de /modulos e as rotas deles respondem 404. Só muda reiniciando.
	ModulosDesligados []string
	// Fonte do acumulado dos índices dos Contratos (MODUL_CONTRATOS_INDICES_FONTE): "banco-central" (padrão) ou
	// "exemplo" (série fixa, sem rede). A base da API do Banco Central vem de MODUL_CONTRATOS_INDICES_URL.
	FonteDosIndices string
	URLDosIndices   string
	// Comercial (modul.leads do Java): MODUL_COMERCIAL_FONTE ("minha-receita" ou "exemplo"), MODUL_COMERCIAL_FONTE_URL,
	// MODUL_COMERCIAL_CHAMADAS_POR_MINUTO (teto nosso na fonte) e MODUL_COMERCIAL_COTA_DIARIA (buscas por empresa e dia).
	FonteDoComercial             string
	URLDaFonteDoComercial        string
	ChamadasPorMinutoDoComercial int
	CotaDiariaDoComercial        int
	// Busca de perfis no Instagram: MODUL_COMERCIAL_BRAVE_CHAVE (Brave Search API; vazia = desligada) e
	// MODUL_COMERCIAL_INSTAGRAM_COTA_DIARIA (cada busca é paga; 30 por dia cabem no crédito grátis do mês).
	ChaveDoBrave          string
	CotaDiariaDoInstagram int
	// EmpresaDoComercial (MODUL_COMERCIAL_EMPRESA_ID): a empresa cujos leads o operador acompanha em
	// /operacao/comercial (a do dono, onde os leads já estavam). Vazia = área do operador sem dados (404
	// COMERCIAL.EMPRESA_NAO_CONFIGURADA) e as rotas antigas /comercial como antes.
	EmpresaDoComercial string

	// Console de Operação (modul.operacao do Java): BACKUP_NOTIFICAR_TOKEN autentica o POST /operacao/backups do
	// backup.sh (vazio = endpoint desligado, 404); MODUL_CONSOLE_URL é o link dos e-mails de alerta, as telas do
	// console no modul-operacao (em prod, https://<OPERACAO_DOMAIN>/console, posto pelo compose; obrigatória em prod;
	// vazia em dev = http://localhost:4302, o ng serve do modul-operacao); MODUL_LOGS_NO_CONSOLE (padrão true)
	// manda as linhas de log para a aba Logs.
	TokenDeBackup string
	URLDoConsole  string
	LogsNoConsole bool

	// Assinatura pelo Asaas: MODUL_ASAAS_URL (base da API com /v3; padrão o sandbox,
	// https://api-sandbox.asaas.com/v3; em produção, a de produção), MODUL_ASAAS_API_KEY (vazia = cobrança desligada:
	// a tela mostra os planos e não deixa assinar) e MODUL_ASAAS_WEBHOOK_TOKEN (o token que o Asaas manda no
	// cabeçalho asaas-access-token; vazio = o webhook recusa tudo).
	URLDoAsaas          string
	ChaveDoAsaas        string
	TokenDoWebhookAsaas string

	// Lia, com as variáveis do Java (modul.cognitivo).
	Lia Lia

	// Avisos para o log da subida: variáveis lidas pelo nome antigo (ver nomesAntigos) e chave de IA sem provedor.
	Avisos []string
}

// Lia é a configuração do modul.cognitivo do Java:
//   - PedidosPorDia (MODUL_LIA_COTA_DIARIA, padrão 200): trava técnica por dia da empresa com a licença;
//   - PedidosDeAjudaPorDia (MODUL_LIA_AJUDA_POR_DIA, padrão 20): cota diária da empresa sem a licença;
//   - FranquiaPadraoPorMes (MODUL_LIA_FRANQUIA_PADRAO, padrão 300, pode ser 0): saldo da Lia por mês sem plano;
//   - PedidosGlobaisPorDia (MODUL_LIA_TETO_DIARIO, padrão 3000, 0 = sem teto): pedidos por dia somando todas as
//     empresas, contra o abuso de custo com empresas criadas em série;
//   - preços para o custo estimado (MODUL_LIA_PRECO_ENTRADA_USD 0.30, MODUL_LIA_PRECO_SAIDA_USD 2.50,
//     MODUL_LIA_COTACAO_DOLAR 5.40), decimais em texto;
//   - Provedor (MODUL_LIA_PROVEDOR): gemini ou deepseek, sem padrão; vazio = Lia desligada; a chave do escolhido a liga;
//   - Gemini: GEMINI_API_KEY, MODUL_LIA_MODELO (gemini-flash-latest), MODUL_LIA_MODELO_RESERVA
//     (gemini-flash-lite-latest; definida e vazia = sem reserva), MODUL_LIA_GEMINI_URL;
//   - DeepSeek: DEEPSEEK_API_KEY, MODUL_LIA_DEEPSEEK_MODELO (deepseek-chat), MODUL_LIA_DEEPSEEK_URL.
type Lia struct {
	PedidosPorDia        int
	PedidosDeAjudaPorDia int
	FranquiaPadraoPorMes int
	PedidosGlobaisPorDia int
	PrecoEntradaUSD      string
	PrecoSaidaUSD        string
	CotacaoDolar         string
	Provedor             string
	GeminiChave          string
	GeminiModelo         string
	GeminiModeloReserva  string
	GeminiURL            string
	DeepSeekChave        string
	DeepSeekModelo       string
	DeepSeekURL          string
}

// Dev diz se é o ambiente de desenvolvimento.
func (c Config) Dev() bool { return c.Ambiente == "dev" }

// urlDoConsoleEmDev: o modul-console rodando no ng serve (porta 4302).
const urlDoConsoleEmDev = "http://localhost:4302"

// Carregar lê e confere a configuração.
func Carregar() (Config, error) {
	c := Config{
		Porta:                 texto("MODUL_PORTA", "8081"),
		PortaDeGestao:         texto("MANAGEMENT_PORT", "8082"),
		Ambiente:              texto("MODUL_AMBIENTE", "prod"),
		Versao:                texto("MODUL_VERSAO", "dev"),
		SegredoDoJWT:          os.Getenv("JWT_SECRET"),
		EnderecoDoDynamo:      os.Getenv("DYNAMODB_ENDPOINT"),
		Regiao:                texto("AWS_REGION", "sa-east-1"),
		PrefixoDasTabelas:     texto("MODUL_TABELA_PREFIXO", "modul-"),
		OrigensDoCORS:         lista("MODUL_CORS_ALLOWED_ORIGINS"),
		CaminhoDoCookie:       texto("MODUL_AUTH_COOKIE_PATH", "/api/auth"),
		TokenDeSetup:          os.Getenv("MODUL_SETUP_TOKEN"),
		GoogleClientID:        texto("MODUL_GOOGLE_CLIENT_ID", ""),
		SegredoDoTurnstile:    texto("MODUL_TURNSTILE_SECRET", ""),
		ModulosDesligados:     lista("MODUL_MODULOS_DESLIGADOS"),
		EnderecoDoS3:          os.Getenv("MODUL_S3_ENDPOINT"),
		BucketDoS3:            texto("MODUL_S3_BUCKET", "modul"),
		ChaveDoS3:             os.Getenv("MODUL_S3_CHAVE"),
		SegredoDoS3:           os.Getenv("MODUL_S3_SEGREDO"),
		FonteDosIndices:       texto("MODUL_CONTRATOS_INDICES_FONTE", "banco-central"),
		URLDosIndices:         texto("MODUL_CONTRATOS_INDICES_URL", "https://api.bcb.gov.br/dados/serie"),
		FonteDoComercial:      texto("MODUL_COMERCIAL_FONTE", "minha-receita"),
		URLDaFonteDoComercial: texto("MODUL_COMERCIAL_FONTE_URL", "https://minhareceita.org"),
		ChaveDoBrave:          texto("MODUL_COMERCIAL_BRAVE_CHAVE", ""),
	}
	c.RegiaoDoS3 = texto("MODUL_S3_REGIAO", c.Regiao)
	var erros []error
	var err error
	c.ChamadasPorMinutoDoComercial, err = inteiro("MODUL_COMERCIAL_CHAMADAS_POR_MINUTO", 60)
	erros = append(erros, err)
	c.CotaDiariaDoComercial, err = inteiro("MODUL_COMERCIAL_COTA_DIARIA", 300)
	erros = append(erros, err)
	c.CotaDiariaDoInstagram, err = inteiro("MODUL_COMERCIAL_INSTAGRAM_COTA_DIARIA", 30)
	erros = append(erros, err)
	c.EmpresaDoComercial, err = idDeEmpresa("MODUL_COMERCIAL_EMPRESA_ID")
	erros = append(erros, err)
	minutos, err := inteiro("MODUL_JWT_EXPIRACAO_MINUTOS", 15)
	erros = append(erros, err)
	c.ExpiracaoDoJWT = time.Duration(minutos) * time.Minute
	segundos, err := inteiro("MODUL_TEMPO_DA_REQUISICAO_SEGUNDOS", 20)
	erros = append(erros, err)
	c.TempoDaRequisicao = time.Duration(segundos) * time.Second
	c.ValidadeDaSessao, err = duracao("MODUL_AUTH_VALIDADE_DA_SESSAO", time.Hour)
	erros = append(erros, err)
	c.DuracaoMaximaDaSessao, err = duracao("MODUL_AUTH_DURACAO_MAXIMA_DA_SESSAO", 8*time.Hour)
	erros = append(erros, err)
	c.CookieSeguro, err = booleano("MODUL_AUTH_COOKIE_SECURE", true)
	erros = append(erros, err)
	c.CriarTabelas, err = booleano("MODUL_CRIAR_TABELAS", c.EnderecoDoDynamo != "")
	erros = append(erros, err)
	c.EmailHost = texto("SPRING_MAIL_HOST", "")
	c.EmailPorta, err = inteiro("SPRING_MAIL_PORT", 587)
	erros = append(erros, err)
	c.EmailUsuario = texto("SPRING_MAIL_USERNAME", "")
	c.EmailSenha = os.Getenv("SPRING_MAIL_PASSWORD")
	c.EmailRemetente = texto("MODUL_EMAIL_REMETENTE", "no-reply@modul.com.br")
	c.URLDoApp = strings.TrimSuffix(texto("MODUL_APP_URL", ""), "/")
	if c.URLDoApp == "" && c.Ambiente == "dev" {
		c.URLDoApp = "http://localhost:4200"
	}
	if c.Ambiente == "prod" && c.EmailHost == "" {
		erros = append(erros, errors.New("e-mail sem servidor SMTP em prod: defina SPRING_MAIL_HOST (e "+
			"SPRING_MAIL_USERNAME/SPRING_MAIL_PASSWORD), senão os e-mails transacionais não saem"))
	}
	if c.Ambiente == "prod" && c.URLDoApp == "" {
		erros = append(erros, errors.New("MODUL_APP_URL é obrigatória em prod (links dos e-mails)"))
	}

	c.TokenDeBackup = os.Getenv("BACKUP_NOTIFICAR_TOKEN")
	c.URLDoAsaas = strings.TrimRight(texto("MODUL_ASAAS_URL", "https://api-sandbox.asaas.com/v3"), "/")
	c.ChaveDoAsaas = os.Getenv("MODUL_ASAAS_API_KEY")
	c.TokenDoWebhookAsaas = os.Getenv("MODUL_ASAAS_WEBHOOK_TOKEN")
	c.URLDoConsole = strings.TrimRight(texto("MODUL_CONSOLE_URL", ""), "/")
	if c.URLDoConsole == "" && c.Ambiente == "dev" {
		c.URLDoConsole = urlDoConsoleEmDev
	}
	if c.Ambiente == "prod" && c.URLDoConsole == "" {
		erros = append(erros, errors.New("MODUL_CONSOLE_URL é obrigatória em prod (link dos e-mails de alerta: "+
			"https://<OPERACAO_DOMAIN>/console)"))
	}
	c.LogsNoConsole, err = booleano("MODUL_LOGS_NO_CONSOLE", true)
	erros = append(erros, err)

	c.Lia, err = carregarLia()
	erros = append(erros, err)
	c.Avisos = avisosDeNomesAntigos()
	if c.Lia.Provedor == "" && (c.Lia.GeminiChave != "" || c.Lia.DeepSeekChave != "") {
		c.Avisos = append(c.Avisos, "há chave de IA, mas MODUL_LIA_PROVEDOR está vazia: a LIA fica desligada; use gemini ou deepseek")
	}

	if len(c.SegredoDoJWT) < 32 {
		erros = append(erros, errors.New("JWT_SECRET precisa ter pelo menos 32 caracteres (256 bits)"))
	}
	if c.Ambiente != "dev" && c.Ambiente != "prod" {
		erros = append(erros, fmt.Errorf("MODUL_AMBIENTE deve ser dev ou prod, não %q", c.Ambiente))
	}
	return c, errors.Join(erros...)
}

// nomesAntigos: em 09/12/2026 as variáveis do Comercial e da Lia ganharam os nomes do produto (MODUL_LEADS_* →
// MODUL_COMERCIAL_*, MODUL_COGNITIVO_* → MODUL_LIA_*). Sem a nova (ou vazia), vale a antiga, com um aviso no log,
// até o .env ser atualizado.
var nomesAntigos = [][2]string{{"MODUL_COMERCIAL_", "MODUL_LEADS_"}, {"MODUL_LIA_", "MODUL_COGNITIVO_"}}

// nomeAntigo é o nome antigo da variável (vazio = não foi renomeada).
func nomeAntigo(nome string) string {
	for _, par := range nomesAntigos {
		if resto, ok := strings.CutPrefix(nome, par[0]); ok {
			return par[1] + resto
		}
	}
	return ""
}

// buscar lê a variável e, sem ela ou vazia, a do nome antigo (definida e vazia na nova só perde para a antiga com
// valor).
func buscar(nome string) (string, bool) {
	v, ok := os.LookupEnv(nome)
	if ok && strings.TrimSpace(v) != "" {
		return v, true
	}
	if antigo := nomeAntigo(nome); antigo != "" {
		if va, okAntigo := os.LookupEnv(antigo); okAntigo && (!ok || strings.TrimSpace(va) != "") {
			return va, true
		}
	}
	return v, ok
}

// avisosDeNomesAntigos lista as variáveis de nome antigo que valeram no lugar da nova.
func avisosDeNomesAntigos() []string {
	var avisos []string
	for _, linha := range os.Environ() {
		antigo, valor, _ := strings.Cut(linha, "=")
		for _, par := range nomesAntigos {
			resto, ok := strings.CutPrefix(antigo, par[1])
			if !ok {
				continue
			}
			novo := par[0] + resto
			if v, _ := buscar(novo); v == valor {
				if atual, definida := os.LookupEnv(novo); !definida || atual != valor {
					avisos = append(avisos, fmt.Sprintf("variável de ambiente %s com o nome antigo: renomeie para %s", antigo, novo))
				}
			}
		}
	}
	sort.Strings(avisos)
	return avisos
}

func texto(nome, padrao string) string {
	if v, ok := buscar(nome); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return padrao
}

func inteiro(nome string, padrao int) (int, error) {
	v := texto(nome, "")
	if v == "" {
		return padrao, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return padrao, fmt.Errorf("%s deve ser um número inteiro positivo, não %q", nome, v)
	}
	return n, nil
}

// idDeEmpresa lê um UUID opcional (vazio = não configurado), já normalizado (minúsculo).
func idDeEmpresa(nome string) (string, error) {
	v := texto(nome, "")
	if v == "" {
		return "", nil
	}
	id, err := uuid.Parse(v)
	if err != nil || id == uuid.Nil {
		return "", fmt.Errorf("%s deve ser o id (UUID) de uma empresa, não %q", nome, v)
	}
	return id.String(), nil
}

// duracao lê "1h", "30m", "90s" (o mesmo formato do Spring para esses valores).
func duracao(nome string, padrao time.Duration) (time.Duration, error) {
	v := texto(nome, "")
	if v == "" {
		return padrao, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return padrao, fmt.Errorf("%s deve ser uma duração positiva como 1h ou 30m, não %q", nome, v)
	}
	return d, nil
}

func booleano(nome string, padrao bool) (bool, error) {
	v := texto(nome, "")
	if v == "" {
		return padrao, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return padrao, fmt.Errorf("%s deve ser true ou false, não %q", nome, v)
	}
	return b, nil
}

func lista(nome string) []string {
	var itens []string
	for _, p := range strings.Split(os.Getenv(nome), ",") {
		if p = strings.TrimSpace(p); p != "" {
			itens = append(itens, p)
		}
	}
	return itens
}

// carregarLia lê o modul.cognitivo, com os padrões do application.yml do Java.
func carregarLia() (Lia, error) {
	c := Lia{
		Provedor:            strings.ToLower(texto("MODUL_LIA_PROVEDOR", "")),
		GeminiChave:         strings.TrimSpace(os.Getenv("GEMINI_API_KEY")),
		GeminiModelo:        texto("MODUL_LIA_MODELO", "gemini-flash-latest"),
		GeminiModeloReserva: textoQuePodeSerVazio("MODUL_LIA_MODELO_RESERVA", "gemini-flash-lite-latest"),
		GeminiURL:           texto("MODUL_LIA_GEMINI_URL", "https://generativelanguage.googleapis.com/v1beta"),
		DeepSeekChave:       strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")),
		DeepSeekModelo:      texto("MODUL_LIA_DEEPSEEK_MODELO", "deepseek-chat"),
		DeepSeekURL:         texto("MODUL_LIA_DEEPSEEK_URL", "https://api.deepseek.com"),
	}
	var erros []error
	var err error
	c.PedidosPorDia, err = inteiro("MODUL_LIA_COTA_DIARIA", 200)
	erros = append(erros, err)
	c.PedidosDeAjudaPorDia, err = inteiro("MODUL_LIA_AJUDA_POR_DIA", 20)
	erros = append(erros, err)
	c.FranquiaPadraoPorMes, err = inteiroOuZero("MODUL_LIA_FRANQUIA_PADRAO", 300)
	erros = append(erros, err)
	c.PedidosGlobaisPorDia, err = inteiroOuZero("MODUL_LIA_TETO_DIARIO", 3000)
	erros = append(erros, err)
	c.PrecoEntradaUSD, err = decimal("MODUL_LIA_PRECO_ENTRADA_USD", "0.30", false)
	erros = append(erros, err)
	c.PrecoSaidaUSD, err = decimal("MODUL_LIA_PRECO_SAIDA_USD", "2.50", false)
	erros = append(erros, err)
	c.CotacaoDolar, err = decimal("MODUL_LIA_COTACAO_DOLAR", "5.40", true)
	erros = append(erros, err)
	if c.Provedor != "" && c.Provedor != "gemini" && c.Provedor != "deepseek" {
		erros = append(erros, fmt.Errorf("MODUL_LIA_PROVEDOR deve ser gemini ou deepseek, não %q", c.Provedor))
	}
	return c, errors.Join(erros...)
}

// textoQuePodeSerVazio: ausente = padrão; definida e vazia = vazio (ex.: sem modelo reserva).
func textoQuePodeSerVazio(nome, padrao string) string {
	if v, ok := buscar(nome); ok {
		return strings.TrimSpace(v)
	}
	return padrao
}

// inteiroOuZero é o inteiro que aceita 0 (@PositiveOrZero).
func inteiroOuZero(nome string, padrao int) (int, error) {
	v := texto(nome, "")
	if v == "" {
		return padrao, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return padrao, fmt.Errorf("%s deve ser um número inteiro maior ou igual a zero, não %q", nome, v)
	}
	return n, nil
}

// decimal lê um número decimal (sem ponto flutuante: fica como texto), maior ou igual a zero ou, com positivo,
// maior que zero.
func decimal(nome, padrao string, positivo bool) (string, error) {
	v := texto(nome, padrao)
	r, ok := new(big.Rat).SetString(v)
	if !ok || strings.ContainsAny(v, "/eE") || r.Sign() < 0 || (positivo && r.Sign() == 0) {
		return padrao, fmt.Errorf("%s deve ser um número decimal como %s, não %q", nome, padrao, v)
	}
	return v, nil
}
