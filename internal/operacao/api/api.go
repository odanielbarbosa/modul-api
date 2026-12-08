// Package api é o que outros módulos leem do Console de Operação (a OperacaoApi do Java): os logins falhos e os
// erros por dia de uma empresa, para as telas da Atividade (Acessos e Erros que afetaram a empresa).
package api

import (
	"context"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// LoginFalho é uma linha por hora, IP e e-mail (mascarado).
type LoginFalho struct {
	Hora       time.Time
	IP         string
	Email      string
	Quantidade int64
}

// LoginsFalhosDaEmpresa é o total do período e as linhas (hora desc, quantidade desc, IP, e-mail), até o limite.
type LoginsFalhosDaEmpresa struct {
	Total  int64
	Linhas []LoginFalho
}

// ErrosDoDia é a quantidade de erros de um módulo num dia (São Paulo).
type ErrosDoDia struct {
	Dia        string // AAAA-MM-DD
	Modulo     string
	Quantidade int64
}

// Operacao é implementada pelo *operacao.Modulo.
type Operacao interface {
	// LoginsFalhos de [inicio, fim).
	LoginsFalhos(ctx context.Context, empresa tenant.EmpresaID, inicio, fim time.Time, limite int) (LoginsFalhosDaEmpresa, error)
	// ErrosPorDia de [de, ate] (AAAA-MM-DD), em ordem de dia desc e módulo.
	ErrosPorDia(ctx context.Context, empresa tenant.EmpresaID, de, ate string) ([]ErrosDoDia, error)
}
