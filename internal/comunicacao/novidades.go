package comunicacao

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Limites da novidade e da leitura do cliente.
const (
	maximoDoTitulo          = 120
	maximoDoTextoDaNovidade = 600
	// novidadesDoCliente: as mais recentes que o cliente vê (a tela "Novidades" e o modal).
	novidadesDoCliente = 50
	// maximoDeVistas por pedido do POST /novidades/vistas.
	maximoDeVistas = 50
)

const (
	skNovidade     = "NOVIDADE"
	gsiNovidades   = "NOVIDADES"
	prefixoVistas  = "NOVIDADES_VISTAS"
	atributoVistas = "ids"
)

// codigoDeModulo: o código do módulo do backend (ex. FINANCEIRO), opcional na novidade e na sugestão.
var codigoDeModulo = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,39}$`)

// Novidade guardada.
type Novidade struct {
	ID          string `dynamodbav:"id"`
	Titulo      string `dynamodbav:"titulo"`
	Texto       string `dynamodbav:"texto"`
	Modulo      string `dynamodbav:"modulo,omitempty"`
	PublicadaEm string `dynamodbav:"publicadaEm"`
	CriadoEm    string `dynamodbav:"criadoEm"`
	Versao      int64  `dynamodbav:"versao"`
}

type novidadeResponse struct {
	ID          string  `json:"id"`
	Titulo      string  `json:"titulo"`
	Texto       string  `json:"texto"`
	Modulo      *string `json:"modulo"`
	PublicadaEm string  `json:"publicadaEm"`
	CriadoEm    string  `json:"criadoEm"`
	Versao      int64   `json:"versao"`
}

func (n Novidade) resposta() novidadeResponse {
	r := novidadeResponse{ID: n.ID, Titulo: n.Titulo, Texto: n.Texto, PublicadaEm: n.PublicadaEm,
		CriadoEm: n.CriadoEm, Versao: n.Versao}
	if n.Modulo != "" {
		r.Modulo = &n.Modulo
	}
	return r
}

// novidadeCommand é o corpo do POST e do PUT do operador.
type novidadeCommand struct {
	Titulo      string `json:"titulo" validate:"required" msg:"required:título é obrigatório"`
	Texto       string `json:"texto" validate:"required" msg:"required:texto é obrigatório"`
	Modulo      string `json:"modulo"`
	PublicadaEm string `json:"publicadaEm" validate:"required" msg:"required:data de publicação é obrigatória"`
	Versao      *int64 `json:"versao"`
}

func (c *novidadeCommand) normalizar() error {
	c.Titulo, c.Texto, c.Modulo = strings.TrimSpace(c.Titulo), strings.TrimSpace(c.Texto), strings.TrimSpace(c.Modulo)
	campos := &web.CamposInvalidos{}
	if c.Titulo == "" {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "titulo", Mensagem: "título é obrigatório"})
	} else if len([]rune(c.Titulo)) > maximoDoTitulo {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "titulo",
			Mensagem: "título deve ter no máximo 120 caracteres"})
	}
	if c.Texto == "" {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "texto", Mensagem: "texto é obrigatório"})
	} else if len([]rune(c.Texto)) > maximoDoTextoDaNovidade {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "texto",
			Mensagem: "texto deve ter no máximo 600 caracteres"})
	}
	if c.Modulo != "" && !codigoDeModulo.MatchString(c.Modulo) {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "modulo", Mensagem: "módulo inválido"})
	}
	if _, err := time.Parse(time.DateOnly, c.PublicadaEm); err != nil {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "publicadaEm",
			Mensagem: "data de publicação inválida (AAAA-MM-DD)"})
	}
	if len(campos.Campos) > 0 {
		return campos
	}
	return nil
}

func chaveDaNovidade(id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.Global(skNovidade, id)), dynamo.SK: s(skNovidade)}
}

func (m *Modulo) gravarNovidade(ctx context.Context, n Novidade, condicao string, valores map[string]types.AttributeValue) error {
	item, err := attributevalue.MarshalMap(n)
	if err != nil {
		return err
	}
	for k, v := range chaveDaNovidade(n.ID) {
		item[k] = v
	}
	_, pk, sk := dynamo.Indice(1)
	item[pk] = s(gsiNovidades)
	item[sk] = s(n.PublicadaEm + "#" + n.ID)
	in := &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item}
	if condicao != "" {
		in.ConditionExpression = aws.String(condicao)
		in.ExpressionAttributeValues = valores
	}
	_, err = m.c.Gravar(ctx, in)
	return err
}

// todasAsNovidades, das mais recentes (publicação) para as mais antigas.
func (m *Modulo) todasAsNovidades(ctx context.Context) ([]Novidade, error) {
	nome, pk, _ := dynamo.Indice(1)
	itens, err := m.consultarTudo(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		IndexName:                 aws.String(nome),
		KeyConditionExpression:    aws.String(pk + " = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(gsiNovidades)},
		ScanIndexForward:          aws.Bool(false),
	})
	if err != nil {
		return nil, err
	}
	lista := make([]Novidade, 0, len(itens))
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return nil, err
	}
	return lista, nil
}

func (m *Modulo) buscarNovidade(ctx context.Context, id string) (Novidade, bool, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(m.tabela), Key: chaveDaNovidade(id),
		ConsistentRead: aws.Bool(true)})
	if err != nil || out.Item == nil {
		return Novidade{}, false, err
	}
	var n Novidade
	return n, true, attributevalue.UnmarshalMap(out.Item, &n)
}

var errNovidadeNaoEncontrada = naoEncontrado("NOVIDADE_NAO_ENCONTRADA", "Novidade não encontrada.")

// --- operador ---

func (m *Modulo) listarNovidades(w http.ResponseWriter, r *http.Request) error {
	lista, err := m.todasAsNovidades(r.Context())
	if err != nil {
		return err
	}
	resposta := make([]novidadeResponse, 0, len(lista))
	for _, n := range lista {
		resposta = append(resposta, n.resposta())
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func (m *Modulo) criarNovidade(w http.ResponseWriter, r *http.Request) error {
	var c novidadeCommand
	if err := web.LerJSON(r, &c); err != nil {
		return err
	}
	if err := c.normalizar(); err != nil {
		return err
	}
	n := Novidade{ID: uuid.NewString(), Titulo: c.Titulo, Texto: c.Texto, Modulo: c.Modulo,
		PublicadaEm: c.PublicadaEm, CriadoEm: instante(m.agora())}
	if err := m.gravarNovidade(r.Context(), n, "attribute_not_exists(PK)", nil); err != nil {
		return err
	}
	w.Header().Set("Location", "/operacao/novidades/"+n.ID)
	return web.JSON(w, http.StatusCreated, n.resposta())
}

func (m *Modulo) editarNovidade(w http.ResponseWriter, r *http.Request) error {
	id, ok := idDoCaminho(r, "id")
	if !ok {
		return errNovidadeNaoEncontrada
	}
	var c novidadeCommand
	if err := web.LerJSON(r, &c); err != nil {
		return err
	}
	if err := c.normalizar(); err != nil {
		return err
	}
	atual, achou, err := m.buscarNovidade(r.Context(), id)
	if err != nil {
		return err
	}
	if !achou {
		return errNovidadeNaoEncontrada
	}
	if c.Versao != nil && *c.Versao != atual.Versao {
		return erros.VersaoDesatualizada
	}
	nova := atual
	nova.Titulo, nova.Texto, nova.Modulo, nova.PublicadaEm = c.Titulo, c.Texto, c.Modulo, c.PublicadaEm
	nova.Versao = atual.Versao + 1
	err = m.gravarNovidade(r.Context(), nova, "versao = :v", map[string]types.AttributeValue{":v": n(atual.Versao)})
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, nova.resposta())
}

func (m *Modulo) excluirNovidade(w http.ResponseWriter, r *http.Request) error {
	id, ok := idDoCaminho(r, "id")
	if !ok {
		return errNovidadeNaoEncontrada
	}
	_, err := m.c.Excluir(r.Context(), &dynamodb.DeleteItemInput{TableName: aws.String(m.tabela),
		Key: chaveDaNovidade(id), ConditionExpression: aws.String("attribute_exists(PK)")})
	if dynamo.CondicaoFalhou(err) {
		return errNovidadeNaoEncontrada
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- cliente ---

type novidadeDoClienteResponse struct {
	novidadeResponse
	Vista bool `json:"vista"`
}

type novidadesDoClienteResponse struct {
	Itens     []novidadeDoClienteResponse `json:"itens"`
	NaoVistas int                         `json:"naoVistas"`
}

// vistas: os ids que o usuário já viu.
func (m *Modulo) vistas(ctx context.Context, r *http.Request) (map[string]bool, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(m.tabela),
		Key: m.chaveDasVistas(r), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return nil, err
	}
	vistas := map[string]bool{}
	if v, ok := out.Item[atributoVistas].(*types.AttributeValueMemberSS); ok {
		for _, id := range v.Value {
			vistas[id] = true
		}
	}
	return vistas, nil
}

func (m *Modulo) chaveDasVistas(r *http.Request) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.DaEmpresa(empresa(r))),
		dynamo.SK: s(prefixoVistas + "#" + usuario(r))}
}

// novidadesDoCliente: as publicadas até hoje (as mais recentes primeiro), cada uma com "vista" para quem pede.
func (m *Modulo) novidadesDoCliente(w http.ResponseWriter, r *http.Request) error {
	lista, err := m.todasAsNovidades(r.Context())
	if err != nil {
		return err
	}
	vistas, err := m.vistas(r.Context(), r)
	if err != nil {
		return err
	}
	hoje := m.hoje()
	resposta := novidadesDoClienteResponse{Itens: []novidadeDoClienteResponse{}}
	sort.SliceStable(lista, func(i, j int) bool { return lista[i].PublicadaEm > lista[j].PublicadaEm })
	for _, n := range lista {
		if n.PublicadaEm > hoje {
			continue
		}
		if len(resposta.Itens) == novidadesDoCliente {
			break
		}
		item := novidadeDoClienteResponse{novidadeResponse: n.resposta(), Vista: vistas[n.ID]}
		if !item.Vista {
			resposta.NaoVistas++
		}
		resposta.Itens = append(resposta.Itens, item)
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type marcarVistasCommand struct {
	Ids []string `json:"ids" validate:"required,min=1" msg:"required,min:informe as novidades vistas"`
}

// marcarVistas junta os ids ao conjunto do usuário (ADD: duas abas ao mesmo tempo não perdem nada).
func (m *Modulo) marcarVistas(w http.ResponseWriter, r *http.Request) error {
	var c marcarVistasCommand
	if err := web.LerJSON(r, &c); err != nil {
		return err
	}
	if len(c.Ids) > maximoDeVistas {
		return dadosInvalidos("No máximo 50 novidades por vez.")
	}
	ids := make([]string, 0, len(c.Ids))
	vistos := map[string]bool{}
	for _, id := range c.Ids {
		u, err := uuid.Parse(id)
		if err != nil {
			return dadosInvalidos("Novidade inválida: " + id)
		}
		if !vistos[u.String()] {
			vistos[u.String()] = true
			ids = append(ids, u.String())
		}
	}
	_, err := m.c.Atualizar(r.Context(), &dynamodb.UpdateItemInput{
		TableName:                 aws.String(m.tabela),
		Key:                       m.chaveDasVistas(r),
		UpdateExpression:          aws.String("ADD #ids :ids"),
		ExpressionAttributeNames:  map[string]string{"#ids": atributoVistas},
		ExpressionAttributeValues: map[string]types.AttributeValue{":ids": &types.AttributeValueMemberSS{Value: ids}},
	})
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
