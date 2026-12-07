// Package metricas expõe as métricas no formato do Prometheus (porta de gestão, /metrics): as do Go e a duração
// das requisições por rota.
package metricas

import (
	"net/http"
	"strconv"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Metricas guarda o registro e os medidores.
type Metricas struct {
	registro    *prometheus.Registry
	requisicoes *prometheus.HistogramVec
}

// Novas cria as métricas.
func Novas() *Metricas {
	r := prometheus.NewRegistry()
	r.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	requisicoes := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "modul_http_requisicoes_segundos",
		Help:    "Duração das requisições HTTP, por método, rota e status.",
		Buckets: prometheus.DefBuckets,
	}, []string{"metodo", "rota", "status"})
	r.MustRegister(requisicoes)
	return &Metricas{registro: r, requisicoes: requisicoes}
}

// Medir registra uma requisição concluída (vai no web.LogDeAcesso).
func (m *Metricas) Medir(md web.Medida) {
	m.requisicoes.WithLabelValues(md.Metodo, md.Rota, strconv.Itoa(md.Status)).Observe(md.Duracao.Seconds())
}

// Handler serve o /metrics.
func (m *Metricas) Handler() http.Handler {
	return promhttp.HandlerFor(m.registro, promhttp.HandlerOpts{})
}
