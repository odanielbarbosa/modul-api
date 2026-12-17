package compras

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"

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

// Situações do pedido de compra: Rascunho → Aprovado → Recebido; Cancelado a partir do rascunho ou do aprovado.
const (
	Rascunho  = "RASCUNHO"
	Aprovado  = "APROVADO"
	Recebido  = "RECEBIDO"
	Cancelado = "CANCELADO"
)

var situacoesDoPedido = []string{Rascunho, Aprovado, Recebido, Cancelado}

var nomesDasSituacoes = map[string]string{Rascunho: "Rascunho", Aprovado: "Aprovado", Recebido: "Recebido",
	Cancelado: "Cancelado"}

const (
	maximoDoNome      = 200
	maximoDoTelefone  = 30
	maximoDaDescricao = 500
	maximoDaUnidade   = 10
	maximoDeItens     = 100
	maximoDoTexto     = 2000
	maximoDoHistorico = 100
	maximoDaNota      = 60
	// quantidade até 100.000 (em milésimos) e valor unitário até R$ 100 milhões (em centavos): o produto cabe no int64.
	maximaQuantidade = 100_000_000
	maximoUnitario   = 10_000_000_000
	maximoDoTotal    = 999_999_999_999_999
)

// ItemDoPedido é um material ou serviço do pedido (dentro do item do pedido).
type ItemDoPedido struct {
	// MaterialID é o material do Estoque (vazio = item livre, sem estoque).
	MaterialID string `dynamodbav:"materialId,omitempty"`
	Descricao  string `dynamodbav:"descricao"`
	// Quantidade em milésimos.
	Quantidade int64  `dynamodbav:"quantidade"`
	Unidade    string `dynamodbav:"unidade"`
	// ValorUnitario e Total em centavos.
	ValorUnitario int64 `dynamodbav:"valorUnitario"`
	Total         int64 `dynamodbav:"total"`
}

// Fornecedor é a cópia dos dados do fornecedor no pedido e na cotação (o cadastro mora no Financeiro).
type Fornecedor struct {
	// ID do cadastro de fornecedores e clientes do Financeiro (vazio = digitado à mão).
	ID        string `dynamodbav:"id,omitempty"`
	Nome      string `dynamodbav:"nome"`
	Documento string `dynamodbav:"documento,omitempty"`
	Telefone  string `dynamodbav:"telefone,omitempty"`
	Email     string `dynamodbav:"email,omitempty"`
}

// Mudanca é uma linha do histórico (criou, aprovou, recebeu, cancelou).
type Mudanca struct {
	Em          int64  `dynamodbav:"em"`
	Para        string `dynamodbav:"para,omitempty"`
	UsuarioID   string `dynamodbav:"usuarioId,omitempty"`
	UsuarioNome string `dynamodbav:"usuarioNome,omitempty"`
	Descricao   string `dynamodbav:"descricao"`
}

// Pedido é o item gravado. Datas em AAAA-MM-DD; vazio = nulo.
type Pedido struct {
	ID                   string         `dynamodbav:"id"`
	Numero               int64          `dynamodbav:"numero"`
	Fornecedor           Fornecedor     `dynamodbav:"fornecedor"`
	Itens                []ItemDoPedido `dynamodbav:"itens"`
	Subtotal             int64          `dynamodbav:"subtotal"`
	Frete                int64          `dynamodbav:"frete"`
	Desconto             int64          `dynamodbav:"desconto"`
	Total                int64          `dynamodbav:"total"`
	PrevisaoDeEntrega    string         `dynamodbav:"previsaoDeEntrega,omitempty"`
	CondicoesDePagamento string         `dynamodbav:"condicoesDePagamento,omitempty"`
	Observacoes          string         `dynamodbav:"observacoes,omitempty"`
	// CentroDeCustoID é a obra (ou outro centro de custo) do Financeiro para a qual é a compra (vazio = geral).
	CentroDeCustoID string `dynamodbav:"centroDeCustoId,omitempty"`
	// LocalID é o local do Estoque onde o material vai chegar (vazio = escolhido ao receber).
	LocalID     string `dynamodbav:"localId,omitempty"`
	Situacao    string `dynamodbav:"situacao"`
	AprovadoEm  int64  `dynamodbav:"aprovadoEm,omitempty"`
	AprovadoPor string `dynamodbav:"aprovadoPor,omitempty"`
	// RecebidoEm é o dia em que chegou (AAAA-MM-DD).
	RecebidoEm string `dynamodbav:"recebidoEm,omitempty"`
	NumeroNota string `dynamodbav:"numeroNota,omitempty"`
	// EntradaID é a entrada com nota gravada no Estoque ao receber (vazio = recebido sem estoque).
	EntradaID      string    `dynamodbav:"entradaId,omitempty"`
	ContaIDs       []string  `dynamodbav:"contaIds,omitempty"`
	MotivoCancelar string    `dynamodbav:"motivoCancelar,omitempty"`
	CotacaoID      string    `dynamodbav:"cotacaoId,omitempty"`
	CotacaoNumero  int64     `dynamodbav:"cotacaoNumero,omitempty"`
	Historico      []Mudanca `dynamodbav:"historico"`
	// Data é o dia em que o pedido foi criado (o período da lista).
	Data         string `dynamodbav:"data"`
	CriadoEm     int64  `dynamodbav:"criadoEm"`
	AtualizadoEm int64  `dynamodbav:"atualizadoEm"`
	Versao       int64  `dynamodbav:"versao"`
}

