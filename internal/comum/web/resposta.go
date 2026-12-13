// Package web reúne o que toda rota usa: ler e escrever JSON, responder erros no formato ProblemDetail, os
// middlewares (request id, log de acesso, recuperação de pânico, tempo limite, CORS) e o roteador.
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"runtime/debug"
	"strconv"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// MaximoDoCorpo é o tamanho máximo de um corpo JSON.
const MaximoDoCorpo = 1 << 20

// Handler é uma rota que pode devolver erro: o erro vira a resposta certa (Responder).
type Handler func(w http.ResponseWriter, r *http.Request) error

// ServeHTTP faz o Handler servir como http.Handler.
func (h Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := h(w, r); err != nil {
		Responder(w, r, err)
	}
}

// JSON escreve a resposta em JSON.
func JSON(w http.ResponseWriter, status int, corpo any) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if corpo == nil {
		return nil
	}
	return json.NewEncoder(w).Encode(corpo)
}

// LerJSON lê o corpo JSON em destino e valida (tags "validate"). Campo desconhecido é ignorado, como no Java.
func LerJSON(r *http.Request, destino any) error {
	corpo := http.MaxBytesReader(nil, r.Body, MaximoDoCorpo)
	if err := json.NewDecoder(corpo).Decode(destino); err != nil {
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			return erros.Novo(erros.RequisicaoInvalida, "COMUM.CORPO_GRANDE_DEMAIS", "O corpo da requisição é grande demais.")
		}
		if errors.Is(err, io.EOF) {
			return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "O corpo da requisição está vazio.")
		}
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "O corpo da requisição não é um JSON válido.")
	}
	return Validar(destino)
}

// LerJSONDeSessao é o LerJSON das rotas públicas que abrem sessão (login, Google, cadastro, primeiro acesso): exige
// Content-Type application/json. Um formulário de outro site só manda text/plain, urlencoded ou multipart sem
// preflight de CORS; com corpo text/plain montado como JSON, ele faria a vítima entrar na conta do atacante (CSRF de
// login, o cookie da sessão é gravado na navegação de nível superior). application/json exige o preflight, que o
// CORS da API recusa para origem fora da lista.
func LerJSONDeSessao(r *http.Request, destino any) error {
	tipo, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || tipo != "application/json" {
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
			"O corpo da requisição precisa ser JSON (Content-Type: application/json).")
	}
	return LerJSON(r, destino)
}

// Problema escreve uma resposta de erro.
func Problema(w http.ResponseWriter, p erros.Problema) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.Status)
	_ = json.NewEncoder(w).Encode(p)
}

// SegundosParaTentarDeNovo vai no Retry-After de uma falha temporária.
const SegundosParaTentarDeNovo = 5

// StatusCanceladoPeloCliente é o 499 do nginx: o cliente fechou a conexão antes da resposta (ninguém vai lê-la).
const StatusCanceladoPeloCliente = 499

// CanceladoPeloCliente diz se o erro veio de o cliente ter desistido da requisição: o contexto dela foi cancelado
// (não estourou o tempo limite, que continua sendo erro nosso) e o erro carrega esse cancelamento.
func CanceladoPeloCliente(r *http.Request, err error) bool {
	return errors.Is(r.Context().Err(), context.Canceled) && errors.Is(err, context.Canceled)
}

// Responder transforma um erro na resposta HTTP:
//   - erro de negócio → o status do tipo, com o código dele;
//   - campos inválidos → 400 COMUM.DADOS_INVALIDOS com a lista dos campos;
//   - falha temporária do banco → 503 COMUM.INDISPONIVEL_TEMPORARIAMENTE com Retry-After (nunca 500);
//   - o cliente desistiu (fechou a aba, trocou de página) → 499, só no log de info: não é falha nossa;
//   - qualquer outra coisa → 500 COMUM.ERRO_INTERNO, sem detalhes internos (o erro fica no log, com o requestId).
func Responder(w http.ResponseWriter, r *http.Request, err error) {
	caminho := r.URL.Path
	if e, ok := erros.Como(err); ok {
		if e.TentarDeNovoEm > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(e.TentarDeNovoEm))
		}
		Problema(w, erros.DoErro(e, caminho))
		return
	}
	var invalidos *CamposInvalidos
	if errors.As(err, &invalidos) {
		p := erros.PorStatus(http.StatusBadRequest, "Dados inválidos", invalidos.Error(), caminho)
		p.Codigo = "COMUM.DADOS_INVALIDOS"
		p.Campos = invalidos.Campos
		Problema(w, p)
		return
	}
	if dynamo.Temporaria(err) {
		slog.WarnContext(r.Context(), "banco indisponível", "erro", err.Error())
		w.Header().Set("Retry-After", strconv.Itoa(SegundosParaTentarDeNovo))
		p := erros.PorStatus(http.StatusServiceUnavailable, "Serviço temporariamente indisponível",
			"O serviço está instável. Tente de novo em instantes.", caminho)
		p.Codigo = "COMUM.INDISPONIVEL_TEMPORARIAMENTE"
		p.Motivo = "BANCO_INDISPONIVEL"
		Problema(w, p)
		return
	}
	if CanceladoPeloCliente(r, err) {
		slog.InfoContext(r.Context(), "requisição cancelada pelo cliente", "erro", err.Error())
		p := erros.PorStatus(StatusCanceladoPeloCliente, "Requisição cancelada", "O cliente cancelou a requisição.", caminho)
		p.Codigo = "COMUM.CANCELADO_PELO_CLIENTE"
		Problema(w, p)
		return
	}
	slog.ErrorContext(r.Context(), "erro inesperado", "erro", err.Error())
	anotarErro(r.Context(), ErroInterno{Tipo: fmt.Sprintf("%T", err), Mensagem: err.Error(), Pilha: string(debug.Stack())})
	Problema(w, erros.PorStatus(http.StatusInternalServerError, "Erro interno",
		"Erro inesperado. Se persistir, informe ao suporte o código da requisição (X-Request-Id).", caminho))
}
