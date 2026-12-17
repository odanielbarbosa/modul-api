package orcamentos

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

// Etapas do funil (fixas nesta versão), na ordem das colunas.
const (
	Rascunho       = "RASCUNHO"
	Enviado        = "ENVIADO"
	EmNegociacao   = "EM_NEGOCIACAO"
	Ganho          = "GANHO"
	Perdido        = "PERDIDO"
	Quente         = "QUENTE"
	Morno          = "MORNO"
	Frio           = "FRIO"
	PorConcorrente = "CONCORRENTE"
)

var (
	etapas       = []string{Rascunho, Enviado, EmNegociacao, Ganho, Perdido}
	temperaturas = []string{Quente, Morno, Frio}
	origens      = []string{"INDICACAO", "INSTAGRAM", "SITE", "PLACA_DA_OBRA", "CLIENTE_ANTIGO", "OUTRA"}
	motivos      = []string{"PRECO", "PRAZO", PorConcorrente, "DESISTIU", "OUTRO"}
)

const (
	maximoDoTitulo      = 200
	maximoDoNome        = 200
	maximoDoTelefone    = 30
	maximoDaDescricao   = 500
	maximoDaUnidade     = 10
	maximoDeItens       = 200
	maximoDoTexto       = 2000
	maximoDoConcorrente = 120
	maximoDoHistorico   = 100
	maximoDaNota        = 200
	// quantidade até 100.000 (em milésimos) e valor unitário até R$ 100 milhões (em centavos): o produto cabe no int64.
	maximaQuantidade = 100_000_000
	maximoUnitario   = 10_000_000_000
	maximoDoTotal    = 999_999_999_999_999
)

// Item de um orçamento (dentro do item do orçamento).
type Item struct {
	Descricao string `dynamodbav:"descricao"`
	// Quantidade em milésimos.
	Quantidade int64  `dynamodbav:"quantidade"`
	Unidade    string `dynamodbav:"unidade"`
	// ValorUnitario e Total em centavos.
	ValorUnitario int64 `dynamodbav:"valorUnitario"`
	Total         int64 `dynamodbav:"total"`
}

// Mudanca é uma linha do histórico do orçamento (criou, mudou de etapa, virou contrato).
type Mudanca struct {
	Em          int64  `dynamodbav:"em"`
	De          string `dynamodbav:"de,omitempty"`
	Para        string `dynamodbav:"para,omitempty"`
	UsuarioID   string `dynamodbav:"usuarioId,omitempty"`
	UsuarioNome string `dynamodbav:"usuarioNome,omitempty"`
	Descricao   string `dynamodbav:"descricao"`
}

// Orcamento é o item gravado. Datas em AAAA-MM-DD; vazio = nulo.
type Orcamento struct {
	ID                   string `dynamodbav:"id"`
	Numero               int64  `dynamodbav:"numero"`
	Titulo               string `dynamodbav:"titulo"`
	ClienteNome          string `dynamodbav:"clienteNome"`
	ClienteDocumento     string `dynamodbav:"clienteDocumento,omitempty"`
	ClienteTelefone      string `dynamodbav:"clienteTelefone,omitempty"`
	ClienteEmail         string `dynamodbav:"clienteEmail,omitempty"`
	Itens                []Item `dynamodbav:"itens"`
	Subtotal             int64  `dynamodbav:"subtotal"`
	Desconto             int64  `dynamodbav:"desconto"`
	Total                int64  `dynamodbav:"total"`
	Validade             string `dynamodbav:"validade,omitempty"`
	CondicoesDePagamento string `dynamodbav:"condicoesDePagamento,omitempty"`
	Observacoes          string `dynamodbav:"observacoes,omitempty"`
	ResponsavelID        string `dynamodbav:"responsavelId"`
	ResponsavelNome      string `dynamodbav:"responsavelNome"`
	Etapa                string `dynamodbav:"etapa"`
	Temperatura          string `dynamodbav:"temperatura"`
	Origem               string `dynamodbav:"origem,omitempty"`
	MotivoDaPerda        string `dynamodbav:"motivoDaPerda,omitempty"`
	DetalheDaPerda       string `dynamodbav:"detalheDaPerda,omitempty"`
	Concorrente          string `dynamodbav:"concorrente,omitempty"`
	FechadoEm            string `dynamodbav:"fechadoEm,omitempty"`
	ContratoID           string `dynamodbav:"contratoId,omitempty"`
	ContratoNumero       int64  `dynamodbav:"contratoNumero,omitempty"`
	// CentroDeCustoID é a obra aberta no Financeiro (vazio = sem obra).
	CentroDeCustoID string `dynamodbav:"centroDeCustoId,omitempty"`
	// ProximoContato (AAAA-MM-DD) e o que combinar nele; vazio = sem contato marcado.
	ProximoContato     string `dynamodbav:"proximoContato,omitempty"`
	ProximoContatoNota string `dynamodbav:"proximoContatoNota,omitempty"`
	// MarcaDeRetorno é a SK do item RETORNO# gravado para este orçamento (vazio = nenhum).
	MarcaDeRetorno string    `dynamodbav:"marcaDeRetorno,omitempty"`
	Historico      []Mudanca `dynamodbav:"historico"`
	// Data é o dia em que o orçamento foi criado (o período da lista).
	Data         string `dynamodbav:"data"`
	CriadoEm     int64  `dynamodbav:"criadoEm"`
	AtualizadoEm int64  `dynamodbav:"atualizadoEm"`
	Versao       int64  `dynamodbav:"versao"`
}

