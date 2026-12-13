package financeiro

import (
	"context"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Contador "A conciliar" (GET /extrato/a-conciliar), para a faixa do Início: quantas linhas do extrato estão
// pendentes em todos os caixas e bancos. Fica num item CONTADOR#EXTRATO (atributo `pendentes`), somado na mesma
// transação de cada mudança: +1 na linha importada, -1 quando sai de pendente (conciliar, lançar, ignorar), +1 no
// desfazer, e menos as pendentes do caixa ou banco excluído. O item só passa a valer depois de uma recontagem
// (`recontado`): na primeira leitura (dados de antes do contador), conta as linhas e grava, com condição de que
// nada tenha mudado no meio.

const skContadorDoExtrato = "CONTADOR#EXTRATO"

type contadorDoExtrato struct {
	Pendentes int64 `dynamodbav:"pendentes"`
	Recontado bool  `dynamodbav:"recontado"`
}

// somarPendentes põe na transação o ajuste do contador.
func (m *Modulo) somarPendentes(t *transacao, e tenant.EmpresaID, delta int64) {
	if delta == 0 {
		return
	}
	t.atualizar(m.chave(e, skContadorDoExtrato), "ADD pendentes :d", "", nil,
		map[string]types.AttributeValue{":d": n(delta)})
}

type respostaDoAConciliar struct {
	Total int64 `json:"total"`
}

func (m *Modulo) aConciliar(w http.ResponseWriter, r *http.Request) error {
	total, err := m.pendentesDoExtrato(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDoAConciliar{Total: total})
}

func (m *Modulo) pendentesDoExtrato(ctx context.Context, e tenant.EmpresaID) (int64, error) {
	var c contadorDoExtrato
	existe, err := m.obter(ctx, e, skContadorDoExtrato, &c)
	if err != nil || (existe && c.Recontado) {
		return max(c.Pendentes, 0), err
	}
	itens, err := m.doTipo(ctx, e, "EXTRATO#")
	if err != nil {
		return 0, err
	}
	var total int64
	for _, item := range itens {
		if v, ok := item["situacao"].(*types.AttributeValueMemberS); ok && v.Value == LinhaPendente {
			total++
		}
	}
	// grava a recontagem se o contador não mudou desde a leitura (senão, fica para a próxima)
	cond := "attribute_not_exists(PK)"
	valores := map[string]types.AttributeValue{":total": n(total), ":sim": &types.AttributeValueMemberBOOL{Value: true}}
	if existe {
		cond = "pendentes = :lido"
		valores[":lido"] = n(c.Pendentes)
	}
	t := m.novaTransacao()
	t.atualizar(m.chave(e, skContadorDoExtrato), "SET pendentes = :total, recontado = :sim", cond, nil, valores)
	if err := m.executar(ctx, t); err != nil && !dynamo.CondicaoFalhou(err) {
		return 0, err
	}
	return total, nil
}
