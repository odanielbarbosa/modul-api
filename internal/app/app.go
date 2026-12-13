// Package app monta a API: dependências comuns, tabelas, rotas dos módulos e a cadeia de middlewares. O main só
// lê a configuração e sobe os servidores; os testes montam a mesma API com o DynamoDB Local.
package app

import (
	"context"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/idempotencia"
	"github.com/odanielbarbosa/modul-api/internal/comum/limite"
	"github.com/odanielbarbosa/modul-api/internal/comum/metricas"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/trava"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Deps são as dependências comuns que os módulos recebem.
type Deps struct {
	Dynamo   *dynamo.Cliente
	Relogio  relogio.Relogio
	Emissor  *auth.Emissor
	Fila     *fila.Fila
	Travas   *trava.Travas
	Limites  *limite.Limites
	Metricas *metricas.Metricas
}

// Modulo é um módulo de negócio ou de plataforma: declara as tabelas e registra as rotas.
type Modulo interface {
	Tabelas() []dynamo.DefinicaoDeTabela
	Rotas(rt *web.Roteador)
}

// SemIdempotencia é o módulo que tem rotas sem Idempotency-Key (prefixos de caminho).
type SemIdempotencia interface {
	RotasSemIdempotencia() []string
}

// Opcoes da montagem.
type Opcoes struct {
	Conferencia            auth.Conferencia
	RotaComSenhaProvisoria auth.RotaComSenhaProvisoria
	OrigensDoCORS          []string
	TempoDaRequisicao      time.Duration
	// AoMedir recebe a medida de cada requisição, depois das métricas (o Console de Operação).
	AoMedir func(web.Medida)
}

// NovasDeps cria as dependências comuns.
func NovasDeps(c *dynamo.Cliente, r relogio.Relogio, emissor *auth.Emissor) Deps {
	return Deps{
		Dynamo: c, Relogio: r, Emissor: emissor,
		Fila: fila.Nova(c, r), Travas: trava.Novas(c, r), Limites: limite.Novos(c, r), Metricas: metricas.Novas(),
	}
}

// Tabelas devolve todas as tabelas: a comum e as dos módulos.
func Tabelas(modulos ...Modulo) []dynamo.DefinicaoDeTabela {
	tabelas := []dynamo.DefinicaoDeTabela{comum.Tabela}
	for _, m := range modulos {
		tabelas = append(tabelas, m.Tabelas()...)
	}
	return tabelas
}

// Handler monta a API pública. Ordem dos middlewares, de fora para dentro: request id, log de acesso, recuperação
// de pânico, tempo limite, CORS, autenticação, acesso por tela, idempotência e o roteador.
func Handler(d Deps, o Opcoes, modulos ...Modulo) http.Handler {
	rt := web.NovoRoteador()
	// As sondas do Java na porta pública (/api/livez e /api/readyz pelo Caddy): o teste do deploy, o vigia externo e o
	// aviso de conexão do front usam.
	rt.Handle("GET /livez", http.HandlerFunc(vivo))
	rt.Handle("GET /readyz", pronto(d))
	for _, m := range modulos {
		m.Rotas(rt)
	}
	conferencia := o.Conferencia
	if conferencia == nil {
		conferencia = auth.RecusaTudo{}
	}
	var ignorados []string
	for _, m := range modulos {
		if s, ok := m.(SemIdempotencia); ok {
			ignorados = append(ignorados, s.RotasSemIdempotencia()...)
		}
	}
	tempo := o.TempoDaRequisicao
	if tempo == 0 {
		tempo = 20 * time.Second
	}
	medir := d.Metricas.Medir
	if o.AoMedir != nil {
		medir = func(m web.Medida) {
			d.Metricas.Medir(m)
			o.AoMedir(m)
		}
	}
	return web.Encadear(rt,
		web.RequestID,
		web.LogDeAcesso(medir),
		web.Recuperar,
		web.TempoLimite(tempo),
		web.CORS(o.OrigensDoCORS),
		auth.Autenticar(d.Emissor, conferencia, o.RotaComSenhaProvisoria),
		auth.ExigirTela,
		idempotencia.Nova(d.Dynamo, d.Relogio).Ignorando(ignorados...).Middleware,
	)
}

// HandlerDeGestao serve a saúde e as métricas, na porta de gestão (fora do Caddy).
//   - GET /saude: o processo está de pé (liveness);
//   - GET /saude/pronto: o banco responde (readiness);
//   - GET /metrics: Prometheus.
func HandlerDeGestao(d Deps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /saude", vivo)
	mux.Handle("GET /saude/pronto", pronto(d))
	mux.Handle("GET /metrics", d.Metricas.Handler())
	return mux
}

// vivo responde que o processo está de pé (liveness).
func vivo(w http.ResponseWriter, _ *http.Request) {
	_ = web.JSON(w, http.StatusOK, map[string]string{"status": "UP"})
}

// pronto responde se o banco atende (readiness): 503 quando não.
func pronto(d Deps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancelar := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancelar()
		_, err := d.Dynamo.API.DescribeTable(ctx, &dynamodb.DescribeTableInput{
			TableName: aws.String(d.Dynamo.Tabela(comum.Tabela.Nome)),
		})
		if err != nil {
			_ = web.JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "DOWN", "banco": "indisponível"})
			return
		}
		_ = web.JSON(w, http.StatusOK, map[string]string{"status": "UP"})
	})
}