func skPedido(id string) string { return "PEDIDO#" + id }

const (
	prefixoPedido   = "PEDIDO#"
	skSeqDoPedido   = "SEQ#PEDIDO"
	prefixoCotacao  = "COTACAO#"
	skSeqDaCotacao  = "SEQ#COTACAO"
	categoriaPadrao = "Material"
)

// anotar põe uma linha no histórico (as mais antigas saem depois de maximoDoHistorico).
func (p *Pedido) anotar(mud Mudanca) {
	p.Historico = append(p.Historico, mud)
	if len(p.Historico) > maximoDoHistorico {
		p.Historico = p.Historico[len(p.Historico)-maximoDoHistorico:]
	}
}

// atrasado: aprovado, com a previsão de entrega antes de hoje e ainda não recebido.
func (p Pedido) atrasado(hoje string) bool {
	return p.Situacao == Aprovado && p.PrevisaoDeEntrega != "" && p.PrevisaoDeEntrega < hoje
}

// ---------------------------------------------------------------------------------------------------------------
// Corpo de criar/editar

type corpoDoFornecedor struct {
	ID        string `json:"id"`
	Nome      string `json:"nome"`
	Documento string `json:"documento"`
	Telefone  string `json:"telefone"`
	Email     string `json:"email"`
}

type corpoDoItem struct {
	MaterialID    string  `json:"materialId"`
	Descricao     string  `json:"descricao"`
	Quantidade    decimal `json:"quantidade"`
	Unidade       string  `json:"unidade"`
	ValorUnitario decimal `json:"valorUnitario"`
}

type corpoDoPedido struct {
	Fornecedor           corpoDoFornecedor `json:"fornecedor"`
	Itens                []corpoDoItem     `json:"itens"`
	Frete                decimal           `json:"frete"`
	Desconto             decimal           `json:"desconto"`
	PrevisaoDeEntrega    string            `json:"previsaoDeEntrega"`
	CondicoesDePagamento string            `json:"condicoesDePagamento"`
	Observacoes          string            `json:"observacoes"`
	CentroDeCustoID      string            `json:"centroDeCustoId"`
	LocalID              string            `json:"localId"`
	// Versao é a lida (obrigatória na edição).
	Versao *int64 `json:"versao"`
}

func textoLimitado(campo, valor string, maximo int, obrigatorio bool, rotulo string) (string, error) {
	v := strings.TrimSpace(valor)
	if obrigatorio && v == "" {
		return "", campoInvalido(campo, "Informe "+rotulo+".")
	}
	if tamanho(v) > maximo {
		return "", campoInvalido(campo, "Use no máximo "+strconv.Itoa(maximo)+" caracteres.")
	}
	return v, nil
}

// idOpcional confere um id opcional (UUID); vazio = nenhum.
func idOpcional(campo, valor string) (string, error) {
	v := strings.TrimSpace(valor)
	if v == "" {
		return "", nil
	}
	id, err := uuid.Parse(v)
	if err != nil || len(v) != 36 {
		return "", campoInvalido(campo, "Identificador inválido.")
	}
	return id.String(), nil
}