func skOrcamento(id string) string { return "ORCAMENTO#" + id }

const (
	prefixoOrcamento = "ORCAMENTO#"
	skSequencia      = "SEQ#ORCAMENTO"
)

func fechada(etapa string) bool { return etapa == Ganho || etapa == Perdido }

// anotar põe uma linha no histórico (as mais antigas saem depois de maximoDoHistorico).
func (o *Orcamento) anotar(mud Mudanca) {
	o.Historico = append(o.Historico, mud)
	if len(o.Historico) > maximoDoHistorico {
		o.Historico = o.Historico[len(o.Historico)-maximoDoHistorico:]
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Corpo de criar/editar

type corpoDoCliente struct {
	Nome      string `json:"nome"`
	Documento string `json:"documento"`
	Telefone  string `json:"telefone"`
	Email     string `json:"email"`
}

type corpoDoItem struct {
	Descricao     string  `json:"descricao"`
	Quantidade    decimal `json:"quantidade"`
	Unidade       string  `json:"unidade"`
	ValorUnitario decimal `json:"valorUnitario"`
}

type corpoDoOrcamento struct {
	Titulo               string         `json:"titulo"`
	Cliente              corpoDoCliente `json:"cliente"`
	Itens                []corpoDoItem  `json:"itens"`
	Desconto             decimal        `json:"desconto"`
	Validade             string         `json:"validade"`
	CondicoesDePagamento string         `json:"condicoesDePagamento"`
	Observacoes          string         `json:"observacoes"`
	ResponsavelID        string         `json:"responsavelId"`
	Temperatura          string         `json:"temperatura"`
	Origem               string         `json:"origem"`
	// ProximoContato e ProximoContatoNota: ausente = mantém; vazio = tira.
	ProximoContato     *string `json:"proximoContato"`
	ProximoContatoNota *string `json:"proximoContatoNota"`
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

// aplicar confere o corpo e põe os campos editáveis no orçamento (o responsável é conferido à parte).
func (c corpoDoOrcamento) aplicar(o *Orcamento) error {
	var err error
	if o.Titulo, err = textoLimitado("titulo", c.Titulo, maximoDoTitulo, true, "o título ou a obra"); err != nil {
		return err
	}
	if o.ClienteNome, err = textoLimitado("cliente.nome", c.Cliente.Nome, maximoDoNome, true, "o nome do cliente"); err != nil {
		return err
	}
	o.ClienteDocumento = ""
	if strings.TrimSpace(c.Cliente.Documento) != "" {
		d := somenteDigitos(c.Cliente.Documento)
		if !cpfValido(d) && !cnpjValido(d) {
			return campoInvalido("cliente.documento", "CPF ou CNPJ inválido.")
		}
		o.ClienteDocumento = d
	}
	if o.ClienteTelefone, err = textoLimitado("cliente.telefone", c.Cliente.Telefone, maximoDoTelefone, false, ""); err != nil {
		return err
	}
	o.ClienteEmail = ""
	if strings.TrimSpace(c.Cliente.Email) != "" {
		e, ok := emailValido(c.Cliente.Email)
		if !ok {
			return campoInvalido("cliente.email", "E-mail inválido.")
		}
		o.ClienteEmail = e
	}
	if len(c.Itens) > maximoDeItens {
		return campoInvalido("itens", "Use no máximo "+strconv.Itoa(maximoDeItens)+" itens.")
	}
	o.Itens, o.Subtotal = make([]Item, 0, len(c.Itens)), 0
	for i, ci := range c.Itens {
		campo := "itens[" + strconv.Itoa(i) + "]."
		var it Item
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
		o.Subtotal += it.Total
		o.Itens = append(o.Itens, it)
	}
	if o.Subtotal > maximoDoTotal {
		return campoInvalido("itens", "O total do orçamento passou do limite.")
	}
	o.Desconto = 0
	if c.Desconto.presente {
		d, ok := c.Desconto.escalado(2)
		if !ok || d < 0 {
			return campoInvalido("desconto", "Desconto inválido.")
		}
		if d > o.Subtotal {
			return campoInvalido("desconto", "O desconto não pode passar do valor dos itens.")
		}
		o.Desconto = d
	}
	o.Total = o.Subtotal - o.Desconto
	o.Validade = strings.TrimSpace(c.Validade)
	if o.Validade != "" && !dataValida(o.Validade) {
		return campoInvalido("validade", "Data inválida.")
	}
	if o.CondicoesDePagamento, err = textoLimitado("condicoesDePagamento", c.CondicoesDePagamento, maximoDoTexto, false, ""); err != nil {
		return err
	}
	if o.Observacoes, err = textoLimitado("observacoes", c.Observacoes, maximoDoTexto, false, ""); err != nil {
		return err
	}
	o.Temperatura = strings.ToUpper(strings.TrimSpace(c.Temperatura))
	if o.Temperatura == "" {
		o.Temperatura = Morno
	}
	if !contem(temperaturas, o.Temperatura) {
		return campoInvalido("temperatura", "Temperatura inválida. Use QUENTE, MORNO ou FRIO.")
	}
	o.Origem = strings.ToUpper(strings.TrimSpace(c.Origem))
	if o.Origem != "" && !contem(origens, o.Origem) {
		return campoInvalido("origem", "Origem inválida. Use "+strings.Join(origens, ", ")+".")
	}
	if c.ProximoContato != nil {
		nota := o.ProximoContatoNota
		if c.ProximoContatoNota != nil {
			nota = *c.ProximoContatoNota
		}
		return o.marcarContato(*c.ProximoContato, nota)
	}
	if c.ProximoContatoNota != nil && o.ProximoContato != "" {
		return o.marcarContato(o.ProximoContato, *c.ProximoContatoNota)
	}
	return nil
}

// marcarContato confere e põe o próximo contato (data vazia = sem contato; a nota sai junto).
func (o *Orcamento) marcarContato(data, nota string) error {
	data = strings.TrimSpace(data)
	if data != "" && !dataValida(data) {
		return campoInvalido("proximoContato", "Data inválida.")
	}
	nota, err := textoLimitado("proximoContatoNota", nota, maximoDaNota, false, "")
	if err != nil {
		return err
	}
	if data == "" {
		nota = ""
	}
	o.ProximoContato, o.ProximoContatoNota = data, nota
	return nil
}

// responsavel confere o responsável (vazio = quem está salvando) e devolve id e nome.
func (m *Modulo) responsavel(ctx context.Context, e tenant.EmpresaID, id, quemSalva string) (Pessoa, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		id = quemSalva
	}
	p, ok, err := m.usuarios.Ativo(ctx, e, id)
	if err != nil {
		return Pessoa{}, err
	}
	if !ok {
		if id == quemSalva {
			return Pessoa{ID: id, Nome: "Usuário"}, nil
		}
		return Pessoa{}, campoInvalido("responsavelId", "Escolha uma pessoa ativa da empresa.")
	}
	return p, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Leitura

func (m *Modulo) orcamento(ctx context.Context, e tenant.EmpresaID, id string) (Orcamento, error) {
	var o Orcamento
	ok, err := m.obter(ctx, e, skOrcamento(id), &o)
	if err != nil {
		return Orcamento{}, err
	}
	if !ok {
		return Orcamento{}, naoEncontrado()
	}
	return o, nil
}

func (m *Modulo) todos(ctx context.Context, e tenant.EmpresaID) ([]Orcamento, error) {
	itens, err := m.doTipo(ctx, e, prefixoOrcamento)
	if err != nil {
		return nil, err
	}
	lista := make([]Orcamento, 0, len(itens))
	for _, item := range itens {
		var o Orcamento
		if err := attributevalue.UnmarshalMap(item, &o); err != nil {
			return nil, err
		}
		lista = append(lista, o)
	}
	return lista, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Gravação

type sequencia struct {
	Ultimo int64 `dynamodbav:"ultimo"`
}

// gravarNovo numera e grava o orçamento, tentando de novo se outro pegou o número.
func (m *Modulo) gravarNovo(ctx context.Context, e tenant.EmpresaID, o *Orcamento) error {
	for tentativa := 1; ; tentativa++ {
		var seq sequencia
		ok, err := m.obter(ctx, e, skSequencia, &seq)
		if err != nil {
			return err
		}
		cond, valores := naoExiste, map[string]types.AttributeValue{":novo": n(seq.Ultimo + 1)}
		if ok {
			cond = "ultimo = :anterior"
			valores[":anterior"] = n(seq.Ultimo)
		}
		o.Numero = seq.Ultimo + 1
		o.MarcaDeRetorno = o.marcaDeRetorno()
		item, err := m.item(e, skOrcamento(o.ID), o)
		if err != nil {
			return err
		}
		itens := []types.TransactWriteItem{
			{Update: &types.Update{TableName: aws.String(m.tabela), Key: m.chave(e, skSequencia),
				UpdateExpression: aws.String("SET ultimo = :novo"), ConditionExpression: aws.String(cond),
				ExpressionAttributeValues: valores}},
			{Put: &types.Put{TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String(naoExiste)}},
		}
		if marca, err := m.itemDaMarca(e, *o); err != nil {
			return err
		} else if marca != nil {
			itens = append(itens, *marca)
		}
		_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			continue
		}
		return err
	}
}

// salvar grava o orçamento com o controle otimista (a versão lida); outro gravou antes → 409. Se a marca do próximo
// contato mudou, troca o item RETORNO# na mesma transação.
func (m *Modulo) salvar(ctx context.Context, e tenant.EmpresaID, o *Orcamento) error {
	lida := o.Versao
	o.Versao = lida + 1
	o.AtualizadoEm = m.agora().UnixMilli()
	antiga := o.MarcaDeRetorno
	o.MarcaDeRetorno = o.marcaDeRetorno()
	item, err := m.item(e, skOrcamento(o.ID), o)
	if err != nil {
		return err
	}
	cond, valores := versaoIgual(lida)
	if antiga == o.MarcaDeRetorno {
		_, err = m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item,
			ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores})
	} else {
		itens := []types.TransactWriteItem{{Put: &types.Put{TableName: aws.String(m.tabela), Item: item,
			ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores}}}
		if antiga != "" {
			itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela),
				Key: m.chave(e, antiga)}})
		}
		if marca, err := m.itemDaMarca(e, *o); err != nil {
			return err
		} else if marca != nil {
			itens = append(itens, *marca)
		}
		_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	}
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

