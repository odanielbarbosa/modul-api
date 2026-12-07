// Package config lê a configuração das variáveis de ambiente. Nada de arquivo de configuração: o mesmo binário roda
// em dev, na VPS e na AWS, só mudando o ambiente.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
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
	// Módulos desligados neste ambiente (MODUL_MODULOS_DESLIGADOS, códigos separados por vírgula, ex.: LEADS), como no
	// Java: somem de /modulos e as rotas deles respondem 404. Só muda reiniciando.
	ModulosDesligados []string
	// Fonte do acumulado dos índices da Gestão de Contratos (MODUL_CONTRATOS_INDICES_FONTE): "banco-central" (padrão) ou
	// "exemplo" (série fixa, sem rede). A base da API do Banco Central vem de MODUL_CONTRATOS_INDICES_URL.
	FonteDosIndices string
	URLDosIndices   string
}

// Dev diz se é o ambiente de desenvolvimento.
func (c Config) Dev() bool { return c.Ambiente == "dev" }

// Carregar lê e confere a configuração.
func Carregar() (Config, error) {
	c := Config{
		Porta:             texto("MODUL_PORTA", "8081"),
		PortaDeGestao:     texto("MANAGEMENT_PORT", "8082"),
		Ambiente:          texto("MODUL_AMBIENTE", "prod"),
		Versao:            texto("MODUL_VERSAO", "dev"),
		SegredoDoJWT:      os.Getenv("JWT_SECRET"),
		EnderecoDoDynamo:  os.Getenv("DYNAMODB_ENDPOINT"),
		Regiao:            texto("AWS_REGION", "sa-east-1"),
		PrefixoDasTabelas: texto("MODUL_TABELA_PREFIXO", "modul-"),
		OrigensDoCORS:     lista("MODUL_CORS_ALLOWED_ORIGINS"),
		CaminhoDoCookie:   texto("MODUL_AUTH_COOKIE_PATH", "/api/auth"),
		TokenDeSetup:      os.Getenv("MODUL_SETUP_TOKEN"),
		GoogleClientID:    texto("MODUL_GOOGLE_CLIENT_ID", ""),
		ModulosDesligados: lista("MODUL_MODULOS_DESLIGADOS"),
		EnderecoDoS3:      os.Getenv("MODUL_S3_ENDPOINT"),
		BucketDoS3:        texto("MODUL_S3_BUCKET", "modul"),
		ChaveDoS3:         os.Getenv("MODUL_S3_CHAVE"),
		SegredoDoS3:       os.Getenv("MODUL_S3_SEGREDO"),
		FonteDosIndices:   texto("MODUL_CONTRATOS_INDICES_FONTE", "banco-central"),
		URLDosIndices:     texto("MODUL_CONTRATOS_INDICES_URL", "https://api.bcb.gov.br/dados/serie"),
	}
	c.RegiaoDoS3 = texto("MODUL_S3_REGIAO", c.Regiao)
	var erros []error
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

	if len(c.SegredoDoJWT) < 32 {
		erros = append(erros, errors.New("JWT_SECRET precisa ter pelo menos 32 caracteres (256 bits)"))
	}
	if c.Ambiente != "dev" && c.Ambiente != "prod" {
		erros = append(erros, fmt.Errorf("MODUL_AMBIENTE deve ser dev ou prod, não %q", c.Ambiente))
	}
	return c, errors.Join(erros...)
}

func texto(nome, padrao string) string {
	if v, ok := os.LookupEnv(nome); ok && strings.TrimSpace(v) != "" {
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
