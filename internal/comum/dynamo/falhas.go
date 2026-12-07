package dynamo

import (
	"context"
	"errors"
	"net"
	"syscall"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
)

// Temporaria diz se a falha é passageira (banco fora, limite de vazão, tempo esgotado). A API responde 503
// COMUM.INDISPONIVEL_TEMPORARIAMENTE com Retry-After, nunca 500.
func Temporaria(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	var rede net.Error
	if errors.As(err, &rede) && rede.Timeout() {
		return true
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return true
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return true
	}
	var api smithy.APIError
	if errors.As(err, &api) {
		switch api.ErrorCode() {
		case "ProvisionedThroughputExceededException", "ThrottlingException", "RequestLimitExceeded",
			"InternalServerError", "ServiceUnavailable", "TransactionConflictException",
			"TransactionInProgressException", "LimitExceededException":
			return true
		}
	}
	return false
}

// CondicaoFalhou diz se a gravação foi recusada pela condição (item já existe, versão mudou...). Vale para uma
// gravação simples e para uma transação.
func CondicaoFalhou(err error) bool {
	var simples *types.ConditionalCheckFailedException
	if errors.As(err, &simples) {
		return true
	}
	var cancelada *types.TransactionCanceledException
	if errors.As(err, &cancelada) {
		for _, motivo := range cancelada.CancellationReasons {
			if motivo.Code != nil && *motivo.Code == "ConditionalCheckFailed" {
				return true
			}
		}
	}
	return false
}
