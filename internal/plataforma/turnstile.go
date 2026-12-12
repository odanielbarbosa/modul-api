package plataforma

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// URLDoTurnstilePadrao é onde a Cloudflare confere o token do "não sou um robô" (Turnstile).
const URLDoTurnstilePadrao = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

var (
	errVerificacaoFalhou = erros.Novo(erros.RegraDeNegocio, "PLATAFORMA.VERIFICACAO_FALHOU",
		"Não conseguimos confirmar que você não é um robô. Tente de novo.")
	errVerificacaoIndisponivel = &erros.Erro{Tipo: erros.Indisponivel, Codigo: "PLATAFORMA.VERIFICACAO_INDISPONIVEL",
		Mensagem: "Não conseguimos confirmar que você não é um robô agora. Tente de novo em instantes.", TentarDeNovoEm: 5}
)

// enviadorDoTurnstile manda o formulário ao siteverify e diz se a Cloudflare aceitou o token.
type enviadorDoTurnstile func(ctx context.Context, formulario url.Values) (bool, error)

// verificadorTurnstile confere o token do Turnstile no cadastro público. Sem o segredo (MODUL_TURNSTILE_SECRET), a
// verificação fica desligada (dev e testes): todo pedido passa.
type verificadorTurnstile struct {
	segredo string
	enviar  enviadorDoTurnstile
}

func novoVerificadorTurnstile(segredo, endereco string) *verificadorTurnstile {
	if endereco == "" {
		endereco = URLDoTurnstilePadrao
	}
	return &verificadorTurnstile{segredo: strings.TrimSpace(segredo), enviar: enviarPorHTTP(endereco)}
}

func enviarPorHTTP(endereco string) enviadorDoTurnstile {
	cliente := &http.Client{Timeout: 5 * time.Second}
	return func(ctx context.Context, formulario url.Values) (bool, error) {
		pedido, err := http.NewRequestWithContext(ctx, http.MethodPost, endereco, strings.NewReader(formulario.Encode()))
		if err != nil {
			return false, err
		}
		pedido.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resposta, err := cliente.Do(pedido)
		if err != nil {
			return false, err
		}
		defer func() { _ = resposta.Body.Close() }()
		if resposta.StatusCode != http.StatusOK {
			return false, fmt.Errorf("siteverify do Turnstile respondeu %d", resposta.StatusCode)
		}
		var corpo struct {
			Success    bool     `json:"success"`
			ErrorCodes []string `json:"error-codes"`
		}
		if err := json.NewDecoder(io.LimitReader(resposta.Body, 64<<10)).Decode(&corpo); err != nil {
			return false, err
		}
		if !corpo.Success {
			slog.InfoContext(ctx, "turnstile recusou o token", "motivos", strings.Join(corpo.ErrorCodes, ","))
		}
		return corpo.Success, nil
	}
}

// ligado diz se a verificação está ligada (há segredo).
func (v *verificadorTurnstile) ligado() bool { return v.segredo != "" }

// verificar confere o token de quem está no IP. Desligado: nil. Sem token ou recusado: 422
// PLATAFORMA.VERIFICACAO_FALHOU. Cloudflare fora do ar: 503 PLATAFORMA.VERIFICACAO_INDISPONIVEL.
func (v *verificadorTurnstile) verificar(ctx context.Context, token, ip string) error {
	if !v.ligado() {
		return nil
	}
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 2048 {
		return errVerificacaoFalhou
	}
	formulario := url.Values{"secret": {v.segredo}, "response": {token}}
	if ip != "" {
		formulario.Set("remoteip", ip)
	}
	aceito, err := v.enviar(ctx, formulario)
	if err != nil {
		slog.WarnContext(ctx, "turnstile indisponível", "erro", err)
		return errVerificacaoIndisponivel
	}
	if !aceito {
		return errVerificacaoFalhou
	}
	return nil
}
