package compras

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Situações da cotação: Aberta (recebendo os preços) → Fechada (virou pedido) ou Cancelada.
const (
	CotacaoAberta    = "ABERTA"
	CotacaoFechada   = "FECHADA"
	CotacaoCancelada = "CANCELADA"
)

var situacoesDaCotacao = []string{CotacaoAberta, CotacaoFechada, CotacaoCancelada}

const (
	maximoDoTitulo      = 200
	maximoDeItensNaCot  = 50
	maximoDePropostas   = 6
	maximoDoPrazoEmDias = 365
)

// ItemDaCotacao é o que se quer comprar (sem preço: o preço é de cada fornecedor).
type ItemDaCotacao struct {
	MaterialID string `dynamodbav:"materialId,omitempty"`
	Descricao  string `dynamodbav:"descricao"`
	Unidade    string `dynamodbav:"unidade"`
	// Quantidade em milésimos.
	Quantidade int64 `dynamodbav:"quantidade"`
}

// Proposta é o que um fornecedor respondeu: o preço unitário de cada item (nil = não cotou), o frete e o prazo.
type Proposta struct {
	ID         string     `dynamodbav:"id"`
	Fornecedor Fornecedor `dynamodbav:"fornecedor"`
	// Precos em centavos, um por item da cotação, na mesma ordem.
	Precos             []*int64 `dynamodbav:"precos"`
	Frete              int64    `dynamodbav:"frete"`
	PrazoDeEntregaDias *int64   `dynamodbav:"prazoDeEntregaDias,omitempty"`
	Condicoes          string   `dynamodbav:"condicoes,omitempty"`
	Observacao         string   `dynamodbav:"observacao,omitempty"`
}

// Cotacao é o item gravado.
type Cotacao struct {
	ID        string          `dynamodbav:"id"`
	Numero    int64           `dynamodbav:"numero"`
	Titulo    string          `dynamodbav:"titulo"`
	Itens     []ItemDaCotacao `dynamodbav:"itens"`
	Propostas []Proposta      `dynamodbav:"propostas"`
	Situacao  string          `dynamodbav:"situacao"`
	// PrazoParaResposta (AAAA-MM-DD): até quando os fornecedores mandam o preço (vazio = sem prazo).
	PrazoParaResposta string `dynamodbav:"prazoParaResposta,omitempty"`
	Observacoes       string `dynamodbav:"observacoes,omitempty"`
	CentroDeCustoID   string `dynamodbav:"centroDeCustoId,omitempty"`
	LocalID           string `dynamodbav:"localId,omitempty"`
	PedidoID          string `dynamodbav:"pedidoId,omitempty"`
	PedidoNumero      int64  `dynamodbav:"pedidoNumero,omitempty"`
	VencedoraID       string `dynamodbav:"vencedoraId,omitempty"`
	MotivoCancelar    string `dynamodbav:"motivoCancelar,omitempty"`
	Data              string `dynamodbav:"data"`
	CriadoEm          int64  `dynamodbav:"criadoEm"`
	AtualizadoEm      int64  `dynamodbav:"atualizadoEm"`
	Versao            int64  `dynamodbav:"versao"`
}

func skCotacao(id string) string { return prefixoCotacao + id }

// totalDaProposta soma os itens cotados (quantidade × preço) e o frete; completa = cotou todos os itens.
func (c Cotacao) totalDaProposta(p Proposta) (total int64, completa bool) {
	completa = true
	for i, it := range c.Itens {
		if i >= len(p.Precos) || p.Precos[i] == nil {
			completa = false
			continue
		}
		total += totalDoItem(it.Quantidade, *p.Precos[i])
	}
	return total + p.Frete, completa
}

// ---------------------------------------------------------------------------------------------------------------
// Corpo

type corpoDoItemDaCotacao struct {
	MaterialID string  `json:"materialId"`
	Descricao  string  `json:"descricao"`
	Unidade    string  `json:"unidade"`
	Quantidade decimal `json:"quantidade"`
}

type corpoDaProposta struct {
	// ID da proposta já gravada (vazio = nova).
	ID                 string            `json:"id"`
	Fornecedor         corpoDoFornecedor `json:"fornecedor"`
	Precos             []decimal         `json:"precos"`
	Frete              decimal           `json:"frete"`
	PrazoDeEntregaDias *int64            `json:"prazoDeEntregaDias"`
	Condicoes          string            `json:"condicoes"`
	Observacao         string            `json:"observacao"`
}

