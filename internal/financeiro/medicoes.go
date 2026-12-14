package financeiro

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// A porta internal/financeiro/api.ContasDasMedicoes: a medição aprovada nos Contratos vira UMA conta, com id fixo
// (UUID v5 da medição), listada nas contas do contrato (CONTRATOCONTA#) como as parcelas lançadas.

var _ api.ContasDasMedicoes = (*Modulo)(nil)

var espacoDaMedicao = uuid.MustParse("3b8f6c1e-2d4a-4e7b-9f10-5a6c7d8e9f01")

// idDaContaDaMedicao é o id da conta de uma medição (o mesmo a cada chamada).
func idDaContaDaMedicao(medicao string) string {
	return uuid.NewSHA1(espacoDaMedicao, []byte(medicao)).String()
}

// LancarContaDaMedicao lança a conta PENDENTE da medição; se ela já existe, só devolve o id.
func (m *Modulo) LancarContaDaMedicao(ctx context.Context, e tenant.EmpresaID, p api.ContaDaMedicao) (string, error) {
	id := idDaContaDaMedicao(p.MedicaoID)
	existe := func() (bool, error) {
		var pt ponteiro
		return m.obter(ctx, e, skPonteiro(id), &pt)
	}
	if ok, err := existe(); err != nil || ok {
		return id, err
	}
	contrato := p.ContratoID
	_, err := m.lancarParcelas(ctx, e, api.ParcelasDoContrato{
		ContratoID: contrato, Receita: p.Receita, Descricao: p.Descricao, Categoria: p.Categoria,
		CentroDeCustoID: p.CentroDeCustoID, ParteNome: p.ParteNome, ParteDocumento: p.ParteDocumento,
		Parcelas: []api.Parcela{{Vencimento: p.Vencimento, Centavos: p.Centavos}},
	}, skDoContrato(contrato), func(l *Conta) { l.ID, l.ContratoID = id, contrato })
	if dynamo.CondicaoFalhou(err) {
		// outra chamada gravou a mesma conta no meio
		if ok, errExiste := existe(); errExiste == nil && ok {
			return id, nil
		}
	}
	return id, err
}

// CancelarContaDaMedicao cancela a conta PENDENTE; paga não muda (paga = true).
func (m *Modulo) CancelarContaDaMedicao(ctx context.Context, e tenant.EmpresaID, contaID string) (bool, error) {
	c, ok, err := m.conta(ctx, e, contaID)
	if err != nil || !ok {
		return false, err
	}
	if c.Situacao == Pago {
		return true, nil
	}
	paga := false
	_, err = m.alterarConta(ctx, e, contaID, func(atual Conta) (Conta, bool, error) {
		switch atual.Situacao {
		case Pago:
			paga = true
			return atual, false, nil
		case Cancelado:
			return atual, false, nil
		}
		return cancelar(atual)
	})
	return paga, err
}

// SituacoesDasContas lê as contas pelos ponteiros, em lote.
func (m *Modulo) SituacoesDasContas(ctx context.Context, e tenant.EmpresaID, ids []string) (map[string]string, error) {
	r := map[string]string{}
	if len(ids) == 0 {
		return r, nil
	}
	chaves := make([]map[string]types.AttributeValue, 0, len(ids))
	for _, id := range ids {
		chaves = append(chaves, m.chave(e, skPonteiro(id)))
	}
	ponteiros, err := m.lerEmLote(ctx, chaves)
	if err != nil {
		return nil, err
	}
	chaves = chaves[:0]
	for _, item := range ponteiros {
		var p ponteiro
		if err := attributevalue.UnmarshalMap(item, &p); err != nil {
			return nil, err
		}
		chaves = append(chaves, m.chave(e, p.Onde))
	}
	itens, err := m.lerEmLote(ctx, chaves)
	if err != nil {
		return nil, err
	}
	var contas []Conta
	if err := attributevalue.UnmarshalListOfMaps(itens, &contas); err != nil {
		return nil, err
	}
	for _, c := range contas {
		r[c.ID] = c.Situacao
	}
	return r, nil
}
