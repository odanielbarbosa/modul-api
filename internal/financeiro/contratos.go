package financeiro

import (
	"context"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// A porta internal/financeiro/api (o GestaoFinanceiraApiImpl do Java): o que os Contratos usa do
// financeiro. As contas de um contrato ficam listadas no item CONTRATOCONTA#<contrato> (os ids, em ordem de
// conta), gravado na mesma transação que as contas; cada conta guarda o contratoId.

var _ api.Financeiro = (*Modulo)(nil)

func skDoContrato(contrato string) string { return "CONTRATOCONTA#" + contrato }

// contasDoContrato guarda os ids das contas lançadas a partir de um contrato.
type contasDoContrato struct {
	IDs []string `dynamodbav:"ids"`
}

// NomeDoCentroDeCusto é o nome atual do centro de custo da empresa; falso = não existe.
func (m *Modulo) NomeDoCentroDeCusto(ctx context.Context, e tenant.EmpresaID, centroDeCustoID string) (string, bool, error) {
	o, ok, err := m.centroDeCusto(ctx, e, centroDeCustoID)
	return o.Nome, ok, err
}

// LancarParcelasDoContrato lança as parcelas como contas PENDENTES: com mais de uma, um parcelamento ("descrição
// (k/N)", cancelável de uma vez); a parte vira o fornecedor ou cliente (achado pelo nome ou cadastrado agora); a
// categoria pelo catálogo; o centro de custo do contrato.
func (m *Modulo) LancarParcelasDoContrato(ctx context.Context, e tenant.EmpresaID, p api.ParcelasDoContrato) (api.ContasDoContrato, error) {
	if len(p.Parcelas) == 0 {
		return m.ContasDoContrato(ctx, e, p.ContratoID)
	}
	contrato := p.ContratoID
	if _, err := m.lancarParcelas(ctx, e, p, skDoContrato(contrato), func(l *Conta) { l.ContratoID = contrato }); err != nil {
		return api.ContasDoContrato{}, err
	}
	return m.ContasDoContrato(ctx, e, p.ContratoID)
}

// lancarParcelas grava as parcelas como contas PENDENTES e põe os ids delas na lista do item skLista (na mesma
// transação); marcar põe em cada conta a referência de quem a gerou (contrato, entrada do estoque). Devolve os ids.
func (m *Modulo) lancarParcelas(ctx context.Context, e tenant.EmpresaID, p api.ParcelasDoContrato, skLista string,
	marcar func(*Conta)) ([]string, error) {
	tipo := Despesa
	if p.Receita {
		tipo = Receita
	}
	c, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, tipo)
	if err != nil {
		return nil, err
	}
	var base Conta
	if err := m.vincular(ctx, e, &base, p.CentroDeCustoID, ""); err != nil {
		return nil, err
	}
	if base.FornecedorOuClienteID, base.FornecedorOuClienteNome, err = m.fornecedorOuClienteDaParte(ctx, e, p, tipo); err != nil {
		return nil, err
	}
	total := len(p.Parcelas)
	parc := Parcelamento{}
	if total > 1 {
		parc.ID = uuid.NewString()
	}
	agora := m.agora().UnixMilli()
	descricao := strings.TrimSpace(p.Descricao)
	contas := make([]Conta, total)
	for i, pp := range p.Parcelas {
		l := base
		l.ID, l.Tipo, l.Valor, l.Descricao = uuid.NewString(), tipo, Dinheiro(pp.Centavos), descricao
		l.CategoriaID, l.Categoria, l.Situacao = c.ID, c.Nome, Pendente
		l.DataVencimento, l.CriadoEm = pp.Vencimento, agora
		marcar(&l)
		if parc.ID != "" {
			l.Descricao = descricao + " (" + strconv.Itoa(i+1) + "/" + strconv.Itoa(total) + ")"
			l.ParcelamentoID, l.Parcela, l.Parcelas = parc.ID, i+1, total
			parc.IDs = append(parc.IDs, l.ID)
		}
		contas[i] = l
	}
	for de := 0; de < total; de += parcelasPorTransacao {
		bloco := contas[de:min(de+parcelasPorTransacao, total)]
		primeiro := de == 0
		err := m.gravarNovos(ctx, e, bloco, func(t *transacao) error {
			if primeiro && parc.ID != "" {
				item, err := m.item(e, skParcelamento(parc.ID), parc, nil)
				if err != nil {
					return err
				}
				t.gravar(item, "", nil)
			}
			ids := make([]types.AttributeValue, 0, len(bloco))
			for _, l := range bloco {
				ids = append(ids, s(l.ID))
			}
			t.atualizar(m.chave(e, skLista), "SET ids = list_append(if_not_exists(ids, :vazia), :novos)",
				"", nil, map[string]types.AttributeValue{
					":vazia": &types.AttributeValueMemberL{Value: []types.AttributeValue{}},
					":novos": &types.AttributeValueMemberL{Value: ids},
				})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	ids := make([]string, len(contas))
	for i, l := range contas {
		ids[i] = l.ID
	}
	return ids, nil
}

// fornecedorOuClienteDaParte é o fornecedor ou cliente com o nome da parte (sem diferenciar maiúsculas) ou um
// cadastrado agora (CLIENTE na receita, FORNECEDOR na despesa; o documento só se for um CPF ou CNPJ válido).
func (m *Modulo) fornecedorOuClienteDaParte(ctx context.Context, e tenant.EmpresaID, p api.ParcelasDoContrato, tipo string) (string, string, error) {
	nome := strings.TrimSpace(p.ParteNome)
	if nome == "" {
		return "", "", nil
	}
	for range 3 {
		if id, ok, err := m.fornecedorOuClientePorNome(ctx, e, nome); err != nil || ok {
			if err != nil {
				return "", "", err
			}
			c, achou, err := m.fornecedorOuCliente(ctx, e, id)
			if err != nil || achou {
				return c.ID, c.Nome, err
			}
		}
		pedido := pedidoDeFornecedorOuCliente{Nome: nome, Tipo: Fornecedor}
		if tipo == Receita {
			pedido.Tipo = Cliente
		}
		if d := somenteDigitos(p.ParteDocumento); cpfValido(d) || cnpjValido(d) {
			pedido.Documento = &d
		}
		c := FornecedorOuCliente{ID: uuid.NewString(), Ativa: true, CriadoEm: m.agora().UnixMilli()}
		if err := pedido.dados(&c); err != nil {
			return "", "", err
		}
		item, err := m.item(e, skFornecedorOuCliente(c.ID), c, nil)
		if err != nil {
			return "", "", err
		}
		unico, err := m.item(e, skNomeDoFornecedorOuCliente(c.Nome), nomeUnico{ID: c.ID}, nil)
		if err != nil {
			return "", "", err
		}
		t := m.novaTransacao()
		t.gravar(item, naoExiste, nil)
		t.gravar(unico, naoExiste, nil)
		if err := m.auditar(ctx, t, e, entFornecedorOuCliente, c.ID, nil, camposDoFornecedorOuCliente(c)); err != nil {
			return "", "", err
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) {
			continue // outro cadastrou o nome agora: acha na volta
		}
		return c.ID, c.Nome, err
	}
	return "", "", erroFornecedorOuClienteJaExiste(nome)
}

// contasLancadas lê as contas do contrato (todas as situações), em lote.
func (m *Modulo) contasLancadas(ctx context.Context, e tenant.EmpresaID, contrato string) ([]Conta, error) {
	return m.contasDaLista(ctx, e, skDoContrato(contrato))
}

// contasDaLista lê as contas cujos ids estão no item skLista (CONTRATOCONTA#, ENTRADACONTA#), em lote.
func (m *Modulo) contasDaLista(ctx context.Context, e tenant.EmpresaID, skLista string) ([]Conta, error) {
	var lista contasDoContrato
	ok, err := m.obter(ctx, e, skLista, &lista)
	if err != nil || !ok || len(lista.IDs) == 0 {
		return nil, err
	}
	chaves := make([]map[string]types.AttributeValue, 0, len(lista.IDs))
	for _, id := range lista.IDs {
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
	return contas, attributevalue.UnmarshalListOfMaps(itens, &contas)
}

// lerEmLote lê os itens pelas chaves (BatchGetItem de até 100, leitura consistente); os que não existem não vêm.
func (m *Modulo) lerEmLote(ctx context.Context, chaves []map[string]types.AttributeValue) ([]map[string]types.AttributeValue, error) {
	var itens []map[string]types.AttributeValue
	for de := 0; de < len(chaves); de += 100 {
		pedido := map[string]types.KeysAndAttributes{m.tabela: {
			Keys: chaves[de:min(de+100, len(chaves))], ConsistentRead: aws.Bool(true),
		}}
		for len(pedido) > 0 {
			out, err := m.c.API.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: pedido})
			if err != nil {
				return nil, err
			}
			itens = append(itens, out.Responses[m.tabela]...)
			pedido = out.UnprocessedKeys
		}
	}
	return itens, nil
}

// ContasDoContrato é o resumo das contas do contrato, sem as canceladas.
func (m *Modulo) ContasDoContrato(ctx context.Context, e tenant.EmpresaID, contrato string) (api.ContasDoContrato, error) {
	contas, err := m.contasLancadas(ctx, e, contrato)
	if err != nil {
		return api.ContasDoContrato{}, err
	}
	var r api.ContasDoContrato
	for _, c := range contas {
		switch c.Situacao {
		case Cancelado:
			continue
		case Pago:
			r.Pagas++
			r.ValorPago += int64(c.liquido())
		default:
			r.Pendentes++
			r.ValorPendente += int64(c.liquido())
			if r.ProximoVencimento == "" || c.DataVencimento < r.ProximoVencimento {
				r.ProximoVencimento = c.DataVencimento
			}
		}
		r.Quantidade++
	}
	return r, nil
}

// CancelarContasDoContratoDepoisDe cancela as contas PENDENTES do contrato que vencem depois da data.
func (m *Modulo) CancelarContasDoContratoDepoisDe(ctx context.Context, e tenant.EmpresaID, contrato, data string) (int, error) {
	contas, err := m.contasLancadas(ctx, e, contrato)
	if err != nil {
		return 0, err
	}
	canceladas := 0
	for _, c := range contas {
		if c.Situacao != Pendente || c.DataVencimento <= data {
			continue
		}
		cancelou := false
		_, err := m.alterarConta(ctx, e, c.ID, func(atual Conta) (Conta, bool, error) {
			if atual.Situacao != Pendente || atual.DataVencimento <= data {
				return atual, false, nil
			}
			novo, gravar, err := cancelar(atual)
			cancelou = gravar
			return novo, gravar, err
		})
		if err != nil {
			return canceladas, err
		}
		if cancelou {
			canceladas++
		}
	}
	return canceladas, nil
}