type corpoDaCotacao struct {
	Titulo            string                 `json:"titulo"`
	Itens             []corpoDoItemDaCotacao `json:"itens"`
	Propostas         []corpoDaProposta      `json:"propostas"`
	PrazoParaResposta string                 `json:"prazoParaResposta"`
	Observacoes       string                 `json:"observacoes"`
	CentroDeCustoID   string                 `json:"centroDeCustoId"`
	LocalID           string                 `json:"localId"`
	Versao            *int64                 `json:"versao"`
}

// aplicar confere o corpo e põe tudo na cotação (as propostas antigas guardam o id; as novas ganham um).
func (c corpoDaCotacao) aplicar(cot *Cotacao) error {
	var err error
	if cot.Titulo, err = textoLimitado("titulo", c.Titulo, maximoDoTitulo, true, "o que está sendo cotado"); err != nil {
		return err
	}
	if len(c.Itens) == 0 {
		return campoInvalido("itens", "Inclua ao menos um item.")
	}
	if len(c.Itens) > maximoDeItensNaCot {
		return campoInvalido("itens", "Use no máximo "+strconv.Itoa(maximoDeItensNaCot)+" itens.")
	}
	cot.Itens = make([]ItemDaCotacao, 0, len(c.Itens))
	for i, ci := range c.Itens {
		campo := "itens[" + strconv.Itoa(i) + "]."
		var it ItemDaCotacao
		if it.MaterialID, err = idOpcional(campo+"materialId", ci.MaterialID); err != nil {
			return err
		}
		if it.Descricao, err = textoLimitado(campo+"descricao", ci.Descricao, maximoDaDescricao, true, "a descrição"); err != nil {
			return err
		}
		q, ok := ci.Quantidade.escalado(3)
		if !ci.Quantidade.presente || !ok || q <= 0 || q > maximaQuantidade {
			return campoInvalido(campo+"quantidade", "Informe uma quantidade maior que zero (até 3 casas e até 100.000).")
		}
		if it.Unidade, err = textoLimitado(campo+"unidade", ci.Unidade, maximoDaUnidade, false, ""); err != nil {
			return err
		}
		if it.Unidade == "" {
			it.Unidade = "un"
		}
		it.Quantidade = q
		cot.Itens = append(cot.Itens, it)
	}
	if len(c.Propostas) > maximoDePropostas {
		return campoInvalido("propostas", "Cote com no máximo "+strconv.Itoa(maximoDePropostas)+" fornecedores.")
	}
	antigas := map[string]bool{}
	for _, p := range cot.Propostas {
		antigas[p.ID] = true
	}
	cot.Propostas = make([]Proposta, 0, len(c.Propostas))
	nomes := map[string]bool{}
	for i, cp := range c.Propostas {
		campo := "propostas[" + strconv.Itoa(i) + "]."
		p := Proposta{ID: strings.TrimSpace(cp.ID)}
		if !antigas[p.ID] {
			p.ID = uuid.NewString()
		}
		if p.Fornecedor, err = cp.Fornecedor.fornecedor(campo + "fornecedor."); err != nil {
			return err
		}
		chave := semAcento(p.Fornecedor.Nome)
		if nomes[chave] {
			return campoInvalido(campo+"fornecedor.nome", "Este fornecedor já está na cotação.")
		}
		nomes[chave] = true
		if len(cp.Precos) > len(cot.Itens) {
			return campoInvalido(campo+"precos", "Há mais preços do que itens.")
		}
		p.Precos = make([]*int64, len(cot.Itens))
		for j, d := range cp.Precos {
			if !d.presente {
				continue
			}
			v, ok := d.escalado(2)
			if !ok || v < 0 || v > maximoUnitario {
				return campoInvalido(campo+"precos["+strconv.Itoa(j)+"]", "Preço inválido.")
			}
			p.Precos[j] = &v
		}
		if p.Frete, err = dinheiroOpcional(campo+"frete", cp.Frete); err != nil {
			return err
		}
		if cp.PrazoDeEntregaDias != nil {
			if *cp.PrazoDeEntregaDias < 0 || *cp.PrazoDeEntregaDias > maximoDoPrazoEmDias {
				return campoInvalido(campo+"prazoDeEntregaDias", "Use de 0 a "+strconv.Itoa(maximoDoPrazoEmDias)+" dias.")
			}
			prazo := *cp.PrazoDeEntregaDias
			p.PrazoDeEntregaDias = &prazo
		}
		if p.Condicoes, err = textoLimitado(campo+"condicoes", cp.Condicoes, maximoDoTexto, false, ""); err != nil {
			return err
		}
		if p.Observacao, err = textoLimitado(campo+"observacao", cp.Observacao, maximoDoTexto, false, ""); err != nil {
			return err
		}
		cot.Propostas = append(cot.Propostas, p)
	}
	cot.PrazoParaResposta = strings.TrimSpace(c.PrazoParaResposta)
	if cot.PrazoParaResposta != "" && !dataValida(cot.PrazoParaResposta) {
		return campoInvalido("prazoParaResposta", "Data inválida.")
	}
	if cot.Observacoes, err = textoLimitado("observacoes", c.Observacoes, maximoDoTexto, false, ""); err != nil {
		return err
	}
	if cot.CentroDeCustoID, err = idOpcional("centroDeCustoId", c.CentroDeCustoID); err != nil {
		return err
	}
	if cot.LocalID, err = idOpcional("localId", c.LocalID); err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Leitura e gravação

func (m *Modulo) cotacao(ctx context.Context, e tenant.EmpresaID, id string) (Cotacao, error) {
	var c Cotacao
	ok, err := m.obter(ctx, e, skCotacao(id), &c)
	if err != nil {
		return Cotacao{}, err
	}
	if !ok {
		return Cotacao{}, cotacaoNaoEncontrada()
	}
	return c, nil
}

func (m *Modulo) cotacoes(ctx context.Context, e tenant.EmpresaID) ([]Cotacao, error) {
	itens, err := m.doTipo(ctx, e, prefixoCotacao)
	if err != nil {
		return nil, err
	}
	lista := make([]Cotacao, 0, len(itens))
	for _, item := range itens {
		var c Cotacao
		if err := attributevalue.UnmarshalMap(item, &c); err != nil {
			return nil, err
		}
		lista = append(lista, c)
	}
	return lista, nil
}

func (m *Modulo) gravarNovaCotacao(ctx context.Context, e tenant.EmpresaID, c *Cotacao) error {
	for tentativa := 1; ; tentativa++ {
		numero, seq, err := m.proximoNumero(ctx, e, skSeqDaCotacao)
		if err != nil {
			return err
		}
		c.Numero = numero
		item, err := m.item(e, skCotacao(c.ID), c)
		if err != nil {
			return err
		}
		_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{seq,
			{Put: &types.Put{TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String(naoExiste)}}}})
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			continue
		}
		return err
	}
}

