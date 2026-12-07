package main

import (
	"context"
	"fmt"
	"sort"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/jackc/pgx/v5"

	"github.com/odanielbarbosa/modul-api/internal/financeiro"
)

// somasDaEmpresa são os totais calculados pelo próprio Postgres (SUM ... GROUP BY), para conferir os lançamentos e
// os itens de resumo gravados no DynamoDB.
type somasDaEmpresa struct {
	// porSituacao: "TIPO SITUACAO" → valor e quantidade de todos os lançamentos (cancelados também).
	porSituacao map[string]soma
	obras       map[string]financeiro.Totais
	// despesasPorObra: obra → despesas não canceladas (pago, pendente, quantidade).
	despesasPorObra map[string]financeiro.TotalDaCategoria
	contrapartes    map[string]financeiro.Totais
}

type soma struct {
	valor      int64
	quantidade int64
}

func (p *plano) lerSomasDoFinanceiro(ctx context.Context, org *origem) error {
	return org.porEmpresa(ctx, `
		SELECT empresa_id::text, coalesce(obra_id::text, ''), coalesce(contraparte_id::text, ''), tipo, situacao,
		       sum((valor * 100)::bigint), count(*)
		  FROM gestaofinanceira.lancamento WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)
		 GROUP BY 1, 2, 3, 4, 5`, func(r pgx.Rows) error {
		var e, obra, contraparte, tipo, situacao string
		var valor, quantidade int64
		if err := r.Scan(&e, &obra, &contraparte, &tipo, &situacao, &valor, &quantidade); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		s := p.somas[e]
		if s == nil {
			s = &somasDaEmpresa{porSituacao: map[string]soma{}, obras: map[string]financeiro.Totais{},
				despesasPorObra: map[string]financeiro.TotalDaCategoria{}, contrapartes: map[string]financeiro.Totais{}}
			p.somas[e] = s
		}
		x := s.porSituacao[tipo+" "+situacao]
		x.valor += valor
		x.quantidade += quantidade
		s.porSituacao[tipo+" "+situacao] = x
		if situacao == financeiro.Cancelado {
			return nil
		}
		somar := func(t financeiro.Totais) financeiro.Totais {
			v := financeiro.Dinheiro(valor)
			switch {
			case tipo == financeiro.Receita && situacao == financeiro.Pago:
				t.ReceitasRecebidas += v
			case tipo == financeiro.Despesa && situacao == financeiro.Pago:
				t.DespesasPagas += v
			case tipo == financeiro.Despesa:
				t.DespesasPendentes += v
			default:
				t.ReceitasPendentes += v
			}
			t.Quantidade += quantidade
			return t
		}
		if obra != "" {
			s.obras[obra] = somar(s.obras[obra])
			if tipo == financeiro.Despesa {
				d := s.despesasPorObra[obra]
				if situacao == financeiro.Pago {
					d.Pago += financeiro.Dinheiro(valor)
				} else {
					d.Pendente += financeiro.Dinheiro(valor)
				}
				d.Quantidade += quantidade
				s.despesasPorObra[obra] = d
			}
		}
		if contraparte != "" {
			s.contrapartes[contraparte] = somar(s.contrapartes[contraparte])
		}
		return nil
	})
}

// resultadoDosTotais diz o que foi conferido.
type resultadoDosTotais struct {
	empresas, obras, contrapartes int
}

