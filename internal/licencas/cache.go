package licencas

import (
	"sync"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

// cache curto em memória (o CacheCurto do Java): cada valor vale por um prazo; limpar() esquece tudo.
type cache[K comparable, V any] struct {
	mu      sync.Mutex
	relogio relogio.Relogio
	prazo   time.Duration
	itens   map[K]entrada[V]
	geracao uint64
}

type entrada[V any] struct {
	valor V
	ate   time.Time
}

func novoCache[K comparable, V any](r relogio.Relogio, prazo time.Duration) *cache[K, V] {
	return &cache[K, V]{relogio: r, prazo: prazo, itens: map[K]entrada[V]{}}
}

// obter devolve o valor guardado ou carrega. Uma carga que começou antes de um limpar() não fica guardada.
func (c *cache[K, V]) obter(k K, carregar func() (V, error)) (V, error) {
	c.mu.Lock()
	agora := c.relogio.Agora()
	if e, ok := c.itens[k]; ok && agora.Before(e.ate) {
		c.mu.Unlock()
		return e.valor, nil
	}
	geracao := c.geracao
	c.mu.Unlock()
	v, err := carregar()
	if err != nil {
		return v, err
	}
	c.mu.Lock()
	if c.geracao == geracao {
		c.itens[k] = entrada[V]{valor: v, ate: agora.Add(c.prazo)}
	}
	c.mu.Unlock()
	return v, nil
}

func (c *cache[K, V]) limpar() {
	c.mu.Lock()
	c.itens = map[K]entrada[V]{}
	c.geracao++
	c.mu.Unlock()
}