// putDaCotacao é a gravação da cotação com o controle otimista (sobe a versão).
func (m *Modulo) putDaCotacao(e tenant.EmpresaID, c *Cotacao) (types.TransactWriteItem, error) {
	lida := c.Versao
	c.Versao = lida + 1
	c.AtualizadoEm = m.agora().UnixMilli()
	item, err := m.item(e, skCotacao(c.ID), c)
	if err != nil {
		return types.TransactWriteItem{}, err
	}
	cond, valores := versaoIgual(lida)
	return types.TransactWriteItem{Put: &types.Put{TableName: aws.String(m.tabela), Item: item,
		ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores}}, nil
}

func (m *Modulo) salvarCotacao(ctx context.Context, e tenant.EmpresaID, c *Cotacao) error {
	put, err := m.putDaCotacao(e, c)
	if err != nil {
		return err
	}
	_, err = m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: put.Put.TableName, Item: put.Put.Item,
		ConditionExpression: put.Put.ConditionExpression, ExpressionAttributeValues: put.Put.ExpressionAttributeValues})
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	return err
}

func (c Cotacao) exigirAberta(oQue string) error {
	if c.Situacao != CotacaoAberta {
		return regra("COTACAO_FECHADA", "Só a cotação aberta "+oQue+".")
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Rotas

func (m *Modulo) criarCotacao(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDaCotacao
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	agora := m.agora()
	c := Cotacao{ID: uuid.NewString(), Situacao: CotacaoAberta, Data: diaEm(agora), CriadoEm: agora.UnixMilli(),
		AtualizadoEm: agora.UnixMilli()}
	if err := corpo.aplicar(&c); err != nil {
		return err
	}
	if err := m.gravarNovaCotacao(r.Context(), empresa(r), &c); err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/cotacoes/"+c.ID)
	return web.JSON(w, http.StatusCreated, deCotacao(c))
}

func (m *Modulo) buscarCotacao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	c, err := m.cotacao(r.Context(), empresa(r), id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deCotacao(c))
}

func (m *Modulo) editarCotacao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaCotacao
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	c, err := m.cotacao(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, c.Versao); err != nil {
		return err
	}
	if err := c.exigirAberta("pode ser editada"); err != nil {
		return err
	}
	if err := corpo.aplicar(&c); err != nil {
		return err
	}
	if err := m.salvarCotacao(ctx, e, &c); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deCotacao(c))
}