// ---------------------------------------------------------------------------------------------------------------
// Rotas

func (m *Modulo) criar(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoOrcamento
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	agora := m.agora()
	o := Orcamento{ID: uuid.NewString(), Etapa: Rascunho, Data: diaEm(agora), CriadoEm: agora.UnixMilli(),
		AtualizadoEm: agora.UnixMilli()}
	if err := corpo.aplicar(&o); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	quem := m.quem(r)
	resp, err := m.responsavel(ctx, e, corpo.ResponsavelID, quem.ID)
	if err != nil {
		return err
	}
	o.ResponsavelID, o.ResponsavelNome = resp.ID, resp.Nome
	o.anotar(Mudanca{Em: o.CriadoEm, Para: Rascunho, UsuarioID: quem.ID, UsuarioNome: quem.Nome,
		Descricao: "Criou o orçamento"})
	if err := m.gravarNovo(ctx, e, &o); err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/"+o.ID)
	return web.JSON(w, http.StatusCreated, deOrcamento(o, m.hoje()))
}

func (m *Modulo) buscar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	o, err := m.orcamento(r.Context(), empresa(r), id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deOrcamento(o, m.hoje()))
}

func (m *Modulo) editar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoOrcamento
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	o, err := m.orcamento(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, o.Versao); err != nil {
		return err
	}
	total := o.Total
	if err := corpo.aplicar(&o); err != nil {
		return err
	}
	if o.Total != total {
		if err := o.exigirSemContratoNemObra("muda mais de valor"); err != nil {
			return err
		}
	}
	if strings.TrimSpace(corpo.ResponsavelID) != o.ResponsavelID {
		resp, err := m.responsavel(ctx, e, corpo.ResponsavelID, m.quem(r).ID)
		if err != nil {
			return err
		}
		o.ResponsavelID, o.ResponsavelNome = resp.ID, resp.Nome
	}
	if err := m.salvar(ctx, e, &o); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deOrcamento(o, m.hoje()))
}

