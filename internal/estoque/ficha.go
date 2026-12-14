package estoque

import (
	"net/http"
	"sort"
	"strings"

	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Ficha do material (o kardex): os movimentos do material em ordem cronológica (data, depois a hora da gravação),
// com a entrada, a saída e o saldo depois de cada um, calculados aqui. Com localId, conta só o que entra e sai daquele
// local (a transferência é saída de um e entrada do outro); sem, conta o total da empresa (a transferência não muda o
// total e aparece sem entrada nem saída). Cancelado aparece marcado e não conta. Lê os movimentos da partição, como a
// lista de movimentações, e soma o que vem antes do período e da página.

type linhaDaFicha struct {
	respostaDoMovimento
	Entrada   *Quantidade `json:"entrada"`
	Saida     *Quantidade `json:"saida"`
	SaldoApos Quantidade  `json:"saldoApos"`
	antes     Quantidade
}

type respostaDaFicha struct {
	Material             respostaDoMaterial `json:"material"`
	LocalID              *string            `json:"localId"`
	LocalNome            *string            `json:"localNome"`
	Inicio               Data               `json:"inicio"`
	Fim                  Data               `json:"fim"`
	SaldoAnterior        Quantidade         `json:"saldoAnterior"`
	SaldoInicialDaPagina Quantidade         `json:"saldoInicialDaPagina"`
	SaldoFinal           Quantidade         `json:"saldoFinal"`
	EntradasNoPeriodo    Quantidade         `json:"entradasNoPeriodo"`
	SaidasNoPeriodo      Quantidade         `json:"saidasNoPeriodo"`
	Itens                []linhaDaFicha     `json:"itens"`
	Pagina               int                `json:"pagina"`
	Tamanho              int                `json:"tamanho"`
	TotalItens           int64              `json:"totalItens"`
	TotalPaginas         int                `json:"totalPaginas"`
}

// efeitoNaFicha é a entrada e a saída do movimento no escopo (local ou total); conta = false quando o movimento não
// toca o local pedido.
func efeitoNaFicha(mv Movimento, local string) (entrada, saida Quantidade, conta bool) {
	q := Quantidade(mv.Quantidade)
	if local != "" {
		if mv.LocalDestinoID == local {
			entrada = q
		}
		if mv.LocalOrigemID == local {
			saida = q
		}
		return entrada, saida, mv.LocalDestinoID == local || mv.LocalOrigemID == local
	}
	switch {
	case mv.LocalDestinoID != "" && mv.LocalOrigemID == "":
		entrada = q
	case mv.LocalOrigemID != "" && mv.LocalDestinoID == "":
		saida = q
	}
	return entrada, saida, true
}

func quantidadeOuNula(q Quantidade) *Quantidade {
	if q == 0 {
		return nil
	}
	return &q
}

// fichaDoMaterial: GET /estoque/materiais/{id}/ficha?localId=&inicio=&fim=&pagina=&tamanho= (só da mais antiga para
// a mais recente). saldoAnterior = antes do início do período; saldoInicialDaPagina = antes da 1ª linha da página;
// saldoFinal = no fim do período.
func (m *Modulo) fichaDoMaterial(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	c := lerConsulta(r)
	local := c.uuid("localId")
	inicio, fim := c.data("inicio"), c.data("fim")
	p := c.paginacao([]string{"data"}, "data,asc")
	if c.err == nil && p.Decrescente {
		c.falhar(parametroInvalido("A ficha só ordena da mais antiga para a mais recente (data,asc)."))
	}
	if c.err != nil {
		return c.err
	}
	for _, d := range []Data{inicio, fim} {
		if err := dataAceita(d); err != nil {
			return err
		}
	}
	if !inicio.Zero() && !fim.Zero() && fim.Antes(inicio) {
		return regra("PERIODO_INVALIDO", "O fim do período não pode ser antes do início.")
	}
	ctx, e := r.Context(), empresa(r)
	mat, err := m.materialExistente(ctx, e, id)
	if err != nil {
		return err
	}
	total, err := m.saldoTotal(ctx, e, id)
	if err != nil {
		return err
	}
	res := respostaDaFicha{Material: deMaterial(materialComSaldo{mat, total}), Inicio: inicio, Fim: fim,
		Pagina: p.Pagina, Tamanho: p.Tamanho, Itens: []linhaDaFicha{}}
	if local != "" {
		l, err := m.localExistente(ctx, e, local)
		if err != nil {
			return err
		}
		res.LocalID, res.LocalNome = &l.ID, &l.Nome
	}
	todos, err := doTipo[Movimento](ctx, m, e, prefixoDosMovimentos)
	if err != nil {
		return err
	}
	cad, err := m.lerCadastros(ctx, e)
	if err != nil {
		return err
	}
	var movs []Movimento
	for _, mv := range todos {
		if mv.MaterialID == id {
			movs = append(movs, mv)
		}
	}
	sort.SliceStable(movs, func(i, j int) bool {
		a, b := movs[i], movs[j]
		if cmp := strings.Compare(a.Data, b.Data); cmp != 0 {
			return cmp < 0
		}
		if a.CriadoEm != b.CriadoEm {
			return a.CriadoEm < b.CriadoEm
		}
		return a.ID < b.ID
	})
	var saldo Quantidade
	var linhas []linhaDaFicha
	for _, mv := range movs {
		entrada, saida, conta := efeitoNaFicha(mv, local)
		if !conta {
			continue
		}
		data := dataGravada(mv.Data)
		if !fim.Zero() && data.Depois(fim) {
			break
		}
		if !inicio.Zero() && data.Antes(inicio) {
			if !mv.cancelado() {
				saldo += entrada - saida
			}
			continue
		}
		if len(linhas) == 0 {
			res.SaldoAnterior = saldo
		}
		antes := saldo
		if !mv.cancelado() {
			saldo += entrada - saida
			res.EntradasNoPeriodo += entrada
			res.SaidasNoPeriodo += saida
		}
		linhas = append(linhas, linhaDaFicha{respostaDoMovimento: cad.movimento(mv), Entrada: quantidadeOuNula(entrada),
			Saida: quantidadeOuNula(saida), SaldoApos: saldo, antes: antes})
	}
	if len(linhas) == 0 {
		res.SaldoAnterior = saldo
	}
	res.SaldoFinal = saldo
	de := min(p.Pagina*p.Tamanho, len(linhas))
	ate := min(de+p.Tamanho, len(linhas))
	res.Itens = append(res.Itens, linhas[de:ate]...)
	res.SaldoInicialDaPagina = saldo
	if de < len(linhas) {
		res.SaldoInicialDaPagina = linhas[de].antes
	}
	res.TotalItens = int64(len(linhas))
	res.TotalPaginas = (len(linhas) + p.Tamanho - 1) / p.Tamanho
	return web.JSON(w, http.StatusOK, res)
}