func (m *Modulo) excluirCotacao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	c, err := m.cotacao(ctx, e, id)
	if err != nil {
		return err
	}
	if c.Situacao == CotacaoFechada {
		return regra("COTACAO_COM_PEDIDO", "Esta cotação já virou o pedido nº "+strconv.FormatInt(c.PedidoNumero, 10)+
			" e não pode ser excluída.")
	}
	cond, valores := versaoIgual(c.Versao)
	_, err = m.c.Excluir(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(m.tabela),
		Key: m.chave(e, skCotacao(id)), ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores})
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Modulo) cancelarCotacao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoCancelamento
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	motivo, err := textoLimitado("motivo", corpo.Motivo, maximoDoTexto, false, "")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	c, err := m.cotacao(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, c.Versao); err != nil {
		return err
	}
	if c.Situacao == CotacaoCancelada {
		return web.JSON(w, http.StatusOK, deCotacao(c))
	}
	if err := c.exigirAberta("pode ser cancelada"); err != nil {
		return err
	}
	c.Situacao, c.MotivoCancelar = CotacaoCancelada, motivo
	if err := m.salvarCotacao(ctx, e, &c); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deCotacao(c))
}

type corpoDoPedidoDaCotacao struct {
	PropostaID string `json:"propostaId"`
	Versao     *int64 `json:"versao"`
}

// gerarPedidoDaCotacao: o fornecedor escolhido vira um pedido em rascunho com os preços dele, e a cotação fecha. A
// proposta precisa ter o preço de todos os itens. Pedido e cotação vão na mesma transação.
func (m *Modulo) gerarPedidoDaCotacao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoPedidoDaCotacao
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	c, err := m.cotacao(ctx, e, id)
	if err != nil {
		return err
	}
	if c.Situacao == CotacaoFechada && c.VencedoraID == strings.TrimSpace(corpo.PropostaID) {
		p, err := m.pedido(ctx, e, c.PedidoID)
		if err != nil {
			return err
		}
		return web.JSON(w, http.StatusCreated, dePedido(p, m.hoje())) // repetição: o pedido já gerado
	}
	if err := exigirVersao(corpo.Versao, c.Versao); err != nil {
		return err
	}
	if err := c.exigirAberta("gera pedido"); err != nil {
		return err
	}
	i := slices.IndexFunc(c.Propostas, func(p Proposta) bool { return p.ID == strings.TrimSpace(corpo.PropostaID) })
	if i < 0 {
		return campoInvalido("propostaId", "Escolha um dos fornecedores da cotação.")
	}
	prop := c.Propostas[i]
	if _, completa := c.totalDaProposta(prop); !completa {
		return regra("PROPOSTA_INCOMPLETA", prop.Fornecedor.Nome+" não cotou todos os itens. Complete os preços "+
			"ou escolha outro fornecedor.")
	}
	p := m.novoPedido(r, "Criou o pedido pela cotação nº "+strconv.FormatInt(c.Numero, 10))
	p.Fornecedor, p.Frete, p.CondicoesDePagamento = prop.Fornecedor, prop.Frete, prop.Condicoes
	p.CentroDeCustoID, p.LocalID, p.CotacaoID, p.CotacaoNumero = c.CentroDeCustoID, c.LocalID, c.ID, c.Numero
	if prop.PrazoDeEntregaDias != nil {
		dia, _ := time.ParseInLocation(formatoDeData, m.hoje(), fuso)
		p.PrevisaoDeEntrega = dia.AddDate(0, 0, int(*prop.PrazoDeEntregaDias)).Format(formatoDeData)
	}
	for j, it := range c.Itens {
		total := totalDoItem(it.Quantidade, *prop.Precos[j])
		p.Itens = append(p.Itens, ItemDoPedido{MaterialID: it.MaterialID, Descricao: it.Descricao,
			Quantidade: it.Quantidade, Unidade: it.Unidade, ValorUnitario: *prop.Precos[j], Total: total})
		p.Subtotal += total
	}
	p.Total = p.Subtotal + p.Frete
	fechada := c
	err = m.gravarNovoPedido(ctx, e, &p, func() ([]types.TransactWriteItem, error) {
		fechada = c
		fechada.Situacao, fechada.PedidoID, fechada.PedidoNumero, fechada.VencedoraID =
			CotacaoFechada, p.ID, p.Numero, prop.ID
		put, err := m.putDaCotacao(e, &fechada)
		return []types.TransactWriteItem{put}, err
	})
	if err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	w.Header().Set("Location", raiz+"/pedidos/"+p.ID)
	return web.JSON(w, http.StatusCreated, dePedido(p, m.hoje()))
}