// fornecedor confere os dados do fornecedor. campo é o prefixo ("fornecedor." ou "fornecedores[0].").
func (c corpoDoFornecedor) fornecedor(campo string) (Fornecedor, error) {
	var f Fornecedor
	var err error
	if f.ID, err = idOpcional(campo+"id", c.ID); err != nil {
		return f, err
	}
	if f.Nome, err = textoLimitado(campo+"nome", c.Nome, maximoDoNome, true, "o nome do fornecedor"); err != nil {
		return f, err
	}
	if strings.TrimSpace(c.Documento) != "" {
		d := somenteDigitos(c.Documento)
		if !cpfValido(d) && !cnpjValido(d) {
			return f, campoInvalido(campo+"documento", "CPF ou CNPJ inválido.")
		}
		f.Documento = d
	}
	if f.Telefone, err = textoLimitado(campo+"telefone", c.Telefone, maximoDoTelefone, false, ""); err != nil {
		return f, err
	}
	if strings.TrimSpace(c.Email) != "" {
		e, ok := emailValido(c.Email)
		if !ok {
			return f, campoInvalido(campo+"email", "E-mail inválido.")
		}
		f.Email = e
	}
	return f, nil
}

// dinheiroOpcional lê um valor em reais não negativo (ausente = zero).
func dinheiroOpcional(campo string, d decimal) (int64, error) {
	if !d.presente {
		return 0, nil
	}
	v, ok := d.escalado(2)
	if !ok || v < 0 || v > maximoDoTotal {
		return 0, campoInvalido(campo, "Valor inválido.")
	}
	return v, nil
}

// aplicar confere o corpo e põe os campos editáveis no pedido.
func (c corpoDoPedido) aplicar(p *Pedido) error {
	var err error
	if p.Fornecedor, err = c.Fornecedor.fornecedor("fornecedor."); err != nil {
		return err
	}
	if len(c.Itens) == 0 {
		return campoInvalido("itens", "Inclua ao menos um item.")
	}
	if len(c.Itens) > maximoDeItens {
		return campoInvalido("itens", "Use no máximo "+strconv.Itoa(maximoDeItens)+" itens.")
	}
	p.Itens, p.Subtotal = make([]ItemDoPedido, 0, len(c.Itens)), 0
	for i, ci := range c.Itens {
		campo := "itens[" + strconv.Itoa(i) + "]."
		var it ItemDoPedido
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
		u, ok := ci.ValorUnitario.escalado(2)
		if !ci.ValorUnitario.presente || !ok || u < 0 || u > maximoUnitario {
			return campoInvalido(campo+"valorUnitario", "Informe o valor unitário (de 0 a R$ 100.000.000,00).")
		}
		if it.Unidade, err = textoLimitado(campo+"unidade", ci.Unidade, maximoDaUnidade, false, ""); err != nil {
			return err
		}
		if it.Unidade == "" {
			it.Unidade = "un"
		}
		it.Quantidade, it.ValorUnitario, it.Total = q, u, totalDoItem(q, u)
		p.Subtotal += it.Total
		p.Itens = append(p.Itens, it)
	}
	if p.Subtotal > maximoDoTotal {
		return campoInvalido("itens", "O total do pedido passou do limite.")
	}
	if p.Frete, err = dinheiroOpcional("frete", c.Frete); err != nil {
		return err
	}
	if p.Desconto, err = dinheiroOpcional("desconto", c.Desconto); err != nil {
		return err
	}
	if p.Desconto > p.Subtotal+p.Frete {
		return campoInvalido("desconto", "O desconto não pode passar do valor do pedido.")
	}
	p.Total = p.Subtotal + p.Frete - p.Desconto
	p.PrevisaoDeEntrega = strings.TrimSpace(c.PrevisaoDeEntrega)
	if p.PrevisaoDeEntrega != "" && !dataValida(p.PrevisaoDeEntrega) {
		return campoInvalido("previsaoDeEntrega", "Data inválida.")
	}
	if p.CondicoesDePagamento, err = textoLimitado("condicoesDePagamento", c.CondicoesDePagamento, maximoDoTexto, false, ""); err != nil {
		return err
	}
	if p.Observacoes, err = textoLimitado("observacoes", c.Observacoes, maximoDoTexto, false, ""); err != nil {
		return err
	}
	if p.CentroDeCustoID, err = idOpcional("centroDeCustoId", c.CentroDeCustoID); err != nil {
		return err
	}
	if p.LocalID, err = idOpcional("localId", c.LocalID); err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Leitura e gravação

func (m *Modulo) pedido(ctx context.Context, e tenant.EmpresaID, id string) (Pedido, error) {
	var p Pedido
	ok, err := m.obter(ctx, e, skPedido(id), &p)
	if err != nil {
		return Pedido{}, err
	}
	if !ok {
		return Pedido{}, pedidoNaoEncontrado()
	}
	return p, nil
}

func (m *Modulo) pedidos(ctx context.Context, e tenant.EmpresaID) ([]Pedido, error) {
	itens, err := m.doTipo(ctx, e, prefixoPedido)
	if err != nil {
		return nil, err
	}
	lista := make([]Pedido, 0, len(itens))
	for _, item := range itens {
		var p Pedido
		if err := attributevalue.UnmarshalMap(item, &p); err != nil {
			return nil, err
		}
		lista = append(lista, p)
	}
	return lista, nil
}

type sequencia struct {
	Ultimo int64 `dynamodbav:"ultimo"`
}

// proximoNumero monta a atualização condicional da sequência (o número novo e o item que o reserva).
func (m *Modulo) proximoNumero(ctx context.Context, e tenant.EmpresaID, sk string) (int64, types.TransactWriteItem, error) {
	var seq sequencia
	ok, err := m.obter(ctx, e, sk, &seq)
	if err != nil {
		return 0, types.TransactWriteItem{}, err
	}
	cond, valores := naoExiste, map[string]types.AttributeValue{":novo": n(seq.Ultimo + 1)}
	if ok {
		cond = "ultimo = :anterior"
		valores[":anterior"] = n(seq.Ultimo)
	}
	return seq.Ultimo + 1, types.TransactWriteItem{Update: &types.Update{TableName: aws.String(m.tabela),
		Key: m.chave(e, sk), UpdateExpression: aws.String("SET ultimo = :novo"), ConditionExpression: aws.String(cond),
		ExpressionAttributeValues: valores}}, nil
}

// gravarNovoPedido numera e grava o pedido (com os itens extras na mesma transação, como a cotação que o gerou),
// tentando de novo se outro pegou o número. extras é chamada a cada tentativa (relê o que precisa).
func (m *Modulo) gravarNovoPedido(ctx context.Context, e tenant.EmpresaID, p *Pedido,
	extras func() ([]types.TransactWriteItem, error)) error {
	for tentativa := 1; ; tentativa++ {
		numero, seq, err := m.proximoNumero(ctx, e, skSeqDoPedido)
		if err != nil {
			return err
		}
		p.Numero = numero
		item, err := m.item(e, skPedido(p.ID), p)
		if err != nil {
			return err
		}
		itens := []types.TransactWriteItem{seq,
			{Put: &types.Put{TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String(naoExiste)}}}
		if extras != nil {
			mais, err := extras()
			if err != nil {
				return err
			}
			itens = append(itens, mais...)
		}
		_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			continue
		}
		return err
	}
}