// exigirSemContratoNemObra: o orçamento que já virou contrato, ou que já abriu a obra, fica como está: é dele que saíram
// o cliente e o valor de lá. oQue completa a frase ("... e não <oQue>.").
func (o Orcamento) exigirSemContratoNemObra(oQue string) error {
	switch {
	case o.ContratoID != "":
		return regra("ORCAMENTO_COM_CONTRATO", "Este orçamento já virou contrato e não "+oQue+".")
	case o.CentroDeCustoID != "":
		return regra("ORCAMENTO_COM_OBRA", "Este orçamento já abriu a obra no Financeiro e não "+oQue+".")
	}
	return nil
}

// excluir apaga o orçamento (o que já virou contrato ou obra, não). Quem mudou no meio → 409: ele pode ter virado contrato.
func (m *Modulo) excluir(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	o, err := m.orcamento(ctx, e, id)
	if err != nil {
		return err
	}
	if err := o.exigirSemContratoNemObra("pode ser excluído"); err != nil {
		return err
	}
	cond, valores := versaoIgual(o.Versao)
	if o.MarcaDeRetorno == "" {
		_, err = m.c.Excluir(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(m.tabela),
			Key: m.chave(e, skOrcamento(id)), ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores})
	} else {
		_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
			{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: m.chave(e, skOrcamento(id)),
				ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores}},
			{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: m.chave(e, o.MarcaDeRetorno)}},
		}})
	}
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type corpoDaEtapa struct {
	Etapa          string `json:"etapa"`
	MotivoDaPerda  string `json:"motivoDaPerda"`
	DetalheDaPerda string `json:"detalheDaPerda"`
	Concorrente    string `json:"concorrente"`
	Versao         *int64 `json:"versao"`
}

