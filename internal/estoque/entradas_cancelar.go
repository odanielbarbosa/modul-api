package estoque

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// Cancelar a entrada inteira de uma nota: todos os movimentos dela que ainda valem (o saldo de cada material sai do
// local; sem saldo para um, recusa tudo) e as contas a pagar PENDENTES que ela gerou, numa transação só. Se as contas
// não cabem nela (muitas parcelas), o estoque é gravado primeiro e as contas logo depois: se essa segunda parte
// falhar, cancelar de novo termina o que faltou. Nota com conta já paga é recusada, sem mexer em nada.

func (m *Modulo) entradaExistente(ctx context.Context, e tenant.EmpresaID, id string) (Entrada, error) {
	var en Entrada
	ok, err := m.obter(ctx, e, skEntrada(id), &en)
	if err == nil && !ok {
		err = naoEncontrado("ENTRADA_NAO_ENCONTRADA", "Entrada "+id+" não existe.")
	}
	return en, err
}

// responderEntrada é a entrada com as contas vivas que ela gerou.
func (m *Modulo) responderEntrada(ctx context.Context, e tenant.EmpresaID, en Entrada) (respostaDaEntrada, error) {
	c, err := m.lerCadastros(ctx, e)
	if err != nil {
		return respostaDaEntrada{}, err
	}
	r := c.entrada(en)
	fin, ok := m.financeiro.(financeiroapi.CancelamentoDoEstoque)
	if !ok || len(en.ContaIDs) == 0 {
		return r, nil
	}
	situacoes, err := fin.SituacoesDasContas(ctx, e, en.ContaIDs)
	if err != nil {
		return respostaDaEntrada{}, err
	}
	r.Contas = contarContas(situacoes)
	return r, nil
}

func contarContas(situacoes map[string]string) *respostaDasContasDaEntrada {
	r := &respostaDasContasDaEntrada{}
	for _, s := range situacoes {
		switch s {
		case financeiroapi.ContaPendente:
			r.Pendentes++
		case financeiroapi.ContaPaga:
			r.Pagas++
		}
	}
	return r
}

type respostaDoCancelamentoDaEntrada struct {
	Entrada              respostaDaEntrada `json:"entrada"`
	MovimentosCancelados int               `json:"movimentosCancelados"`
	ContasCanceladas     int               `json:"contasCanceladas"`
}

// cancelamentoDaEntrada é o que falta cancelar da entrada, lido agora.
type cancelamentoDaEntrada struct {
	entrada Entrada
	vivos   []Movimento
	contas  financeiroapi.CancelamentoDaEntrada
}

// conferir diz se dá para cancelar: nenhuma conta paga e algo que ainda valha.
func (c cancelamentoDaEntrada) conferir() error {
	if c.contas.Pagas > 0 {
		return regra("ENTRADA_COM_CONTA_PAGA", "Esta nota tem conta já paga no Financeiro, então a entrada não pode ser "+
			"cancelada inteira. Cancele os materiais um a um e acerte as contas no Financeiro.")
	}
	if len(c.vivos) == 0 && c.contas.Pendentes == 0 {
		return conflito("ENTRADA_JA_CANCELADA", "Esta entrada já foi cancelada.")
	}
	return nil
}

// numaTransacao diz se as contas cabem na mesma transação do estoque.
func (c cancelamentoDaEntrada) numaTransacao(doEstoque int) bool {
	return doEstoque+len(c.contas.Itens) <= itensPorTransacao
}

func (m *Modulo) lerCancelamento(ctx context.Context, e tenant.EmpresaID, id string) (cancelamentoDaEntrada, error) {
	var c cancelamentoDaEntrada
	var err error
	if c.entrada, err = m.entradaExistente(ctx, e, id); err != nil {
		return c, err
	}
	for _, it := range c.entrada.Itens {
		var mv Movimento
		ok, err := m.obter(ctx, e, skMovimento(it.MovimentoID), &mv)
		if err != nil {
			return c, err
		}
		if ok && !mv.cancelado() {
			c.vivos = append(c.vivos, mv)
		}
	}
	if len(c.entrada.ContaIDs) > 0 {
		fin, ok := m.financeiro.(financeiroapi.CancelamentoDoEstoque)
		if !ok {
			return c, regra("FINANCEIRO_INDISPONIVEL", "Esta nota gerou conta a pagar: cancelar a entrada inteira exige o módulo Financeiro.")
		}
		if c.contas, err = fin.PrepararCancelamentoDaEntrada(ctx, e, id); err != nil {
			return c, err
		}
	}
	return c, c.conferir()
}