// salvarPedido grava o pedido com o controle otimista (a versão lida); outro gravou antes → 409.
func (m *Modulo) salvarPedido(ctx context.Context, e tenant.EmpresaID, p *Pedido) error {
	lida := p.Versao
	p.Versao = lida + 1
	p.AtualizadoEm = m.agora().UnixMilli()
	item, err := m.item(e, skPedido(p.ID), p)
	if err != nil {
		return err
	}
	cond, valores := versaoIgual(lida)
	_, err = m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item,
		ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores})
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	return err
}

func exigirVersao(informada *int64, atual int64) error {
	if informada == nil {
		return campoInvalido("versao", "Informe a versão lida.")
	}
	if *informada != atual {
		return erros.VersaoDesatualizada
	}
	return nil
}

// quem é a pessoa da requisição, para o histórico.
func (m *Modulo) quem(r *http.Request) Pessoa {
	u := usuario(r)
	p, ok, err := m.usuarios.Ativo(r.Context(), empresa(r), u.ID.String())
	if err != nil || !ok {
		return Pessoa{ID: u.ID.String()}
	}
	return p
}

// novoPedido é o rascunho com a data e o histórico de criação.
func (m *Modulo) novoPedido(r *http.Request, descricao string) Pedido {
	agora := m.agora()
	quem := m.quem(r)
	p := Pedido{ID: uuid.NewString(), Situacao: Rascunho, Data: diaEm(agora), CriadoEm: agora.UnixMilli(),
		AtualizadoEm: agora.UnixMilli()}
	p.anotar(Mudanca{Em: p.CriadoEm, Para: Rascunho, UsuarioID: quem.ID, UsuarioNome: quem.Nome, Descricao: descricao})
	return p
}

// ---------------------------------------------------------------------------------------------------------------
// Rotas

