package comunicacao

import (
	"context"
	"net/http"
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

// Limites da sugestão.
const (
	maximoDoTextoDaSugestao = 2000
	maximoDaNota            = 1000
	tamanhoPadrao           = 20
	tamanhoMaximo           = 100
)

const (
	prefixoSugestao = "SUGESTAO"
	gsiSugestoes    = "SUGESTOES"
)

// Situações da sugestão.
const (
	SituacaoNova       = "NOVA"
	SituacaoLida       = "LIDA"
	SituacaoPlanejada  = "PLANEJADA"
	SituacaoFeita      = "FEITA"
	SituacaoDescartada = "DESCARTADA"
)

var situacoes = map[string]bool{SituacaoNova: true, SituacaoLida: true, SituacaoPlanejada: true,
	SituacaoFeita: true, SituacaoDescartada: true}

// Sugestao guardada (na partição da empresa).
type Sugestao struct {
	ID           string `dynamodbav:"id"`
	EmpresaID    string `dynamodbav:"empresaId"`
	EmpresaNome  string `dynamodbav:"empresaNome,omitempty"`
	UsuarioID    string `dynamodbav:"usuarioId"`
	UsuarioNome  string `dynamodbav:"usuarioNome,omitempty"`
	UsuarioLogin string `dynamodbav:"usuarioLogin,omitempty"`
	UsuarioEmail string `dynamodbav:"usuarioEmail,omitempty"`
	Texto        string `dynamodbav:"texto"`
	Modulo       string `dynamodbav:"modulo,omitempty"`
	PodeContatar bool   `dynamodbav:"podeContatar"`
	Situacao     string `dynamodbav:"situacao"`
	NotaInterna  string `dynamodbav:"notaInterna,omitempty"`
	CriadoEm     string `dynamodbav:"criadoEm"`
	AlteradoEm   string `dynamodbav:"alteradoEm,omitempty"`
	Versao       int64  `dynamodbav:"versao"`
}

func opcional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

// sugestaoCriadaResponse: o que quem mandou recebe (sem a nota interna).
type sugestaoCriadaResponse struct {
	ID           string  `json:"id"`
	Texto        string  `json:"texto"`
	Modulo       *string `json:"modulo"`
	PodeContatar bool    `json:"podeContatar"`
	CriadoEm     string  `json:"criadoEm"`
}

// sugestaoResponse: a do operador.
type sugestaoResponse struct {
	ID           string  `json:"id"`
	EmpresaID    string  `json:"empresaId"`
	EmpresaNome  *string `json:"empresaNome"`
	UsuarioID    string  `json:"usuarioId"`
	UsuarioNome  *string `json:"usuarioNome"`
	UsuarioLogin *string `json:"usuarioLogin"`
	UsuarioEmail *string `json:"usuarioEmail"`
	Texto        string  `json:"texto"`
	Modulo       *string `json:"modulo"`
	PodeContatar bool    `json:"podeContatar"`
	Situacao     string  `json:"situacao"`
	NotaInterna  *string `json:"notaInterna"`
	CriadoEm     string  `json:"criadoEm"`
	AlteradoEm   *string `json:"alteradoEm"`
	Versao       int64   `json:"versao"`
}

func (x Sugestao) resposta() sugestaoResponse {
	return sugestaoResponse{ID: x.ID, EmpresaID: x.EmpresaID, EmpresaNome: opcional(x.EmpresaNome),
		UsuarioID: x.UsuarioID, UsuarioNome: opcional(x.UsuarioNome), UsuarioLogin: opcional(x.UsuarioLogin),
		UsuarioEmail: opcional(x.UsuarioEmail), Texto: x.Texto, Modulo: opcional(x.Modulo),
		PodeContatar: x.PodeContatar, Situacao: x.Situacao, NotaInterna: opcional(x.NotaInterna),
		CriadoEm: x.CriadoEm, AlteradoEm: opcional(x.AlteradoEm), Versao: x.Versao}
}

func chaveDaSugestao(e tenant.EmpresaID, id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{dynamo.PK: s(dynamo.DaEmpresa(e)), dynamo.SK: s(prefixoSugestao + "#" + id)}
}

func (m *Modulo) gravarSugestao(ctx context.Context, e tenant.EmpresaID, x Sugestao, condicao string,
	valores map[string]types.AttributeValue) error {
	item, err := attributevalue.MarshalMap(x)
	if err != nil {
		return err
	}
	for k, v := range chaveDaSugestao(e, x.ID) {
		item[k] = v
	}
	_, pk, sk := dynamo.Indice(1)
	item[pk] = s(gsiSugestoes)
	item[sk] = s(x.CriadoEm + "#" + x.ID)
	_, err = m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item,
		ConditionExpression: aws.String(condicao), ExpressionAttributeValues: valores})
	return err
}

