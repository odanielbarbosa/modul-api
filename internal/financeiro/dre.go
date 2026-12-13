package financeiro

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// DRE simples por competência (GET /contas/dre?inicio=AAAA-MM&fim=AAAA-MM): receitas e despesas por categoria em cada
// mês e o resultado, de 1 a 12 meses. Conta o valor final (líquido) das contas não canceladas pelo mês de competência
// (sem ela, o do vencimento), pagas ou em aberto, e as ocorrências projetadas dos recorrentes. A fatura do cartão fica
// fora (as compras dela já são as despesas; cartoes.go), e transferência não é conta.

const mesesNoMaximoNaDRE = 12

type linhaDaDRE struct {
	Categoria string     `json:"categoria"`
	Valores   []Dinheiro `json:"valores"`
	Total     Dinheiro   `json:"total"`
}

type respostaDaDRE struct {
	Meses         []string     `json:"meses"`
	Receitas      []linhaDaDRE `json:"receitas"`
	Despesas      []linhaDaDRE `json:"despesas"`
	TotalReceitas []Dinheiro   `json:"totalReceitas"`
	TotalDespesas []Dinheiro   `json:"totalDespesas"`
	Resultado     []Dinheiro   `json:"resultado"`
	Totais        struct {
		Receitas  Dinheiro `json:"receitas"`
		Despesas  Dinheiro `json:"despesas"`
		Resultado Dinheiro `json:"resultado"`
	} `json:"totais"`
}

func (m *Modulo) dre(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	inicio, fim, centroDeCusto := q.mes("inicio"), q.mes("fim"), q.uuid("centroDeCustoId")
	if q.err != nil {
		return q.err
	}
	if inicio == "" || fim == "" {
		return dadosInvalidos("Informe o mês de início e o de fim (AAAA-MM).")
	}
	if inicio > fim {
		return dadosInvalidos("O mês de início não pode ser depois do fim.")
	}
	primeiro, _ := lerData(inicio + "-01")
	var meses []string
	for d := primeiro; d.String()[:len(formatoDoMes)] <= fim; d = d.MaisMeses(1) {
		meses = append(meses, d.String()[:len(formatoDoMes)])
		if len(meses) > mesesNoMaximoNaDRE {
			return dadosInvalidos("A DRE compara no máximo 12 meses.")
		}
	}
	resposta, err := m.calcularDRE(r.Context(), empresa(r), meses, centroDeCusto)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// calcularDRE monta a DRE dos meses (AAAA-MM, em ordem) de um centro de custo ou de todos ("").
func (m *Modulo) calcularDRE(ctx context.Context, e tenant.EmpresaID, meses []string, centroDeCusto string) (respostaDaDRE, error) {
	inicio, fim := meses[0], meses[len(meses)-1]
	f := filtro{centroDeCusto: centroDeCusto, competenciaInicio: inicio, competenciaFim: fim}
	// pela competência: a data de vencimento pode estar em qualquer mês, então a faixa de datas fica aberta (como na
	// lista de Contas com "Período pelo: Competência")
	reais, err := m.contasDoPeriodo(ctx, e, f)
	if err != nil {
		return respostaDaDRE{}, err
	}
	projetadas, err := m.projetar(ctx, e, f)
	if err != nil {
		return respostaDaDRE{}, err
	}
	indice := map[string]int{}
	for i, mes := range meses {
		indice[mes] = i
	}
	resposta := respostaDaDRE{Meses: meses, TotalReceitas: make([]Dinheiro, len(meses)),
		TotalDespesas: make([]Dinheiro, len(meses)), Resultado: make([]Dinheiro, len(meses))}
	linhas := map[string]*linhaDaDRE{}
	var ordem []string
	for _, c := range append(reais, projetadas...) {
		c = c.naParteDoCentro(centroDeCusto)
		i, ok := indice[c.competencia()]
		if !ok || c.Situacao == Cancelado || c.ehFatura() {
			continue
		}
		chave := c.Tipo + "|" + strings.ToLower(c.Categoria)
		l := linhas[chave]
		if l == nil {
			l = &linhaDaDRE{Categoria: c.Categoria, Valores: make([]Dinheiro, len(meses))}
			linhas[chave] = l
			ordem = append(ordem, chave)
		}
		v := c.liquido()
		l.Valores[i] += v
		l.Total += v
		if c.Tipo == Receita {
			resposta.TotalReceitas[i] += v
		} else {
			resposta.TotalDespesas[i] += v
		}
	}
	resposta.Receitas, resposta.Despesas = []linhaDaDRE{}, []linhaDaDRE{}
	for _, chave := range ordem {
		if strings.HasPrefix(chave, Receita+"|") {
			resposta.Receitas = append(resposta.Receitas, *linhas[chave])
		} else {
			resposta.Despesas = append(resposta.Despesas, *linhas[chave])
		}
	}
	for _, lista := range [][]linhaDaDRE{resposta.Receitas, resposta.Despesas} {
		sort.SliceStable(lista, func(i, j int) bool {
			if lista[i].Total != lista[j].Total {
				return lista[i].Total > lista[j].Total
			}
			return compararTexto(lista[i].Categoria, lista[j].Categoria) < 0
		})
	}
	for i := range meses {
		resposta.Resultado[i] = resposta.TotalReceitas[i] - resposta.TotalDespesas[i]
		resposta.Totais.Receitas += resposta.TotalReceitas[i]
		resposta.Totais.Despesas += resposta.TotalDespesas[i]
	}
	resposta.Totais.Resultado = resposta.Totais.Receitas - resposta.Totais.Despesas
	return resposta, nil
}