func (m *Modulo) criarPedido(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoPedido
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	p := m.novoPedido(r, "Criou o pedido")
	if err := corpo.aplicar(&p); err != nil {
		return err
	}
	if err := m.gravarNovoPedido(r.Context(), empresa(r), &p, nil); err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/pedidos/"+p.ID)
	return web.JSON(w, http.StatusCreated, dePedido(p, m.hoje()))
}

func (m *Modulo) buscarPedido(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	p, err := m.pedido(r.Context(), empresa(r), id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, dePedido(p, m.hoje()))
}

// exigirRascunho: só o rascunho se edita ou se exclui (o aprovado já foi para o fornecedor).
func (p Pedido) exigirRascunho(oQue string) error {
	if p.Situacao != Rascunho {
		return regra("PEDIDO_NAO_E_RASCUNHO", "Só o pedido em rascunho "+oQue+". Este está "+
			strings.ToLower(nomesDasSituacoes[p.Situacao])+".")
	}
	return nil
}

func (m *Modulo) editarPedido(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoPedido
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	p, err := m.pedido(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, p.Versao); err != nil {
		return err
	}
	if err := p.exigirRascunho("pode ser editado"); err != nil {
		return err
	}
	if err := corpo.aplicar(&p); err != nil {
		return err
	}
	if err := m.salvarPedido(ctx, e, &p); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, dePedido(p, m.hoje()))
}

func (m *Modulo) excluirPedido(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	p, err := m.pedido(ctx, e, id)
	if err != nil {
		return err
	}
	if err := p.exigirRascunho("pode ser excluído (cancele o aprovado)"); err != nil {
		return err
	}
	cond, valores := versaoIgual(p.Versao)
	_, err = m.c.Excluir(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(m.tabela),
		Key: m.chave(e, skPedido(id)), ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores})
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type corpoDaVersao struct {
	Versao *int64 `json:"versao"`
}

// aprovarPedido leva o rascunho a Aprovado (pronto para mandar ao fornecedor).
func (m *Modulo) aprovarPedido(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaVersao
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	p, err := m.pedido(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, p.Versao); err != nil {
		return err
	}
	if p.Situacao == Aprovado {
		return web.JSON(w, http.StatusOK, dePedido(p, m.hoje()))
	}
	if err := p.exigirRascunho("pode ser aprovado"); err != nil {
		return err
	}
	quem := m.quem(r)
	agora := m.agora().UnixMilli()
	p.Situacao, p.AprovadoEm, p.AprovadoPor = Aprovado, agora, quem.Nome
	p.anotar(Mudanca{Em: agora, Para: Aprovado, UsuarioID: quem.ID, UsuarioNome: quem.Nome, Descricao: "Aprovou o pedido"})
	if err := m.salvarPedido(ctx, e, &p); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, dePedido(p, m.hoje()))
}

type corpoDoCancelamento struct {
	Motivo string `json:"motivo"`
	Versao *int64 `json:"versao"`
}

// cancelarPedido cancela o rascunho ou o aprovado (o recebido já está no estoque: cancele a entrada lá).
func (m *Modulo) cancelarPedido(w http.ResponseWriter, r *http.Request) error {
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
	p, err := m.pedido(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, p.Versao); err != nil {
		return err
	}
	switch p.Situacao {
	case Cancelado:
		return web.JSON(w, http.StatusOK, dePedido(p, m.hoje()))
	case Recebido:
		return regra("PEDIDO_RECEBIDO", "O pedido já foi recebido e não pode ser cancelado. Se a nota entrou no "+
			"Estoque, cancele a entrada em Estoque › Movimentações.")
	}
	quem := m.quem(r)
	agora := m.agora().UnixMilli()
	p.Situacao, p.MotivoCancelar = Cancelado, motivo
	descricao := "Cancelou o pedido"
	if motivo != "" {
		descricao += ": " + motivo
	}
	p.anotar(Mudanca{Em: agora, Para: Cancelado, UsuarioID: quem.ID, UsuarioNome: quem.Nome, Descricao: descricao})
	if err := m.salvarPedido(ctx, e, &p); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, dePedido(p, m.hoje()))
}

