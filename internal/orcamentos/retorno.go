package orcamentos

import (
	"context"
	"net/http"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// ---------------------------------------------------------------------------------------------------------------
// Próximo contato
//
// O orçamento aberto (nem ganho nem perdido) com próximo contato tem um item RETORNO#<data>#<id> na partição da
// empresa, gravado e apagado na mesma transação do orçamento (salvar, gravarNovo, excluir). O contador do Início lê
// só esses itens até hoje (uma Query pela faixa da SK), sem varrer os orçamentos. A lista e o funil já leem a
// partição: lá o filtro "Para hoje ou atrasado" é em memória.

// Situações do próximo contato (só no orçamento aberto).
const (
	ContatoAtrasado = "ATRASADO"
	ContatoHoje     = "HOJE"
)

const prefixoRetorno = "RETORNO#"

// marcaDeRetorno é a SK da marca que o orçamento deve ter agora (vazio = nenhuma).
func (o Orcamento) marcaDeRetorno() string {
	if fechada(o.Etapa) || o.ProximoContato == "" {
		return ""
	}
	return prefixoRetorno + o.ProximoContato + "#" + o.ID
}

type marcaDeRetorno struct {
	OrcamentoID string `dynamodbav:"orcamentoId"`
}

// itemDaMarca é o Put da marca de retorno do orçamento (nil se ele não tem marca).
func (m *Modulo) itemDaMarca(e tenant.EmpresaID, o Orcamento) (*types.TransactWriteItem, error) {
	if o.MarcaDeRetorno == "" {
		return nil, nil
	}
	item, err := m.item(e, o.MarcaDeRetorno, marcaDeRetorno{OrcamentoID: o.ID})
	if err != nil {
		return nil, err
	}
	return &types.TransactWriteItem{Put: &types.Put{TableName: aws.String(m.tabela), Item: item}}, nil
}

// paraRetornar: o orçamento está aberto e o próximo contato é hoje ou já passou.
func paraRetornar(o Orcamento, hoje string) bool {
	return !fechada(o.Etapa) && o.ProximoContato != "" && o.ProximoContato <= hoje
}

// situacaoDoContato é ATRASADO, HOJE ou vazio.
func situacaoDoContato(o Orcamento, hoje string) string {
	switch {
	case !paraRetornar(o, hoje):
		return ""
	case o.ProximoContato < hoje:
		return ContatoAtrasado
	}
	return ContatoHoje
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// dataBr escreve AAAA-MM-DD como DD/MM/AAAA.
func dataBr(d string) string {
	if len(d) != len(formatoDeData) {
		return d
	}
	return d[8:10] + "/" + d[5:7] + "/" + d[:4]
}

// contarParaRetornar conta as marcas de retorno até hoje (inclusive).
func (m *Modulo) contarParaRetornar(ctx context.Context, e tenant.EmpresaID, hoje string) (int, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(m.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND SK BETWEEN :de AND :ate"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":de": s(prefixoRetorno), ":ate": s(prefixoRetorno + hoje + "#~"),
		},
		Select: types.SelectCount,
	}
	total := 0
	for {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return 0, err
		}
		total += int(out.Count)
		if len(out.LastEvaluatedKey) == 0 {
			return total, nil
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
}

type respostaParaRetornar struct {
	Quantidade int `json:"quantidade"`
}

// paraRetornar é o contador do Início: os orçamentos abertos com o próximo contato para hoje ou atrasado.
func (m *Modulo) paraRetornar(w http.ResponseWriter, r *http.Request) error {
	n, err := m.contarParaRetornar(r.Context(), empresa(r), m.hoje())
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaParaRetornar{Quantidade: n})
}

type corpoDoProximoContato struct {
	// ProximoContato vazio ou null = "Feito": tira o contato marcado.
	ProximoContato *string `json:"proximoContato"`
	Nota           string  `json:"nota"`
	Versao         *int64  `json:"versao"`
}

// marcarProximoContato marca (ou, sem data, dá como feito) o próximo contato, sem passar pelo formulário inteiro.
func (m *Modulo) marcarProximoContato(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoProximoContato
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
	data := ""
	if corpo.ProximoContato != nil {
		data = *corpo.ProximoContato
	}
	antes := o.ProximoContato
	if err := o.marcarContato(data, corpo.Nota); err != nil {
		return err
	}
	descricao := "Marcou o próximo contato para " + dataBr(o.ProximoContato)
	if o.ProximoContato == "" {
		if antes == "" {
			return web.JSON(w, http.StatusOK, deOrcamento(o, m.hoje()))
		}
		descricao = "Fez o contato combinado"
	}
	quem := m.quem(r)
	o.anotar(Mudanca{Em: m.agora().UnixMilli(), UsuarioID: quem.ID, UsuarioNome: quem.Nome, Descricao: descricao})
	if err := m.salvar(ctx, e, &o); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deOrcamento(o, m.hoje()))
}

// ---------------------------------------------------------------------------------------------------------------
// Duplicar

// sufixoDaCopia vai no fim do título da cópia.
const sufixoDaCopia = " (cópia)"

// duplicar cria um Rascunho novo com o cliente, os itens e as condições do orçamento; a validade é a de hoje + os dias
// do modelo. Não leva próximo contato, obra, contrato nem perda. Quem duplica fica como responsável.
func (m *Modulo) duplicar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	orig, err := m.orcamento(ctx, e, id)
	if err != nil {
		return err
	}
	md, err := m.modelo(r)
	if err != nil {
		return err
	}
	agora := m.agora()
	titulo := []rune(orig.Titulo)
	if len(titulo)+len([]rune(sufixoDaCopia)) > maximoDoTitulo {
		titulo = titulo[:maximoDoTitulo-len([]rune(sufixoDaCopia))]
	}
	quem := m.quem(r)
	resp, err := m.responsavel(ctx, e, "", quem.ID)
	if err != nil {
		return err
	}
	o := Orcamento{
		ID: uuid.NewString(), Titulo: string(titulo) + sufixoDaCopia, ClienteNome: orig.ClienteNome,
		ClienteDocumento: orig.ClienteDocumento, ClienteTelefone: orig.ClienteTelefone, ClienteEmail: orig.ClienteEmail,
		Itens: append([]Item(nil), orig.Itens...), Subtotal: orig.Subtotal, Desconto: orig.Desconto, Total: orig.Total,
		Validade:             diaEm(agora.In(fuso).AddDate(0, 0, md.ValidadeEmDias)),
		CondicoesDePagamento: orig.CondicoesDePagamento, Observacoes: orig.Observacoes,
		ResponsavelID: resp.ID, ResponsavelNome: resp.Nome, Etapa: Rascunho, Temperatura: orig.Temperatura,
		Origem: orig.Origem, Data: diaEm(agora), CriadoEm: agora.UnixMilli(), AtualizadoEm: agora.UnixMilli(),
	}
	if o.Itens == nil {
		o.Itens = []Item{}
	}
	o.anotar(Mudanca{Em: o.CriadoEm, Para: Rascunho, UsuarioID: quem.ID, UsuarioNome: quem.Nome,
		Descricao: "Criou o orçamento como cópia do nº " + strconv.FormatInt(orig.Numero, 10)})
	if err := m.gravarNovo(ctx, e, &o); err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/"+o.ID)
	return web.JSON(w, http.StatusCreated, deOrcamento(o, m.hoje()))
}
