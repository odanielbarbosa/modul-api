package operacao

import (
	"sync"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Medir recebe a medida de cada requisição (o gancho do app.Handler, depois do log de acesso) e captura, em memória:
// a contagem por minuto/módulo e por endpoint, o erro inesperado (500) e o evento de segurança. Nada vai ao banco
// aqui; a rotina de gravação grava em lote.
func (m *Modulo) Medir(med web.Medida) {
	agora := m.relogio.Agora()
	modulo := catalogo.ModuloDoCaminho(med.Caminho)
	m.marcos.registrar(agora, med, modulo, rotaSemMetodo(med.Rota))
	if modulo == "" {
		modulo = "PLATAFORMA"
	}
	rota := rotaSemMetodo(med.Rota)
	m.requisicoes.registrar(agora, modulo, med.Metodo, rota, med.Status, med.Duracao.Milliseconds())
	if med.Erro != nil {
		m.erros.registrar(doBackend(med, m.cfg.Versao, agora))
	}
	if tipo, email, empresa := eventoDaRequisicao(med); tipo != "" {
		if empresa == "" {
			empresa = med.EmpresaID
		}
		m.seguranca.registrar(agora, tipo, med.Codigo, med.IP, email, metodoConhecido(med.Metodo)+" "+rota, empresa)
	}
}

// empresasExcluidas lembra (em memória, 2 dias) as empresas cuja exclusão passou por aqui: a captura em memória
// ainda pode ter dado delas, que não pode voltar ao banco depois da limpeza (o EmpresasExcluidas do Java).
type empresasExcluidas struct {
	mu      sync.Mutex
	relogio relogio.Relogio
	quando  map[string]time.Time
}

const lembrarExcluidaPor = 48 * time.Hour

func novasEmpresasExcluidas(r relogio.Relogio) *empresasExcluidas {
	return &empresasExcluidas{relogio: r, quando: map[string]time.Time{}}
}

func (e *empresasExcluidas) registrar(empresa string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	agora := e.relogio.Agora()
	for id, t := range e.quando {
		if agora.Sub(t) > lembrarExcluidaPor {
			delete(e.quando, id)
		}
	}
	e.quando[empresa] = agora
}

func (e *empresasExcluidas) contem(empresa string) bool {
	if empresa == "" {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.quando[empresa]
	return ok && e.relogio.Agora().Sub(t) <= lembrarExcluidaPor
}

func (e *empresasExcluidas) recentes() map[string]bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	agora := e.relogio.Agora()
	lista := map[string]bool{}
	for id, t := range e.quando {
		if agora.Sub(t) <= lembrarExcluidaPor {
			lista[id] = true
		}
	}
	return lista
}