// duplicarPedido copia fornecedor, itens e textos num rascunho novo.
func (m *Modulo) duplicarPedido(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	o, err := m.pedido(ctx, e, id)
	if err != nil {
		return err
	}
	p := m.novoPedido(r, "Criou o pedido como cópia do nº "+strconv.FormatInt(o.Numero, 10))
	p.Fornecedor, p.Itens, p.Subtotal, p.Frete, p.Desconto, p.Total = o.Fornecedor, slices.Clone(o.Itens), o.Subtotal,
		o.Frete, o.Desconto, o.Total
	p.CondicoesDePagamento, p.Observacoes, p.CentroDeCustoID, p.LocalID = o.CondicoesDePagamento, o.Observacoes,
		o.CentroDeCustoID, o.LocalID
	if err := m.gravarNovoPedido(ctx, e, &p, nil); err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/pedidos/"+p.ID)
	return web.JSON(w, http.StatusCreated, dePedido(p, m.hoje()))
}

// ---------------------------------------------------------------------------------------------------------------
// Lista e resumo

var ordenaveisDoPedido = []string{"numero", "data", "total", "fornecedor", "previsaoDeEntrega"}

type filtroDoPedido struct {
	situacao, busca, de, ate, centro string
	atrasados                        bool
	hoje                             string
}

func (f filtroDoPedido) aceita(p Pedido) bool {
	switch {
	case f.situacao != "" && p.Situacao != f.situacao,
		f.de != "" && p.Data < f.de,
		f.ate != "" && p.Data > f.ate,
		f.centro != "" && p.CentroDeCustoID != f.centro,
		f.atrasados && !p.atrasado(f.hoje):
		return false
	}
	if f.busca == "" {
		return true
	}
	alvo := semAcento(p.Fornecedor.Nome+" "+p.NumeroNota+" "+p.Observacoes) + " " + strconv.FormatInt(p.Numero, 10)
	for _, it := range p.Itens {
		alvo += " " + semAcento(it.Descricao)
	}
	return strings.Contains(alvo, f.busca)
}

