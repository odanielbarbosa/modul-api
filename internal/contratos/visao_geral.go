package contratos

import (
	"context"
	"math/big"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Visão geral (GET /contratos/visao-geral): os números da empresa calculados na leitura, sem item de resumo novo.
// Lê os contratos da partição (a mesma consulta da lista: centenas por empresa) e os resumos das medições
// (MEDICOES#, um por contrato que mede). Se a partição crescer demais, o próximo passo é um resumo por empresa
// gravado na transação do contrato.

// janelasDeVencimento da visão geral, em dias a partir de hoje.
var janelasDeVencimento = []int{30, 60, 90}

type respostaDosVencimentos struct {
	Dias       int `json:"dias"`
	Quantidade int `json:"quantidade"`
}

type respostaDaVisaoGeral struct {
	// Ativos: abertos e em vigor hoje (VIGENTE ou A_VENCER).
	Ativos int `json:"ativos"`
	// MensalAReceber e MensalAPagar: soma dos ativos com cliente (fornecedor) que cobram em parcelas, com o valor
	// levado ao mês pela periodicidade (trimestral ÷ 3, semestral ÷ 6, anual ÷ 12; o valor único fica fora).
	MensalAReceber Dinheiro `json:"mensalAReceber"`
	MensalAPagar   Dinheiro `json:"mensalAPagar"`
	// Vencem: abertos com fim entre hoje e hoje + dias (30, 60 e 90, acumulados).
	Vencem []respostaDosVencimentos `json:"vencem"`
	// ReajustesParaAplicar: abertos com reajusteDisponivelEm até hoje.
	ReajustesParaAplicar int `json:"reajustesParaAplicar"`
	// MedicoesEmRascunho: medições em rascunho de todos os contratos; ContratosComRascunho: em quantos contratos.
	MedicoesEmRascunho   int64 `json:"medicoesEmRascunho"`
	ContratosComRascunho int   `json:"contratosComRascunho"`
}

// ativo diz se o contrato está em vigor hoje.
func (c Contrato) ativo(hoje Data) bool {
	s := c.situacaoEm(hoje)
	return s == Vigente || s == AVencer
}

// venceEm diz se o contrato aberto termina entre hoje e hoje + dias.
func (c Contrato) venceEm(hoje Data, dias int) bool {
	return c.aberto() && c.DataFim != "" && !c.fim().Antes(hoje) && !c.fim().Depois(hoje.MaisDias(dias))
}

// reajusteParaAplicar diz se o reajuste já pode ser aplicado hoje.
func (c Contrato) reajusteParaAplicar(hoje Data) bool {
	d := c.reajusteDisponivelEm(hoje)
	return !d.Zero() && !hoje.Antes(d)
}

// rascunhosPorContrato lê os resumos das medições: contrato → medições em rascunho (só os que têm alguma).
func (m *Modulo) rascunhosPorContrato(ctx context.Context, e tenant.EmpresaID) (map[string]int64, error) {
	itens, err := m.doTipo(ctx, e, "MEDICOES#", false)
	if err != nil {
		return nil, err
	}
	var lista []resumoDasMedicoes
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return nil, err
	}
	r := map[string]int64{}
	for _, x := range lista {
		if x.Rascunhos > 0 {
			r[x.ContratoID] = x.Rascunhos
		}
	}
	return r, nil
}

// mensal soma os valores levados ao mês: cada um vezes 12/meses do período, e no fim ÷ 12 (meio para cima), para
// não arredondar contrato a contrato.
type mensal struct{ dozeAvos int64 }

func (s *mensal) somar(c Contrato) {
	if !c.temValor() || c.porMedicao() || c.Periodicidade == "" || c.Periodicidade == Unico {
		return
	}
	s.dozeAvos += int64(*c.Valor) * int64(12/mesesDoPeriodo(c.Periodicidade))
}

func (s mensal) total() Dinheiro {
	return Dinheiro(arredondarMeioParaCima(big.NewInt(s.dozeAvos), big.NewInt(12)).Int64())
}

func (m *Modulo) visaoGeral(w http.ResponseWriter, r *http.Request) error {
	ctx, e := r.Context(), empresa(r)
	contratos, err := m.todosOsContratos(ctx, e)
	if err != nil {
		return err
	}
	rascunhos, err := m.rascunhosPorContrato(ctx, e)
	if err != nil {
		return err
	}
	hoje := m.hoje()
	var receber, pagar mensal
	resposta := respostaDaVisaoGeral{Vencem: make([]respostaDosVencimentos, len(janelasDeVencimento))}
	for i, dias := range janelasDeVencimento {
		resposta.Vencem[i].Dias = dias
	}
	for _, c := range contratos {
		if c.ativo(hoje) {
			resposta.Ativos++
			switch c.Tipo {
			case Cliente:
				receber.somar(c)
			case Fornecedor:
				pagar.somar(c)
			}
		}
		for i, dias := range janelasDeVencimento {
			if c.venceEm(hoje, dias) {
				resposta.Vencem[i].Quantidade++
			}
		}
		if c.reajusteParaAplicar(hoje) {
			resposta.ReajustesParaAplicar++
		}
		if n := rascunhos[c.ID]; n > 0 {
			resposta.MedicoesEmRascunho += n
			resposta.ContratosComRascunho++
		}
	}
	resposta.MensalAReceber, resposta.MensalAPagar = receber.total(), pagar.total()
	return web.JSON(w, http.StatusOK, resposta)
}