var nomesDasEtapas = map[string]string{Rascunho: "Rascunho", Enviado: "Enviado", EmNegociacao: "Em negociação",
	Ganho: "Ganho", Perdido: "Perdido"}

var nomesDosMotivos = map[string]string{"PRECO": "preço", "PRAZO": "prazo", PorConcorrente: "concorrente",
	"DESISTIU": "cliente desistiu", "OUTRO": "outro motivo"}

// mudarEtapa leva o orçamento para outra etapa do funil. Perder exige o motivo (e o concorrente, se foi para um).
func (m *Modulo) mudarEtapa(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaEtapa
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	etapa := strings.ToUpper(strings.TrimSpace(corpo.Etapa))
	if !contem(etapas, etapa) {
		return campoInvalido("etapa", "Etapa inválida. Use "+strings.Join(etapas, ", ")+".")
	}
	ctx, e := r.Context(), empresa(r)
	o, err := m.orcamento(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, o.Versao); err != nil {
		return err
	}
	if o.Etapa == etapa && etapa != Perdido {
		return web.JSON(w, http.StatusOK, deOrcamento(o, m.hoje()))
	}
	if err := o.exigirSemContratoNemObra("muda mais de etapa"); err != nil {
		return err
	}
	descricao := "Mudou para " + nomesDasEtapas[etapa]
	o.MotivoDaPerda, o.DetalheDaPerda, o.Concorrente = "", "", ""
	if etapa == Perdido {
		motivo := strings.ToUpper(strings.TrimSpace(corpo.MotivoDaPerda))
		if motivo == "" {
			return campoInvalido("motivoDaPerda", "Informe o motivo da perda.")
		}
		if !contem(motivos, motivo) {
			return campoInvalido("motivoDaPerda", "Motivo inválido. Use "+strings.Join(motivos, ", ")+".")
		}
		if o.DetalheDaPerda, err = textoLimitado("detalheDaPerda", corpo.DetalheDaPerda, maximoDoTexto, motivo == "OUTRO",
			"o que aconteceu"); err != nil {
			return err
		}
		if motivo == PorConcorrente {
			if o.Concorrente, err = textoLimitado("concorrente", corpo.Concorrente, maximoDoConcorrente, true,
				"o nome do concorrente"); err != nil {
				return err
			}
		}
		o.MotivoDaPerda = motivo
		descricao += " (motivo: " + nomesDosMotivos[motivo]
		if o.Concorrente != "" {
			descricao += ", " + o.Concorrente
		}
		descricao += ")"
	}
	quem := m.quem(r)
	agora := m.agora()
	o.anotar(Mudanca{Em: agora.UnixMilli(), De: o.Etapa, Para: etapa, UsuarioID: quem.ID, UsuarioNome: quem.Nome,
		Descricao: descricao})
	o.Etapa = etapa
	o.FechadoEm = ""
	if fechada(etapa) {
		o.FechadoEm = diaEm(agora)
	}
	if err := m.salvar(ctx, e, &o); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deOrcamento(o, m.hoje()))
}