func (m *Modulo) listarPedidos(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	pg := c.paginacao(ordenaveisDoPedido, "numero,desc")
	f := filtroDoPedido{situacao: c.opcao("situacao", situacoesDoPedido), busca: semAcento(c.texto("busca")),
		de: c.data("de"), ate: c.data("ate"), atrasados: c.texto("atrasados") == "true", hoje: m.hoje()}
	if v := c.texto("centroDeCustoId"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			c.falhar(parametroInvalido("centroDeCustoId inválido."))
		}
		f.centro = id.String()
	}
	if c.err != nil {
		return c.err
	}
	todos, err := m.pedidos(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	lista := todos[:0]
	for _, p := range todos {
		if f.aceita(p) {
			lista = append(lista, p)
		}
	}
	slices.SortStableFunc(lista, func(a, b Pedido) int {
		var d int
		switch pg.Campo {
		case "data":
			d = cmp.Compare(a.Data, b.Data)
		case "total":
			d = cmp.Compare(a.Total, b.Total)
		case "fornecedor":
			d = cmp.Compare(semAcento(a.Fornecedor.Nome), semAcento(b.Fornecedor.Nome))
		case "previsaoDeEntrega":
			if semA, semB := a.PrevisaoDeEntrega == "", b.PrevisaoDeEntrega == ""; semA != semB { // sem previsão por último
				return cmp.Compare(boolInt(semA), boolInt(semB))
			}
			d = cmp.Compare(a.PrevisaoDeEntrega, b.PrevisaoDeEntrega)
		}
		if d == 0 {
			d = cmp.Compare(a.Numero, b.Numero)
		}
		if pg.Decrescente {
			return -d
		}
		return d
	})
	hoje := m.hoje()
	return web.JSON(w, http.StatusOK, paginar(lista, pg, func(p Pedido) respostaResumidaDoPedido {
		return resumoDoPedido(p, hoje)
	}))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

type respostaDoResumo struct {
	Rascunhos        int      `json:"rascunhos"`
	ParaReceber      int      `json:"paraReceber"`
	Atrasados        int      `json:"atrasados"`
	ValorParaReceber Dinheiro `json:"valorParaReceber"`
	CotacoesAbertas  int      `json:"cotacoesAbertas"`
}

// resumoDasCompras: os números do Início e da lista (rascunhos, aprovados a receber, atrasados, cotações abertas).
func (m *Modulo) resumoDasCompras(w http.ResponseWriter, r *http.Request) error {
	ctx, e := r.Context(), empresa(r)
	pedidos, err := m.pedidos(ctx, e)
	if err != nil {
		return err
	}
	cotacoes, err := m.cotacoes(ctx, e)
	if err != nil {
		return err
	}
	hoje := m.hoje()
	var res respostaDoResumo
	for _, p := range pedidos {
		switch p.Situacao {
		case Rascunho:
			res.Rascunhos++
		case Aprovado:
			res.ParaReceber++
			res.ValorParaReceber += Dinheiro(p.Total)
			if p.atrasado(hoje) {
				res.Atrasados++
			}
		}
	}
	for _, c := range cotacoes {
		if c.Situacao == CotacaoAberta {
			res.CotacoesAbertas++
		}
	}
	return web.JSON(w, http.StatusOK, res)
}

type respostaDoFornecedorUsado struct {
	ID        *string `json:"id"`
	Nome      string  `json:"nome"`
	Documento *string `json:"documento"`
	Telefone  *string `json:"telefone"`
	Email     *string `json:"email"`
}

// fornecedores: os fornecedores já usados em pedidos e cotações (sugestão de quem não tem o Financeiro), do mais
// recente para o mais antigo, sem repetir o nome.
func (m *Modulo) fornecedores(w http.ResponseWriter, r *http.Request) error {
	ctx, e := r.Context(), empresa(r)
	pedidos, err := m.pedidos(ctx, e)
	if err != nil {
		return err
	}
	cotacoes, err := m.cotacoes(ctx, e)
	if err != nil {
		return err
	}
	type usado struct {
		f  Fornecedor
		em int64
	}
	var todos []usado
	for _, p := range pedidos {
		todos = append(todos, usado{p.Fornecedor, p.AtualizadoEm})
	}
	for _, c := range cotacoes {
		for _, pr := range c.Propostas {
			todos = append(todos, usado{pr.Fornecedor, c.AtualizadoEm})
		}
	}
	slices.SortStableFunc(todos, func(a, b usado) int { return cmp.Compare(b.em, a.em) })
	vistos := map[string]bool{}
	lista := []respostaDoFornecedorUsado{}
	for _, u := range todos {
		chave := semAcento(u.f.Nome)
		if vistos[chave] {
			continue
		}
		vistos[chave] = true
		lista = append(lista, deFornecedor(u.f))
		if len(lista) == 200 {
			break
		}
	}
	return web.JSON(w, http.StatusOK, lista)
}

// ---------------------------------------------------------------------------------------------------------------
// Resposta

type respostaDoItem struct {
	MaterialID    *string    `json:"materialId"`
	Descricao     string     `json:"descricao"`
	Quantidade    Quantidade `json:"quantidade"`
	Unidade       string     `json:"unidade"`
	ValorUnitario Dinheiro   `json:"valorUnitario"`
	Total         Dinheiro   `json:"total"`
}

type respostaDaMudanca struct {
	Em          string  `json:"em"`
	Para        *string `json:"para"`
	UsuarioNome *string `json:"usuarioNome"`
	Descricao   string  `json:"descricao"`
}

// respostaResumidaDoPedido é o pedido na lista (sem itens nem histórico).
type respostaResumidaDoPedido struct {
	ID                string   `json:"id"`
	Numero            int64    `json:"numero"`
	FornecedorNome    string   `json:"fornecedorNome"`
	QuantidadeDeItens int      `json:"quantidadeDeItens"`
	Total             Dinheiro `json:"total"`
	Situacao          string   `json:"situacao"`
	PrevisaoDeEntrega *string  `json:"previsaoDeEntrega"`
	Atrasado          bool     `json:"atrasado"`
	RecebidoEm        *string  `json:"recebidoEm"`
	CentroDeCustoID   *string  `json:"centroDeCustoId"`
	CotacaoNumero     *int64   `json:"cotacaoNumero"`
	Data              string   `json:"data"`
	Versao            int64    `json:"versao"`
}

type respostaDoPedido struct {
	ID                   string                    `json:"id"`
	Numero               int64                     `json:"numero"`
	Fornecedor           respostaDoFornecedorUsado `json:"fornecedor"`
	Itens                []respostaDoItem          `json:"itens"`
	Subtotal             Dinheiro                  `json:"subtotal"`
	Frete                Dinheiro                  `json:"frete"`
	Desconto             Dinheiro                  `json:"desconto"`
	Total                Dinheiro                  `json:"total"`
	PrevisaoDeEntrega    *string                   `json:"previsaoDeEntrega"`
	Atrasado             bool                      `json:"atrasado"`
	CondicoesDePagamento *string                   `json:"condicoesDePagamento"`
	Observacoes          *string                   `json:"observacoes"`
	CentroDeCustoID      *string                   `json:"centroDeCustoId"`
	LocalID              *string                   `json:"localId"`
	Situacao             string                    `json:"situacao"`
	AprovadoEm           *string                   `json:"aprovadoEm"`
	AprovadoPor          *string                   `json:"aprovadoPor"`
	RecebidoEm           *string                   `json:"recebidoEm"`
	NumeroNota           *string                   `json:"numeroNota"`
	EntradaID            *string                   `json:"entradaId"`
	ContaIDs             []string                  `json:"contaIds"`
	MotivoDoCancelamento *string                   `json:"motivoDoCancelamento"`
	CotacaoID            *string                   `json:"cotacaoId"`
	CotacaoNumero        *int64                    `json:"cotacaoNumero"`
	Historico            []respostaDaMudanca       `json:"historico"`
	Data                 string                    `json:"data"`
	CriadoEm             string                    `json:"criadoEm"`
	AtualizadoEm         string                    `json:"atualizadoEm"`
	Versao               int64                     `json:"versao"`
}

func nulo(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func numeroNulo(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func deFornecedor(f Fornecedor) respostaDoFornecedorUsado {
	return respostaDoFornecedorUsado{ID: nulo(f.ID), Nome: f.Nome, Documento: nulo(f.Documento),
		Telefone: nulo(f.Telefone), Email: nulo(f.Email)}
}

func resumoDoPedido(p Pedido, hoje string) respostaResumidaDoPedido {
	return respostaResumidaDoPedido{ID: p.ID, Numero: p.Numero, FornecedorNome: p.Fornecedor.Nome,
		QuantidadeDeItens: len(p.Itens), Total: Dinheiro(p.Total), Situacao: p.Situacao,
		PrevisaoDeEntrega: nulo(p.PrevisaoDeEntrega), Atrasado: p.atrasado(hoje), RecebidoEm: nulo(p.RecebidoEm),
		CentroDeCustoID: nulo(p.CentroDeCustoID), CotacaoNumero: numeroNulo(p.CotacaoNumero), Data: p.Data,
		Versao: p.Versao}
}

func dePedido(p Pedido, hoje string) respostaDoPedido {
	r := respostaDoPedido{
		ID: p.ID, Numero: p.Numero, Fornecedor: deFornecedor(p.Fornecedor),
		Itens: make([]respostaDoItem, 0, len(p.Itens)), Subtotal: Dinheiro(p.Subtotal), Frete: Dinheiro(p.Frete),
		Desconto: Dinheiro(p.Desconto), Total: Dinheiro(p.Total), PrevisaoDeEntrega: nulo(p.PrevisaoDeEntrega),
		Atrasado: p.atrasado(hoje), CondicoesDePagamento: nulo(p.CondicoesDePagamento),
		Observacoes: nulo(p.Observacoes), CentroDeCustoID: nulo(p.CentroDeCustoID), LocalID: nulo(p.LocalID),
		Situacao: p.Situacao, AprovadoPor: nulo(p.AprovadoPor), RecebidoEm: nulo(p.RecebidoEm),
		NumeroNota: nulo(p.NumeroNota), EntradaID: nulo(p.EntradaID), ContaIDs: p.ContaIDs,
		MotivoDoCancelamento: nulo(p.MotivoCancelar), CotacaoID: nulo(p.CotacaoID),
		CotacaoNumero: numeroNulo(p.CotacaoNumero), Historico: make([]respostaDaMudanca, 0, len(p.Historico)),
		Data: p.Data, CriadoEm: instante(p.CriadoEm), AtualizadoEm: instante(p.AtualizadoEm), Versao: p.Versao,
	}
	if r.ContaIDs == nil {
		r.ContaIDs = []string{}
	}
	if p.AprovadoEm != 0 {
		em := instante(p.AprovadoEm)
		r.AprovadoEm = &em
	}
	for _, it := range p.Itens {
		r.Itens = append(r.Itens, respostaDoItem{MaterialID: nulo(it.MaterialID), Descricao: it.Descricao,
			Quantidade: Quantidade(it.Quantidade), Unidade: it.Unidade, ValorUnitario: Dinheiro(it.ValorUnitario),
			Total: Dinheiro(it.Total)})
	}
	for i := len(p.Historico) - 1; i >= 0; i-- { // o mais recente primeiro
		h := p.Historico[i]
		r.Historico = append(r.Historico, respostaDaMudanca{Em: instante(h.Em), Para: nulo(h.Para),
			UsuarioNome: nulo(h.UsuarioNome), Descricao: h.Descricao})
	}
	return r
}
