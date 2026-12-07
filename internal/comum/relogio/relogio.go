// Package relogio dá a hora atual. Todo código lê a hora por aqui, nunca direto do time.Now, para os testes
// controlarem o tempo.
package relogio

import (
	"sync"
	"time"
)

// Relogio devolve o instante atual.
type Relogio interface {
	Agora() time.Time
}

// Sistema é o relógio de verdade.
type Sistema struct{}

// Agora devolve a hora do sistema, em UTC.
func (Sistema) Agora() time.Time { return time.Now().UTC() }

// Fixo é o relógio dos testes: parado até alguém avançar.
type Fixo struct {
	mu sync.Mutex
	t  time.Time
}

// NovoFixo cria um relógio parado em t.
func NovoFixo(t time.Time) *Fixo { return &Fixo{t: t.UTC()} }

// Agora devolve o instante guardado.
func (f *Fixo) Agora() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

// Avancar anda o relógio.
func (f *Fixo) Avancar(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
}