// ---------------------------------------------------------------------------------------------------------------
// Lista e funil

// ContatoParaRetornar é o filtro "Contato: Para hoje ou atrasado" (?contato=RETORNAR).
const ContatoParaRetornar = "RETORNAR"

type filtro struct {
	busca, etapa, responsavel, temperatura, origem, motivo string
	de, ate, fechadoDe, fechadoAte                         string
	contato, hoje                                          string
}

func lerFiltro(c *consulta, hoje string) filtro {
	f := filtro{
		contato: c.opcao("contato", []string{ContatoParaRetornar}), hoje: hoje,
		busca: semAcento(c.texto("busca")), etapa: c.opcao("etapa", etapas), responsavel: c.texto("responsavelId"),
		temperatura: c.opcao("temperatura", temperaturas), origem: c.opcao("origem", origens),
		motivo: c.opcao("motivoDaPerda", motivos), de: c.data("de"), ate: c.data("ate"),
		fechadoDe: c.data("fechadoDe"), fechadoAte: c.data("fechadoAte"),
	}
	return f
}

func (f filtro) aceita(o Orcamento) bool {
	switch {
	case f.etapa != "" && o.Etapa != f.etapa,
		f.responsavel != "" && o.ResponsavelID != f.responsavel,
		f.temperatura != "" && o.Temperatura != f.temperatura,
		f.origem != "" && o.Origem != f.origem,
		f.motivo != "" && o.MotivoDaPerda != f.motivo,
		f.de != "" && o.Data < f.de,
		f.ate != "" && o.Data > f.ate,
		f.fechadoDe != "" && (o.FechadoEm == "" || o.FechadoEm < f.fechadoDe),
		f.fechadoAte != "" && (o.FechadoEm == "" || o.FechadoEm > f.fechadoAte),
		f.contato == ContatoParaRetornar && !paraRetornar(o, f.hoje):
		return false
	}
	if f.busca == "" {
		return true
	}
	alvo := semAcento(o.Titulo+" "+o.ClienteNome+" "+o.Concorrente) + " " + strconv.FormatInt(o.Numero, 10)
	return strings.Contains(alvo, f.busca) || (o.ClienteDocumento != "" &&
		strings.Contains(o.ClienteDocumento, somenteDigitos(f.busca)) && somenteDigitos(f.busca) != "")
}

func (m *Modulo) filtrados(r *http.Request, c *consulta) ([]Orcamento, error) {
	f := lerFiltro(c, m.hoje())
	if c.err != nil {
		return nil, c.err
	}
	todos, err := m.todos(r.Context(), empresa(r))
	if err != nil {
		return nil, err
	}
	lista := todos[:0]
	for _, o := range todos {
		if f.aceita(o) {
			lista = append(lista, o)
		}
	}
	return lista, nil
}

var ordenaveis = []string{"numero", "data", "total", "clienteNome", "fechadoEm", "validade", "proximoContato"}

func (m *Modulo) listar(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	p := c.paginacao(ordenaveis, "numero,desc")
	lista, err := m.filtrados(r, c)
	if err != nil {
		return err
	}
	slices.SortStableFunc(lista, func(a, b Orcamento) int {
		var d int
		switch p.Campo {
		case "data":
			d = cmp.Compare(a.Data, b.Data)
		case "total":
			d = cmp.Compare(a.Total, b.Total)
		case "clienteNome":
			d = cmp.Compare(semAcento(a.ClienteNome), semAcento(b.ClienteNome))
		case "fechadoEm":
			d = cmp.Compare(a.FechadoEm, b.FechadoEm)
		case "validade":
			d = cmp.Compare(a.Validade, b.Validade)
		case "proximoContato":
			if semA, semB := a.ProximoContato == "", b.ProximoContato == ""; semA != semB { // sem contato por último
				return cmp.Compare(boolInt(semA), boolInt(semB))
			}
			d = cmp.Compare(a.ProximoContato, b.ProximoContato)
		}
		if d == 0 {
			d = cmp.Compare(a.Numero, b.Numero)
		}
		if p.Decrescente {
			return -d
		}
		return d
	})
	hoje := m.hoje()
	return web.JSON(w, http.StatusOK, paginar(lista, p, func(o Orcamento) respostaResumida { return resumo(o, hoje) }))
}

type colunaDoFunil struct {
	Etapa      string             `json:"etapa"`
	Quantidade int                `json:"quantidade"`
	Valor      Dinheiro           `json:"valor"`
	Orcamentos []respostaResumida `json:"orcamentos"`
}

