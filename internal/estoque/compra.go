package estoque

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	estoqueapi "github.com/odanielbarbosa/modul-api/internal/estoque/api"
)

var _ estoqueapi.EntradasDeCompra = (*Modulo)(nil)

// EstoqueLiberado diz se a empresa tem a licença do Estoque (a porta das Compras).
func (m *Modulo) EstoqueLiberado(ctx context.Context, e tenant.EmpresaID) (bool, error) {
	return m.licencas.Vigente(ctx, e, Codigo)
}

// RegistrarEntradaDeCompra grava a entrada com nota de um pedido de compra recebido, pelo mesmo caminho do
// POST /estoque/entradas. O ID é o do pedido: se a entrada já existe, devolve a gravada (repetir não duplica).
func (m *Modulo) RegistrarEntradaDeCompra(ctx context.Context, e tenant.EmpresaID, d estoqueapi.EntradaDeCompra) (estoqueapi.EntradaRegistrada, error) {
	var ja Entrada
	ok, err := m.obter(ctx, e, skEntrada(d.ID), &ja)
	if err != nil {
		return estoqueapi.EntradaRegistrada{}, err
	}
	if ok {
		return estoqueapi.EntradaRegistrada{ID: ja.ID, ContaIDs: ja.ContaIDs, ValorTotal: ja.ValorTotal}, nil
	}
	corpo, err := corpoDaCompra(d)
	if err != nil {
		return estoqueapi.EntradaRegistrada{}, err
	}
	p, err := m.gravarEntradaComNota(ctx, e, d.ID, corpo)
	if err != nil {
		return estoqueapi.EntradaRegistrada{}, err
	}
	return estoqueapi.EntradaRegistrada{ID: p.entrada.ID, ContaIDs: p.entrada.ContaIDs, ValorTotal: p.entrada.ValorTotal}, nil
}

// corpoDaCompra monta o corpo do POST /estoque/entradas (pelo JSON, para valer a mesma validação).
func corpoDaCompra(d estoqueapi.EntradaDeCompra) (corpoDaEntradaComNota, error) {
	type item struct {
		MaterialID    string      `json:"materialId"`
		Quantidade    json.Number `json:"quantidade"`
		CustoUnitario json.Number `json:"custoUnitario"`
	}
	type parcela struct {
		Vencimento string      `json:"vencimento"`
		Valor      json.Number `json:"valor"`
	}
	type conta struct {
		CentroDeCustoID *string   `json:"centroDeCustoId,omitempty"`
		Categoria       string    `json:"categoria,omitempty"`
		Parcelas        []parcela `json:"parcelas"`
	}
	type corpo struct {
		LocalID             string      `json:"localId"`
		Data                string      `json:"data,omitempty"`
		NumeroNota          string      `json:"numeroNota,omitempty"`
		FornecedorNome      string      `json:"fornecedorNome,omitempty"`
		FornecedorDocumento string      `json:"fornecedorDocumento,omitempty"`
		Frete               json.Number `json:"frete"`
		Desconto            json.Number `json:"desconto"`
		Observacao          string      `json:"observacao,omitempty"`
		Itens               []item      `json:"itens"`
		Conta               *conta      `json:"conta,omitempty"`
	}
	c := corpo{LocalID: d.LocalID, Data: d.Data, NumeroNota: d.NumeroNota, FornecedorNome: d.FornecedorNome,
		FornecedorDocumento: d.FornecedorDocumento, Frete: numero(d.Frete, 2), Desconto: numero(d.Desconto, 2),
		Observacao: d.Observacao}
	for _, it := range d.Itens {
		c.Itens = append(c.Itens, item{MaterialID: it.MaterialID, Quantidade: numero(it.Quantidade, 3),
			CustoUnitario: numero(it.CustoUnitario, 2)})
	}
	if d.Conta != nil {
		ct := &conta{Categoria: d.Conta.Categoria}
		if d.Conta.CentroDeCustoID != "" {
			ct.CentroDeCustoID = &d.Conta.CentroDeCustoID
		}
		for _, p := range d.Conta.Parcelas {
			ct.Parcelas = append(ct.Parcelas, parcela{Vencimento: p.Vencimento, Valor: numero(p.Valor, 2)})
		}
		c.Conta = ct
	}
	b, err := json.Marshal(c)
	if err != nil {
		return corpoDaEntradaComNota{}, err
	}
	var out corpoDaEntradaComNota
	return out, json.Unmarshal(b, &out)
}

// numero escreve o inteiro escalado (centavos com 2 casas, milésimos com 3) como número JSON.
func numero(v int64, casas int) json.Number {
	sinal := ""
	if v < 0 {
		sinal, v = "-", -v
	}
	p := int64(1)
	for range casas {
		p *= 10
	}
	frac := strconv.FormatInt(v%p, 10)
	for len(frac) < casas {
		frac = "0" + frac
	}
	return json.Number(sinal + strconv.FormatInt(v/p, 10) + "." + frac)
}
