package financeiro

import (
	"context"
	"net/http"
	"sort"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Quem me deve: as receitas em aberto já vencidas, agrupadas por cliente (as sem cliente num grupo só), do maior total
// para o menor. Lê o índice das pendentes (GSI3), nada de varrer as contas pagas, e soma as ocorrências vencidas dos
// recorrentes que ninguém lançou (ocorrencias.go).

type respostaDoDevedor struct {
	FornecedorOuClienteID *string  `json:"fornecedorOuClienteId"`
	Nome                  string   `json:"nome"`
	Telefone              *string  `json:"telefone"`
	Email                 *string  `json:"email"`
	Total                 Dinheiro `json:"total"`
	Quantidade            int      `json:"quantidade"`
	MaiorAtrasoEmDias     int      `json:"maiorAtrasoEmDias"`
	VencimentoMaisAntigo  Data     `json:"vencimentoMaisAntigo"`
}

const semClienteInformado = "Sem cliente informado"

func (m *Modulo) quemMeDeve(w http.ResponseWriter, r *http.Request) error {
	resposta, err := m.devedores(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// devedores: as receitas vencidas em aberto por cliente, de quem deve mais para quem deve menos.
func (m *Modulo) devedores(ctx context.Context, e tenant.EmpresaID) ([]respostaDoDevedor, error) {
	hoje := m.hoje()
	abertas, err := m.contasEmAberto(ctx, e)
	if err != nil {
		return nil, err
	}
	projetadas, err := m.projetar(ctx, e, filtro{tipo: Receita, situacao: Pendente, fim: hoje.MaisDias(-1)})
	if err != nil {
		return nil, err
	}
	grupos := map[string]*respostaDoDevedor{}
	var ordem []string
	for _, c := range append(abertas, projetadas...) {
		if c.Tipo != Receita || c.Situacao != Pendente || c.ehFatura() {
			continue
		}
		venc, ok := lerData(c.DataVencimento)
		if !ok || !venc.Antes(hoje) {
			continue
		}
		g := grupos[c.FornecedorOuClienteID]
		if g == nil {
			g = &respostaDoDevedor{FornecedorOuClienteID: nulo(c.FornecedorOuClienteID), Nome: c.FornecedorOuClienteNome,
				VencimentoMaisAntigo: venc}
			if c.FornecedorOuClienteID == "" {
				g.Nome = semClienteInformado
			}
			grupos[c.FornecedorOuClienteID] = g
			ordem = append(ordem, c.FornecedorOuClienteID)
		}
		g.Total += c.liquido()
		g.Quantidade++
		if venc.Antes(g.VencimentoMaisAntigo) {
			g.VencimentoMaisAntigo = venc
		}
	}
	resposta := make([]respostaDoDevedor, 0, len(ordem))
	for _, id := range ordem {
		g := grupos[id]
		g.MaiorAtrasoEmDias = int(hoje.t.Sub(g.VencimentoMaisAntigo.t) / (24 * time.Hour))
		if id != "" {
			f, ok, err := m.fornecedorOuCliente(ctx, e, id)
			if err != nil {
				return nil, err
			}
			if ok {
				g.Nome, g.Telefone, g.Email = f.Nome, nulo(f.Telefone), nulo(f.Email)
			}
		}
		resposta = append(resposta, *g)
	}
	sort.SliceStable(resposta, func(i, j int) bool {
		if resposta[i].Total != resposta[j].Total {
			return resposta[i].Total > resposta[j].Total
		}
		return compararTexto(resposta[i].Nome, resposta[j].Nome) < 0
	})
	return resposta, nil
}
