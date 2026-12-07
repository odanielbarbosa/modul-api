package plataforma

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// Paginação das listas (a do Java: ?pagina=0&tamanho=20&ordenar=nome,asc). As listas desta tabela são pequenas
// (usuários de uma empresa, empresas da plataforma): lê a partição inteira, filtra e ordena em memória.
const (
	tamanhoPadrao = 20
	tamanhoMaximo = 100
	paginaMaxima  = 10_000
)

// Pagina é o JSON de toda lista paginada (pagina começa em 0).
type Pagina[T any] struct {
	Itens        []T   `json:"itens"`
	Pagina       int   `json:"pagina"`
	Tamanho      int   `json:"tamanho"`
	TotalItens   int64 `json:"totalItens"`
	TotalPaginas int   `json:"totalPaginas"`
}

type paginacao struct {
	pagina, tamanho int
	campo           string
	decrescente     bool
}

func errParametro(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.PARAMETRO_INVALIDO", mensagem)
}

// lerPaginacao lê pagina, tamanho e ordenar, com os campos aceitos e o padrão ("nome,asc").
func lerPaginacao(r *http.Request, padrao string, ordenaveis ...string) (paginacao, error) {
	q := r.URL.Query()
	inteiro := func(nome string, valor int) (int, error) {
		texto := strings.TrimSpace(q.Get(nome))
		if texto == "" {
			return valor, nil
		}
		n, err := strconv.Atoi(texto)
		if err != nil {
			return 0, errParametro(nome + " deve ser um número inteiro.")
		}
		return n, nil
	}
	pagina, err := inteiro("pagina", 0)
	if err != nil {
		return paginacao{}, err
	}
	if pagina < 0 || pagina > paginaMaxima {
		return paginacao{}, errParametro("pagina deve estar entre 0 e " + strconv.Itoa(paginaMaxima) + ".")
	}
	tamanho, err := inteiro("tamanho", tamanhoPadrao)
	if err != nil {
		return paginacao{}, err
	}
	if tamanho < 1 {
		return paginacao{}, errParametro("tamanho deve ser maior ou igual a 1.")
	}
	ordenar := q.Get("ordenar")
	if strings.TrimSpace(ordenar) == "" {
		ordenar = padrao
	}
	partes := strings.Split(ordenar, ",")
	if len(partes) > 2 || strings.TrimSpace(partes[0]) == "" {
		return paginacao{}, errParametro("ordenar deve ser 'campo' ou 'campo,asc|desc'.")
	}
	direcao := "ASC"
	if len(partes) == 2 {
		direcao = strings.ToUpper(strings.TrimSpace(partes[1]))
	}
	if direcao != "ASC" && direcao != "DESC" {
		return paginacao{}, errParametro("Direção de ordenação inválida: use asc ou desc.")
	}
	campo := strings.TrimSpace(partes[0])
	if !contem(ordenaveis, campo) {
		return paginacao{}, errParametro("Não é possível ordenar por '" + campo + "'. Campos aceitos: " +
			strings.Join(ordenaveis, ", ") + ".")
	}
	return paginacao{pagina: pagina, tamanho: min(tamanho, tamanhoMaximo), campo: campo, decrescente: direcao == "DESC"}, nil
}

// paginar ordena (pela chave do campo; empate pelo id) e corta a página.
func paginar[T any, R any](lista []T, p paginacao, chave func(T, string) string, id func(T) string, resposta func(T) R) Pagina[R] {
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := chave(lista[i], p.campo), chave(lista[j], p.campo)
		if a == b {
			return id(lista[i]) < id(lista[j])
		}
		if p.decrescente {
			return a > b
		}
		return a < b
	})
	total := len(lista)
	inicio := min(p.pagina*p.tamanho, total)
	fim := min(inicio+p.tamanho, total)
	itens := make([]R, 0, fim-inicio)
	for _, item := range lista[inicio:fim] {
		itens = append(itens, resposta(item))
	}
	return Pagina[R]{Itens: itens, Pagina: p.pagina, Tamanho: p.tamanho, TotalItens: int64(total),
		TotalPaginas: (total + p.tamanho - 1) / p.tamanho}
}

// chaveDeTexto ordena texto como o Postgres (collation pt-BR): sem diferenciar maiúsculas nem acentos ("Ártico"
// entre "Alfa" e "Beta").
func chaveDeTexto(s string) string {
	return strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s)))
}