type respostaDoFunil struct {
	Etapas []colunaDoFunil `json:"etapas"`
}

// funil devolve as colunas do Kanban (todas as etapas, com a soma de cada uma), com os filtros da lista.
func (m *Modulo) funil(w http.ResponseWriter, r *http.Request) error {
	lista, err := m.filtrados(r, lerConsulta(r))
	if err != nil {
		return err
	}
	slices.SortStableFunc(lista, func(a, b Orcamento) int { return cmp.Compare(b.AtualizadoEm, a.AtualizadoEm) })
	hoje := m.hoje()
	colunas := make([]colunaDoFunil, len(etapas))
	indice := map[string]int{}
	for i, et := range etapas {
		colunas[i] = colunaDoFunil{Etapa: et, Orcamentos: []respostaResumida{}}
		indice[et] = i
	}
	for _, o := range lista {
		c := &colunas[indice[o.Etapa]]
		c.Quantidade++
		c.Valor += Dinheiro(o.Total)
		c.Orcamentos = append(c.Orcamentos, resumo(o, hoje))
	}
	return web.JSON(w, http.StatusOK, respostaDoFunil{Etapas: colunas})
}

// ---------------------------------------------------------------------------------------------------------------
// Resposta

type respostaDoCliente struct {
	Nome      string  `json:"nome"`
	Documento *string `json:"documento"`
	Telefone  *string `json:"telefone"`
	Email     *string `json:"email"`
}

type respostaDoItem struct {
	Descricao     string     `json:"descricao"`
	Quantidade    Quantidade `json:"quantidade"`
	Unidade       string     `json:"unidade"`
	ValorUnitario Dinheiro   `json:"valorUnitario"`
	Total         Dinheiro   `json:"total"`
}

type respostaDaMudanca struct {
	Em          string  `json:"em"`
	De          *string `json:"de"`
	Para        *string `json:"para"`
	UsuarioNome *string `json:"usuarioNome"`
	Descricao   string  `json:"descricao"`
}

// respostaResumida é o orçamento nas listas e no funil (sem itens nem histórico).
type respostaResumida struct {
	ID              string   `json:"id"`
	Numero          int64    `json:"numero"`
	Titulo          string   `json:"titulo"`
	ClienteNome     string   `json:"clienteNome"`
	Total           Dinheiro `json:"total"`
	Etapa           string   `json:"etapa"`
	Temperatura     string   `json:"temperatura"`
	Origem          *string  `json:"origem"`
	ResponsavelID   string   `json:"responsavelId"`
	ResponsavelNome string   `json:"responsavelNome"`
	Data            string   `json:"data"`
	Validade        *string  `json:"validade"`
	Vencido         bool     `json:"vencido"`
	FechadoEm       *string  `json:"fechadoEm"`
	MotivoDaPerda   *string  `json:"motivoDaPerda"`
	Concorrente     *string  `json:"concorrente"`
	ContratoID      *string  `json:"contratoId"`
	CentroDeCustoID *string  `json:"centroDeCustoId"`
	// ProximoContato, a nota e a situação dele (ATRASADO, HOJE; null = sem contato, no futuro ou orçamento fechado).
	ProximoContato     *string `json:"proximoContato"`
	ProximoContatoNota *string `json:"proximoContatoNota"`
	SituacaoDoContato  *string `json:"situacaoDoContato"`
	Versao             int64   `json:"versao"`
}

type respostaDoOrcamento struct {
	ID                   string              `json:"id"`
	Numero               int64               `json:"numero"`
	Titulo               string              `json:"titulo"`
	Cliente              respostaDoCliente   `json:"cliente"`
	Itens                []respostaDoItem    `json:"itens"`
	Subtotal             Dinheiro            `json:"subtotal"`
	Desconto             Dinheiro            `json:"desconto"`
	Total                Dinheiro            `json:"total"`
	Validade             *string             `json:"validade"`
	Vencido              bool                `json:"vencido"`
	CondicoesDePagamento *string             `json:"condicoesDePagamento"`
	Observacoes          *string             `json:"observacoes"`
	ResponsavelID        string              `json:"responsavelId"`
	ResponsavelNome      string              `json:"responsavelNome"`
	Etapa                string              `json:"etapa"`
	Temperatura          string              `json:"temperatura"`
	Origem               *string             `json:"origem"`
	MotivoDaPerda        *string             `json:"motivoDaPerda"`
	DetalheDaPerda       *string             `json:"detalheDaPerda"`
	Concorrente          *string             `json:"concorrente"`
	FechadoEm            *string             `json:"fechadoEm"`
	ContratoID           *string             `json:"contratoId"`
	ContratoNumero       *int64              `json:"contratoNumero"`
	CentroDeCustoID      *string             `json:"centroDeCustoId"`
	ProximoContato       *string             `json:"proximoContato"`
	ProximoContatoNota   *string             `json:"proximoContatoNota"`
	SituacaoDoContato    *string             `json:"situacaoDoContato"`
	Historico            []respostaDaMudanca `json:"historico"`
	Data                 string              `json:"data"`
	CriadoEm             string              `json:"criadoEm"`
	AtualizadoEm         string              `json:"atualizadoEm"`
	Versao               int64               `json:"versao"`
}