// --- cliente ---

type sugestaoCommand struct {
	Texto        string `json:"texto"`
	Modulo       string `json:"modulo"`
	PodeContatar bool   `json:"podeContatar"`
}

// criarSugestao grava a sugestão de quem está logado, com a cópia do nome da empresa e da pessoa.
func (m *Modulo) criarSugestao(w http.ResponseWriter, r *http.Request) error {
	var c sugestaoCommand
	if err := web.LerJSON(r, &c); err != nil {
		return err
	}
	c.Texto, c.Modulo = strings.TrimSpace(c.Texto), strings.TrimSpace(c.Modulo)
	campos := &web.CamposInvalidos{}
	if c.Texto == "" {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "texto", Mensagem: "escreva a sugestão"})
	} else if len([]rune(c.Texto)) > maximoDoTextoDaSugestao {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "texto",
			Mensagem: "a sugestão deve ter no máximo 2000 caracteres"})
	}
	if c.Modulo != "" && !codigoDeModulo.MatchString(c.Modulo) {
		campos.Campos = append(campos.Campos, erros.CampoInvalido{Campo: "modulo", Mensagem: "módulo inválido"})
	}
	if len(campos.Campos) > 0 {
		return campos
	}
	e := empresa(r)
	autor, err := m.pessoas.Autor(r.Context(), e, usuario(r))
	if err != nil {
		return err
	}
	x := Sugestao{ID: uuid.NewString(), EmpresaID: e.String(), EmpresaNome: autor.EmpresaNome, UsuarioID: usuario(r),
		UsuarioNome: autor.Nome, UsuarioLogin: autor.Login, UsuarioEmail: autor.Email, Texto: c.Texto,
		Modulo: c.Modulo, PodeContatar: c.PodeContatar, Situacao: SituacaoNova, CriadoEm: instante(m.agora())}
	if err := m.gravarSugestao(r.Context(), e, x, "attribute_not_exists(PK)", nil); err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, sugestaoCriadaResponse{ID: x.ID, Texto: x.Texto, Modulo: opcional(x.Modulo),
		PodeContatar: x.PodeContatar, CriadoEm: x.CriadoEm})
}

// --- operador ---

type paginaDeSugestoes struct {
	Itens        []sugestaoResponse `json:"itens"`
	Pagina       int                `json:"pagina"`
	Tamanho      int                `json:"tamanho"`
	TotalItens   int                `json:"totalItens"`
	TotalPaginas int                `json:"totalPaginas"`
}

func inteiro(q, nome string, padrao int) (int, error) {
	if q == "" {
		return padrao, nil
	}
	v, err := strconv.Atoi(q)
	if err != nil || v < 0 {
		return 0, erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "Parâmetro inválido: "+nome)
	}
	return v, nil
}

