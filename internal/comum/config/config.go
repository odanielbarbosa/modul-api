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
	}
	var erros []error
	minutos, err := inteiro("MODUL_JWT_EXPIRACAO_MINUTOS", 15)
	erros = append(erros, err)
	c.ExpiracaoDoJWT = time.Duration(minutos) * time.Minute
	segundos, err := inteiro("MODUL_TEMPO_DA_REQUISICAO_SEGUNDOS", 20)
	erros = append(erros, err)
	c.TempoDaRequisicao = time.Duration(segundos) * time.Second
	c.CriarTabelas, err = booleano("MODUL_CRIAR_TABELAS", c.EnderecoDoDynamo != "")
	erros = append(erros, err)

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