func nulo(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// vencido: a validade passou e o orçamento ainda está aberto.
func vencido(o Orcamento, hoje string) bool {
	return o.Validade != "" && o.Validade < hoje && !fechada(o.Etapa)
}

func resumo(o Orcamento, hoje string) respostaResumida {
	return respostaResumida{
		ID: o.ID, Numero: o.Numero, Titulo: o.Titulo, ClienteNome: o.ClienteNome, Total: Dinheiro(o.Total),
		Etapa: o.Etapa, Temperatura: o.Temperatura, Origem: nulo(o.Origem), ResponsavelID: o.ResponsavelID,
		ResponsavelNome: o.ResponsavelNome, Data: o.Data, Validade: nulo(o.Validade), Vencido: vencido(o, hoje),
		FechadoEm: nulo(o.FechadoEm), MotivoDaPerda: nulo(o.MotivoDaPerda), Concorrente: nulo(o.Concorrente),
		ContratoID: nulo(o.ContratoID), CentroDeCustoID: nulo(o.CentroDeCustoID),
		ProximoContato: nulo(o.ProximoContato), ProximoContatoNota: nulo(o.ProximoContatoNota),
		SituacaoDoContato: nulo(situacaoDoContato(o, hoje)), Versao: o.Versao,
	}
}

func deOrcamento(o Orcamento, hoje string) respostaDoOrcamento {
	r := respostaDoOrcamento{
		ID: o.ID, Numero: o.Numero, Titulo: o.Titulo,
		Cliente: respostaDoCliente{Nome: o.ClienteNome, Documento: nulo(o.ClienteDocumento),
			Telefone: nulo(o.ClienteTelefone), Email: nulo(o.ClienteEmail)},
		Itens: make([]respostaDoItem, 0, len(o.Itens)), Subtotal: Dinheiro(o.Subtotal),
		Desconto: Dinheiro(o.Desconto), Total: Dinheiro(o.Total), Validade: nulo(o.Validade),
		Vencido: vencido(o, hoje), CondicoesDePagamento: nulo(o.CondicoesDePagamento),
		Observacoes: nulo(o.Observacoes), ResponsavelID: o.ResponsavelID, ResponsavelNome: o.ResponsavelNome,
		Etapa: o.Etapa, Temperatura: o.Temperatura, Origem: nulo(o.Origem), MotivoDaPerda: nulo(o.MotivoDaPerda),
		DetalheDaPerda: nulo(o.DetalheDaPerda), Concorrente: nulo(o.Concorrente), FechadoEm: nulo(o.FechadoEm),
		ContratoID: nulo(o.ContratoID), CentroDeCustoID: nulo(o.CentroDeCustoID),
		ProximoContato: nulo(o.ProximoContato), ProximoContatoNota: nulo(o.ProximoContatoNota),
		SituacaoDoContato: nulo(situacaoDoContato(o, hoje)),
		Historico:         make([]respostaDaMudanca, 0, len(o.Historico)), Data: o.Data,
		CriadoEm: instante(o.CriadoEm), AtualizadoEm: instante(o.AtualizadoEm), Versao: o.Versao,
	}
	if o.ContratoID != "" {
		numero := o.ContratoNumero
		r.ContratoNumero = &numero
	}
	for _, it := range o.Itens {
		r.Itens = append(r.Itens, respostaDoItem{Descricao: it.Descricao, Quantidade: Quantidade(it.Quantidade),
			Unidade: it.Unidade, ValorUnitario: Dinheiro(it.ValorUnitario), Total: Dinheiro(it.Total)})
	}
	for i := len(o.Historico) - 1; i >= 0; i-- { // o mais recente primeiro
		h := o.Historico[i]
		r.Historico = append(r.Historico, respostaDaMudanca{Em: instante(h.Em), De: nulo(h.De), Para: nulo(h.Para),
			UsuarioNome: nulo(h.UsuarioNome), Descricao: h.Descricao})
	}
	return r
}
