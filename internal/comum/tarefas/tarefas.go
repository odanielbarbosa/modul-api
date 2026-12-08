// Package tarefas guarda EM MEMÓRIA a última execução de cada tarefa em segundo plano (rotinas com trava, fila) e o
// último sucesso, para o Console de Operação (GET /operacao/tarefas), como o RegistroDeTarefas do Java. Nada vai
// para o banco: depois de um reinício a lista recomeça.
package tarefas

import (
	"sort"
	"sync"
	"time"
)

// limite de tarefas distintas (os nomes vêm do código, mas o mapa tem teto).
const limite = 500

// Execucao é uma execução de uma tarefa.
type Execucao struct {
	Nome      string
	Inicio    time.Time
	Duracao   time.Duration
	Sucesso   bool
	Itens     int64
	Falhas    int64
	Detalhe   string
	SucessoEm time.Time // último sucesso desde a subida (zero = nenhum); preenchido pelo registro
}

var (
	mu      sync.Mutex
	ultimas = map[string]Execucao{}
)

// Registrar guarda a execução como a última da tarefa.
func Registrar(e Execucao) {
	mu.Lock()
	defer mu.Unlock()
	anterior, existe := ultimas[e.Nome]
	if !existe && len(ultimas) >= limite {
		return
	}
	if e.Sucesso {
		e.SucessoEm = e.Inicio
	} else {
		e.SucessoEm = anterior.SucessoEm
	}
	ultimas[e.Nome] = e
}

// Todas em ordem de nome.
func Todas() []Execucao {
	mu.Lock()
	defer mu.Unlock()
	lista := make([]Execucao, 0, len(ultimas))
	for _, e := range ultimas {
		lista = append(lista, e)
	}
	sort.Slice(lista, func(i, j int) bool { return lista[i].Nome < lista[j].Nome })
	return lista
}