// listarSugestoes: todas as empresas, das mais novas para as mais antigas; filtros situacao (uma ou várias,
// separadas por vírgula) e modulo ("SEM" = as sem módulo).
func (m *Modulo) listarSugestoes(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	pagina, err := inteiro(q.Get("pagina"), "pagina", 0)
	if err != nil {
		return err
	}
	tamanho, err := inteiro(q.Get("tamanho"), "tamanho", tamanhoPadrao)
	if err != nil {
		return err
	}
	tamanho = min(max(tamanho, 1), tamanhoMaximo)
	filtroSituacao := map[string]bool{}
	for _, v := range strings.Split(q.Get("situacao"), ",") {
		if v = strings.TrimSpace(v); v != "" {
			if !situacoes[v] {
				return dadosInvalidos("Situação inválida: " + v)
			}
			filtroSituacao[v] = true
		}
	}
	modulo := strings.TrimSpace(q.Get("modulo"))

	nome, pk, _ := dynamo.Indice(1)
	itens, err := m.consultarTudo(r.Context(), &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		IndexName:                 aws.String(nome),
		KeyConditionExpression:    aws.String(pk + " = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(gsiSugestoes)},
		ScanIndexForward:          aws.Bool(false),
	})
	if err != nil {
		return err
	}
	var lista []Sugestao
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return err
	}
	filtradas := make([]sugestaoResponse, 0, len(lista))
	for _, x := range lista {
		if len(filtroSituacao) > 0 && !filtroSituacao[x.Situacao] {
			continue
		}
		if modulo == "SEM" && x.Modulo != "" || modulo != "" && modulo != "SEM" && x.Modulo != modulo {
			continue
		}
		filtradas = append(filtradas, x.resposta())
	}
	resposta := paginaDeSugestoes{Itens: []sugestaoResponse{}, Pagina: pagina, Tamanho: tamanho,
		TotalItens: len(filtradas), TotalPaginas: (len(filtradas) + tamanho - 1) / tamanho}
	if inicio := pagina * tamanho; inicio < len(filtradas) {
		resposta.Itens = filtradas[inicio:min(inicio+tamanho, len(filtradas))]
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type alterarSugestaoCommand struct {
	Situacao    string  `json:"situacao" validate:"required" msg:"required:situação é obrigatória"`
	NotaInterna *string `json:"notaInterna"`
	Versao      *int64  `json:"versao"`
}

var errSugestaoNaoEncontrada = naoEncontrado("SUGESTAO_NAO_ENCONTRADA", "Sugestão não encontrada.")

// alterarSugestao muda a situação e a nota interna (nota ausente = mantém; vazia = apaga).
func (m *Modulo) alterarSugestao(w http.ResponseWriter, r *http.Request) error {
	empresaID, ok1 := idDoCaminho(r, "empresaId")
	id, ok2 := idDoCaminho(r, "id")
	if !ok1 || !ok2 {
		return errSugestaoNaoEncontrada
	}
	var c alterarSugestaoCommand
	if err := web.LerJSON(r, &c); err != nil {
		return err
	}
	if !situacoes[c.Situacao] {
		return &web.CamposInvalidos{Campos: []erros.CampoInvalido{{Campo: "situacao", Mensagem: "situação inválida"}}}
	}
	if c.NotaInterna != nil && len([]rune(strings.TrimSpace(*c.NotaInterna))) > maximoDaNota {
		return &web.CamposInvalidos{Campos: []erros.CampoInvalido{{Campo: "notaInterna",
			Mensagem: "a nota deve ter no máximo 1000 caracteres"}}}
	}
	e := tenant.ParaOperador(uuid.MustParse(empresaID))
	out, err := m.c.API.GetItem(r.Context(), &dynamodb.GetItemInput{TableName: aws.String(m.tabela),
		Key: chaveDaSugestao(e, id), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return err
	}
	if out.Item == nil {
		return errSugestaoNaoEncontrada
	}
	var atual Sugestao
	if err := attributevalue.UnmarshalMap(out.Item, &atual); err != nil {
		return err
	}
	if c.Versao != nil && *c.Versao != atual.Versao {
		return erros.VersaoDesatualizada
	}
	nova := atual
	nova.Situacao = c.Situacao
	if c.NotaInterna != nil {
		nova.NotaInterna = strings.TrimSpace(*c.NotaInterna)
	}
	nova.AlteradoEm = instante(m.agora())
	nova.Versao = atual.Versao + 1
	err = m.gravarSugestao(r.Context(), e, nova, "versao = :v", map[string]types.AttributeValue{":v": n(atual.Versao)})
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, nova.resposta())
}