// ---------------------------------------------------------------------------------------------------------------
// Lista

func (m *Modulo) listarCotacoes(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	pg := c.paginacao([]string{"numero", "data", "prazoParaResposta"}, "numero,desc")
	situacao := c.opcao("situacao", situacoesDaCotacao)
	busca := semAcento(c.texto("busca"))
	if c.err != nil {
		return c.err
	}
	todas, err := m.cotacoes(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	lista := todas[:0]
	for _, cot := range todas {
		if situacao != "" && cot.Situacao != situacao {
			continue
		}
		if busca != "" {
			alvo := semAcento(cot.Titulo) + " " + strconv.FormatInt(cot.Numero, 10)
			for _, p := range cot.Propostas {
				alvo += " " + semAcento(p.Fornecedor.Nome)
			}
			for _, it := range cot.Itens {
				alvo += " " + semAcento(it.Descricao)
			}
			if !strings.Contains(alvo, busca) {
				continue
			}
		}
		lista = append(lista, cot)
	}
	slices.SortStableFunc(lista, func(a, b Cotacao) int {
		var d int
		switch pg.Campo {
		case "data":
			d = cmp.Compare(a.Data, b.Data)
		case "prazoParaResposta":
			d = cmp.Compare(a.PrazoParaResposta, b.PrazoParaResposta)
		}
		if d == 0 {
			d = cmp.Compare(a.Numero, b.Numero)
		}
		if pg.Decrescente {
			return -d
		}
		return d
	})
	return web.JSON(w, http.StatusOK, paginar(lista, pg, resumoDaCotacao))
}

// ---------------------------------------------------------------------------------------------------------------
// Resposta

type respostaResumidaDaCotacao struct {
	ID                string  `json:"id"`
	Numero            int64   `json:"numero"`
	Titulo            string  `json:"titulo"`
	QuantidadeDeItens int     `json:"quantidadeDeItens"`
	Fornecedores      int     `json:"fornecedores"`
	Respondidas       int     `json:"respondidas"`
	Situacao          string  `json:"situacao"`
	PrazoParaResposta *string `json:"prazoParaResposta"`
	// MenorTotal entre as propostas completas (null = nenhuma completa).
	MenorTotal   *Dinheiro `json:"menorTotal"`
	PedidoID     *string   `json:"pedidoId"`
	PedidoNumero *int64    `json:"pedidoNumero"`
	Data         string    `json:"data"`
	Versao       int64     `json:"versao"`
}

type respostaDoItemDaCotacao struct {
	MaterialID *string    `json:"materialId"`
	Descricao  string     `json:"descricao"`
	Unidade    string     `json:"unidade"`
	Quantidade Quantidade `json:"quantidade"`
	// MelhorPropostaID: a proposta com o menor preço deste item (null = ninguém cotou).
	MelhorPropostaID *string `json:"melhorPropostaId"`
}

type respostaDaProposta struct {
	ID                 string                    `json:"id"`
	Fornecedor         respostaDoFornecedorUsado `json:"fornecedor"`
	Precos             []*Dinheiro               `json:"precos"`
	Frete              Dinheiro                  `json:"frete"`
	PrazoDeEntregaDias *int64                    `json:"prazoDeEntregaDias"`
	Condicoes          *string                   `json:"condicoes"`
	Observacao         *string                   `json:"observacao"`
	// Total dos itens cotados mais o frete; Completa = cotou todos os itens; MenorTotal = a mais barata das completas.
	Total      Dinheiro `json:"total"`
	Completa   bool     `json:"completa"`
	MenorTotal bool     `json:"menorTotal"`
}

type respostaDaCotacao struct {
	ID                   string                    `json:"id"`
	Numero               int64                     `json:"numero"`
	Titulo               string                    `json:"titulo"`
	Itens                []respostaDoItemDaCotacao `json:"itens"`
	Propostas            []respostaDaProposta      `json:"propostas"`
	Situacao             string                    `json:"situacao"`
	PrazoParaResposta    *string                   `json:"prazoParaResposta"`
	Observacoes          *string                   `json:"observacoes"`
	CentroDeCustoID      *string                   `json:"centroDeCustoId"`
	LocalID              *string                   `json:"localId"`
	PedidoID             *string                   `json:"pedidoId"`
	PedidoNumero         *int64                    `json:"pedidoNumero"`
	VencedoraID          *string                   `json:"vencedoraId"`
	MotivoDoCancelamento *string                   `json:"motivoDoCancelamento"`
	Data                 string                    `json:"data"`
	CriadoEm             string                    `json:"criadoEm"`
	AtualizadoEm         string                    `json:"atualizadoEm"`
	Versao               int64                     `json:"versao"`
}

// menorDasCompletas é o id da proposta completa mais barata (vazio = nenhuma completa).
func (c Cotacao) menorDasCompletas() (string, int64) {
	id, menor := "", int64(0)
	for _, p := range c.Propostas {
		total, completa := c.totalDaProposta(p)
		if completa && (id == "" || total < menor) {
			id, menor = p.ID, total
		}
	}
	return id, menor
}

func resumoDaCotacao(c Cotacao) respostaResumidaDaCotacao {
	r := respostaResumidaDaCotacao{ID: c.ID, Numero: c.Numero, Titulo: c.Titulo, QuantidadeDeItens: len(c.Itens),
		Fornecedores: len(c.Propostas), Situacao: c.Situacao, PrazoParaResposta: nulo(c.PrazoParaResposta),
		PedidoID: nulo(c.PedidoID), PedidoNumero: numeroNulo(c.PedidoNumero), Data: c.Data, Versao: c.Versao}
	for _, p := range c.Propostas {
		if slices.ContainsFunc(p.Precos, func(v *int64) bool { return v != nil }) {
			r.Respondidas++
		}
	}
	if id, menor := c.menorDasCompletas(); id != "" {
		d := Dinheiro(menor)
		r.MenorTotal = &d
	}
	return r
}

func deCotacao(c Cotacao) respostaDaCotacao {
	r := respostaDaCotacao{ID: c.ID, Numero: c.Numero, Titulo: c.Titulo,
		Itens: make([]respostaDoItemDaCotacao, 0, len(c.Itens)), Propostas: make([]respostaDaProposta, 0, len(c.Propostas)),
		Situacao: c.Situacao, PrazoParaResposta: nulo(c.PrazoParaResposta), Observacoes: nulo(c.Observacoes),
		CentroDeCustoID: nulo(c.CentroDeCustoID), LocalID: nulo(c.LocalID), PedidoID: nulo(c.PedidoID),
		PedidoNumero: numeroNulo(c.PedidoNumero), VencedoraID: nulo(c.VencedoraID),
		MotivoDoCancelamento: nulo(c.MotivoCancelar), Data: c.Data, CriadoEm: instante(c.CriadoEm),
		AtualizadoEm: instante(c.AtualizadoEm), Versao: c.Versao}
	for i, it := range c.Itens {
		ri := respostaDoItemDaCotacao{MaterialID: nulo(it.MaterialID), Descricao: it.Descricao, Unidade: it.Unidade,
			Quantidade: Quantidade(it.Quantidade)}
		var melhor int64
		for _, p := range c.Propostas {
			if i < len(p.Precos) && p.Precos[i] != nil && (ri.MelhorPropostaID == nil || *p.Precos[i] < melhor) {
				id := p.ID
				ri.MelhorPropostaID, melhor = &id, *p.Precos[i]
			}
		}
		r.Itens = append(r.Itens, ri)
	}
	menorID, _ := c.menorDasCompletas()
	for _, p := range c.Propostas {
		total, completa := c.totalDaProposta(p)
		rp := respostaDaProposta{ID: p.ID, Fornecedor: deFornecedor(p.Fornecedor),
			Precos: make([]*Dinheiro, len(c.Itens)), Frete: Dinheiro(p.Frete), PrazoDeEntregaDias: p.PrazoDeEntregaDias,
			Condicoes: nulo(p.Condicoes), Observacao: nulo(p.Observacao), Total: Dinheiro(total), Completa: completa,
			MenorTotal: p.ID == menorID}
		for j := range c.Itens {
			if j < len(p.Precos) && p.Precos[j] != nil {
				d := Dinheiro(*p.Precos[j])
				rp.Precos[j] = &d
			}
		}
		r.Propostas = append(r.Propostas, rp)
	}
	return r
}