// cancelarEntrada: POST /estoque/entradas/{id}/cancelar. Ver o começo do arquivo.
func (m *Modulo) cancelarEntrada(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	for range 5 {
		c, err := m.lerCancelamento(ctx, e, id)
		if err != nil {
			return err
		}
		mudou, err := m.gravarCancelamento(ctx, e, &c)
		if err != nil {
			return err
		}
		if mudou {
			continue
		}
		resp := respostaDoCancelamentoDaEntrada{MovimentosCancelados: len(c.vivos), ContasCanceladas: c.contas.Pendentes}
		if resp.Entrada, err = m.responderEntrada(ctx, e, c.entrada); err != nil {
			return err
		}
		return web.JSON(w, http.StatusOK, resp)
	}
	return erros.VersaoDesatualizada
}

// gravarCancelamento grava o cancelamento lido; verdadeiro = algo mudou no meio (um movimento cancelado, uma conta
// paga ou editada): nada foi gravado, é ler de novo.
func (m *Modulo) gravarCancelamento(ctx context.Context, e tenant.EmpresaID, c *cancelamentoDaEntrada) (bool, error) {
	agora := m.agora().UnixMilli()
	t := m.novaTransacao()
	p := posicoes{saldos: map[int]mudancaDoSaldo{}}
	doSaldo := map[int]Movimento{}
	for _, mv := range c.vivos {
		t.atualizar(m.chave(e, skMovimento(mv.ID)), "SET canceladoEm = :c", existe+" AND attribute_not_exists(canceladoEm)",
			map[string]types.AttributeValue{":c": n(agora)})
		doSaldo[t.proximo()] = mv
		m.porSaldo(t, e, mv.MaterialID, mudancaDoSaldo{local: mv.LocalDestinoID, quantidade: Quantidade(mv.Quantidade),
			retirar: true}, &p)
	}
	if c.entrada.CanceladoEm == 0 {
		c.entrada.CanceladoEm = agora
	}
	t.atualizar(m.chave(e, skEntrada(c.entrada.ID)), "SET canceladoEm = :c", existe,
		map[string]types.AttributeValue{":c": n(c.entrada.CanceladoEm)})
	juntas := c.numaTransacao(t.proximo())
	if juntas {
		t.itens = append(t.itens, c.contas.Itens...)
	}
	if err := m.executar(ctx, t); err != nil {
		rec := recusados(err)
		if len(rec) == 0 {
			return false, err
		}
		for i := range t.itens {
			mv, ok := doSaldo[i]
			if !rec[i] {
				continue
			}
			if !ok {
				return true, nil
			}
			return m.semSaldoParaCancelar(ctx, e, mv)
		}
		return false, err
	}
	if !juntas {
		if _, err := m.financeiro.CancelarContasDaEntrada(ctx, e, c.entrada.ID); err != nil {
			return false, err
		}
	}
	return false, nil
}

// semSaldoParaCancelar explica a recusa do saldo; verdadeiro = agora há saldo, tente de novo.
func (m *Modulo) semSaldoParaCancelar(ctx context.Context, e tenant.EmpresaID, mv Movimento) (bool, error) {
	saldo, _, err := m.saldoNoLocal(ctx, e, mv.MaterialID, mv.LocalDestinoID)
	if err != nil || saldo >= Quantidade(mv.Quantidade) {
		return err == nil, err
	}
	mat, err := m.materialExistente(ctx, e, mv.MaterialID)
	if err != nil {
		return false, err
	}
	l, err := m.localExistente(ctx, e, mv.LocalDestinoID)
	if err != nil {
		return false, err
	}
	return false, erroSaldoInsuficiente(mat.Nome, l.Nome, saldo, Quantidade(mv.Quantidade))
}