// conferirTotais compara, empresa por empresa, as somas do Postgres com os lançamentos e os resumos do DynamoDB (ou
// do plano, no modo seco).
func (p *plano) conferirTotais(itens []itemPlanejado) error {
	porEmpresa := map[string][]itemPlanejado{}
	for _, i := range itens {
		if i.tabela == moduloFinanceiro && !i.global {
			porEmpresa[i.empresa] = append(porEmpresa[i.empresa], i)
		}
	}
	var r resultadoDosTotais
	empresas := make([]string, 0, len(p.somas))
	for e := range p.somas {
		empresas = append(empresas, e)
	}
	for e := range porEmpresa {
		if p.somas[e] == nil {
			empresas = append(empresas, e)
		}
	}
	sort.Strings(empresas)
	for _, e := range empresas {
		s := p.somas[e]
		if s == nil {
			s = &somasDaEmpresa{}
		}
		brutos := make([]map[string]types.AttributeValue, 0, len(porEmpresa[e]))
		for _, i := range porEmpresa[e] {
			brutos = append(brutos, i.item)
		}
		lancs, err := financeiro.LancamentosDosItens(brutos)
		if err != nil {
			return err
		}
		resumos, err := financeiro.ResumosDosItens(brutos)
		if err != nil {
			return err
		}
		r.empresas++

		gravado := map[string]soma{}
		for _, l := range lancs {
			x := gravado[l.Tipo+" "+l.Situacao]
			x.valor += int64(l.Valor)
			x.quantidade++
			gravado[l.Tipo+" "+l.Situacao] = x
		}
		for _, k := range unirChaves(s.porSituacao, gravado) {
			if s.porSituacao[k] != gravado[k] {
				p.divergencia("financeiro: empresa %s: lançamentos %s: Postgres %s em %d, DynamoDB %s em %d", e, k,
					reais(s.porSituacao[k].valor), s.porSituacao[k].quantidade, reais(gravado[k].valor), gravado[k].quantidade)
			}
		}
		for _, obra := range unirChaves(s.obras, resumos.Obras) {
			r.obras++
			if !totaisIguais(s.obras[obra], resumos.Obras[obra]) {
				p.divergencia("financeiro: empresa %s: resumo do centro de custo %s: Postgres %s, DynamoDB %s", e, obra,
					textoDosTotais(s.obras[obra]), textoDosTotais(resumos.Obras[obra]))
			}
		}
		for _, obra := range unirChaves(s.despesasPorObra, resumos.ObraCategoria) {
			var g financeiro.TotalDaCategoria
			for _, c := range resumos.ObraCategoria[obra] {
				g.Pago += c.Pago
				g.Pendente += c.Pendente
				g.Quantidade += c.Quantidade
			}
			if q := s.despesasPorObra[obra]; q.Pago != g.Pago || q.Pendente != g.Pendente || q.Quantidade != g.Quantidade {
				p.divergencia("financeiro: empresa %s: despesas por categoria do centro de custo %s: Postgres pago %s e "+
					"pendente %s (%d), DynamoDB pago %s e pendente %s (%d)", e, obra, reais(int64(q.Pago)),
					reais(int64(q.Pendente)), q.Quantidade, reais(int64(g.Pago)), reais(int64(g.Pendente)), g.Quantidade)
			}
		}
		for _, c := range unirChaves(s.contrapartes, resumos.Contrapartes) {
			r.contrapartes++
			if !totaisIguais(s.contrapartes[c], resumos.Contrapartes[c]) {
				p.divergencia("financeiro: empresa %s: resumo do fornecedor/cliente %s: Postgres %s, DynamoDB %s", e, c,
					textoDosTotais(s.contrapartes[c]), textoDosTotais(resumos.Contrapartes[c]))
			}
		}
	}
	p.rel.Totais = fmt.Sprintf("%d empresa(s), %d centro(s) de custo e %d fornecedor(es)/cliente(s): lançamentos por "+
		"tipo e situação e resumos conferidos com as somas do Postgres", r.empresas, r.obras, r.contrapartes)
	return nil
}

func totaisIguais(a, b financeiro.Totais) bool {
	return a.ReceitasRecebidas == b.ReceitasRecebidas && a.ReceitasPendentes == b.ReceitasPendentes &&
		a.DespesasPagas == b.DespesasPagas && a.DespesasPendentes == b.DespesasPendentes && a.Quantidade == b.Quantidade
}

func textoDosTotais(t financeiro.Totais) string {
	return fmt.Sprintf("recebidas %s, a receber %s, pagas %s, a pagar %s (%d)", reais(int64(t.ReceitasRecebidas)),
		reais(int64(t.ReceitasPendentes)), reais(int64(t.DespesasPagas)), reais(int64(t.DespesasPendentes)), t.Quantidade)
}

func reais(centavos int64) string {
	sinal := ""
	if centavos < 0 {
		sinal, centavos = "-", -centavos
	}
	return fmt.Sprintf("%sR$ %d,%02d", sinal, centavos/100, centavos%100)
}

func unirChaves[A, B any](a map[string]A, b map[string]B) []string {
	vistas := map[string]bool{}
	for k := range a {
		vistas[k] = true
	}
	for k := range b {
		vistas[k] = true
	}
	lista := make([]string, 0, len(vistas))
	for k := range vistas {
		lista = append(lista, k)
	}
	sort.Strings(lista)
	return lista
}
