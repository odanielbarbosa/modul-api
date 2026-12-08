// Package idempotencia implementa o Idempotency-Key em todo POST e PATCH autenticado, com o mesmo contrato do
// backend em Java:
//   - chave que não é UUID → 400 COMUM.CHAVE_DE_IDEMPOTENCIA_INVALIDA;
//   - chave nova → reserva e segue; 2xx fica guardado por 24 h;
//   - mesma chave e mesmo pedido (método, caminho, query e corpo) já concluído → a resposta guardada, com
//     Idempotent-Replayed: true, sem rodar de novo;
//   - concluído sem a resposta guardada (segredo na resposta ou resposta grande) → 409 COMUM.OPERACAO_JA_CONCLUIDA;
//   - mesmo pedido ainda rodando → 409 COMUM.REQUISICAO_EM_ANDAMENTO com Retry-After: 1;
//   - mesma chave com pedido diferente → 422 COMUM.CHAVE_DE_IDEMPOTENCIA_REUSADA.
//
// Erro sem nada gravado libera a chave (pode rodar de novo, até com o corpo corrigido); erro depois de algo gravado
// conclui sem a resposta (rodar de novo duplicaria). Quem sabe se algo foi gravado é o pacote efeito.
//
// Sem o header, sem usuário (rota pública) ou com corpo acima de 1 MB: comportamento de sempre.
package idempotencia

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/efeito"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Headers e limites, os mesmos do Java.
const (
	Header          = "Idempotency-Key"
	HeaderRepetida  = "Idempotent-Replayed"
	MaximoDoPedido  = 1 << 20
	MaximoResposta  = 256 << 10
	validade        = 24 * time.Hour
	abandonadaApos  = 2 * time.Minute
	estadoAndamento = "ANDAMENTO"
	estadoConcluida = "CONCLUIDA"
)

// Códigos de erro.
const (
	CodigoChaveInvalida = "COMUM.CHAVE_DE_IDEMPOTENCIA_INVALIDA"
	CodigoEmAndamento   = "COMUM.REQUISICAO_EM_ANDAMENTO"
	CodigoChaveReusada  = "COMUM.CHAVE_DE_IDEMPOTENCIA_REUSADA"
	CodigoJaConcluida   = "COMUM.OPERACAO_JA_CONCLUIDA"
)

// Idempotencia é o middleware.
type Idempotencia struct {
	cliente *dynamo.Cliente
	tabela  string
	relogio relogio.Relogio
	// ignorados são os prefixos de caminho sem idempotência (no Java, @SemIdempotencia).
	ignorados []string
}

// Ignorando devolve o middleware sem idempotência nos caminhos com estes prefixos (login e sessão: repetir a
// resposta guardada não gravaria o cookie).
func (i *Idempotencia) Ignorando(prefixos ...string) *Idempotencia {
	copia := *i
	copia.ignorados = append(append([]string(nil), i.ignorados...), prefixos...)
	return &copia
}

func (i *Idempotencia) ignorado(caminho string) bool {
	for _, p := range i.ignorados {
		if strings.HasPrefix(caminho, p) {
			return true
		}
	}
	return false
}

// Nova cria o middleware.
func Nova(c *dynamo.Cliente, r relogio.Relogio) *Idempotencia {
	return &Idempotencia{cliente: c, tabela: c.Tabela(comum.Tabela.Nome), relogio: r}
}

type registro struct {
	PK          string `dynamodbav:"PK"`
	SK          string `dynamodbav:"SK"`
	Hash        string `dynamodbav:"hash"`
	Estado      string `dynamodbav:"estado"`
	ReservadaEm int64  `dynamodbav:"reservadaEm"`
	ComResposta bool   `dynamodbav:"comResposta"`
	Status      int    `dynamodbav:"status,omitempty"`
	ContentType string `dynamodbav:"contentType,omitempty"`
	Location    string `dynamodbav:"location,omitempty"`
	Corpo       []byte `dynamodbav:"corpo,omitempty"`
	ExpiraEm    int64  `dynamodbav:"expiraEm"`
}

type chaveDoSensivel struct{}

// MarcarSensivel diz que a resposta desta requisição traz segredo e nunca deve ser guardada. A rota chama antes
// de responder.
func MarcarSensivel(ctx context.Context) {
	if b, ok := ctx.Value(chaveDoSensivel{}).(*bool); ok {
		*b = true
	}
}

// Middleware aplica a idempotência. Precisa rodar depois da autenticação.
func (i *Idempotencia) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chave := r.Header.Get(Header)
		u, autenticado := auth.UsuarioDoContexto(r.Context())
		if chave == "" || !autenticado || (r.Method != http.MethodPost && r.Method != http.MethodPatch) ||
			i.ignorado(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		if _, err := uuid.Parse(chave); err != nil {
			web.Responder(w, r, erros.Novo(erros.RequisicaoInvalida, CodigoChaveInvalida,
				"O Idempotency-Key deve ser um UUID."))
			return
		}
		corpo, err := io.ReadAll(io.LimitReader(r.Body, MaximoDoPedido+1))
		if err != nil {
			web.Responder(w, r, erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
				"Não foi possível ler o corpo da requisição."))
			return
		}
		// O que já foi lido volta na frente do resto do corpo: acima do limite (upload), a rota recebe tudo, sem idempotência.
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(corpo), r.Body), r.Body}
		if len(corpo) > MaximoDoPedido {
			next.ServeHTTP(w, r)
			return
		}
		pk := dynamo.Global("IDEMP", escopo(u), strings.ToLower(chave))
		hash := impressao(r, corpo)

		reservou, err := i.reservar(r.Context(), pk, hash)
		if err != nil {
			web.Responder(w, r, err)
			return
		}
		if !reservou {
			i.repetida(w, r, next, pk, hash)
			return
		}
		i.executar(w, r, next, pk, hash)
	})
}

// escopo separa as chaves por empresa e usuário (o operador não tem empresa). Só a empresa não basta: outro usuário
// da mesma empresa, com a mesma chave e o mesmo corpo, receberia a resposta guardada sem passar pela autorização da
// rota, que roda depois deste middleware.
func escopo(u auth.Usuario) string {
	if u.Operador() {
		return "OPERADOR-" + u.ID.String()
	}
	return u.Empresa.String() + "-" + u.ID.String()
}

func impressao(r *http.Request, corpo []byte) string {
	h := sha256.New()
	h.Write([]byte(r.Method + "\n" + r.URL.Path + "\n" + r.URL.RawQuery + "\n"))
	h.Write(corpo)
	return hex.EncodeToString(h.Sum(nil))
}

func (i *Idempotencia) reservar(ctx context.Context, pk, hash string) (bool, error) {
	agora := i.relogio.Agora()
	item, err := attributevalue.MarshalMap(registro{
		PK: pk, SK: "IDEMP", Hash: hash, Estado: estadoAndamento, ReservadaEm: agora.UnixMilli(),
		ExpiraEm: agora.Add(validade).Unix(),
	})
	if err != nil {
		return false, err
	}
	_, err = i.cliente.API.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(i.tabela),
		Item:      item,
		// Item vencido conta como inexistente (o DynamoDB Local pode não apagar pelo TTL).
		ConditionExpression:       aws.String("attribute_not_exists(PK) OR expiraEm < :agora"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":agora": numero(agora.Unix())},
	})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

func (i *Idempotencia) repetida(w http.ResponseWriter, r *http.Request, next http.Handler, pk, hash string) {
	out, err := i.cliente.API.GetItem(r.Context(), &dynamodb.GetItemInput{
		TableName:      aws.String(i.tabela),
		Key:            chaveDoItem(pk),
		ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		web.Responder(w, r, err)
		return
	}
	var reg registro
	if err := attributevalue.UnmarshalMap(out.Item, &reg); err != nil || out.Item == nil {
		// sumiu entre a reserva e a leitura: o cliente tenta de novo
		emAndamento(w, r)
		return
	}
	switch {
	case reg.Hash != hash:
		web.Responder(w, r, erros.Novo(erros.RegraDeNegocio, CodigoChaveReusada,
			"Este Idempotency-Key já foi usado com outro pedido. Gere uma chave nova."))
	case reg.Estado == estadoAndamento:
		if i.relogio.Agora().Sub(time.UnixMilli(reg.ReservadaEm)) > abandonadaApos && i.retomar(r.Context(), pk, reg.ReservadaEm) {
			i.executar(w, r, next, pk, hash)
			return
		}
		emAndamento(w, r)
	case reg.ComResposta:
		if reg.ContentType != "" {
			w.Header().Set("Content-Type", reg.ContentType)
		}
		if reg.Location != "" {
			w.Header().Set("Location", reg.Location)
		}
		w.Header().Set(HeaderRepetida, "true")
		w.WriteHeader(reg.Status)
		_, _ = w.Write(reg.Corpo)
	default:
		web.Responder(w, r, erros.Novo(erros.Conflito, CodigoJaConcluida,
			"Esta operação já foi concluída com este Idempotency-Key."))
	}
}

func (i *Idempotencia) executar(w http.ResponseWriter, r *http.Request, next http.Handler, pk, hash string) {
	sensivel := new(bool)
	ctx := context.WithValue(r.Context(), chaveDoSensivel{}, sensivel)
	captura := &captura{ResponseWriter: w}
	concluir := func() {
		// O contexto da requisição pode ter vencido: a conclusão usa um próprio, curto.
		ctxFim, cancelar := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancelar()
		status := captura.statusFinal()
		var err error
		switch {
		case status >= 200 && status < 300:
			guardar := !*sensivel && captura.corpo.Len() <= MaximoResposta && !temSegredo(captura.corpo.Bytes())
			err = i.concluir(ctxFim, pk, hash, captura, guardar)
		case efeito.Houve(r.Context()):
			err = i.concluir(ctxFim, pk, hash, captura, false)
		default:
			err = i.liberar(ctxFim, pk)
		}
		if err != nil {
			slog.WarnContext(r.Context(), "falha ao finalizar a idempotência", "erro", err.Error())
		}
	}
	defer func() {
		if v := recover(); v != nil {
			if captura.status == 0 || captura.status < 400 {
				captura.status = http.StatusInternalServerError // o pânico vira 500 no Recuperar
			}
			concluir()
			panic(v)
		}
	}()
	next.ServeHTTP(captura, r.WithContext(ctx))
	concluir()
}

func (i *Idempotencia) retomar(ctx context.Context, pk string, reservadaEm int64) bool {
	_, err := i.cliente.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(i.tabela),
		Key:                 chaveDoItem(pk),
		UpdateExpression:    aws.String("SET reservadaEm = :agora"),
		ConditionExpression: aws.String("estado = :andamento AND reservadaEm = :antes"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":agora": numero(i.relogio.Agora().UnixMilli()), ":andamento": texto(estadoAndamento),
			":antes": numero(reservadaEm),
		},
	})
	return err == nil
}

func (i *Idempotencia) concluir(ctx context.Context, pk, hash string, c *captura, comResposta bool) error {
	reg := registro{
		PK: pk, SK: "IDEMP", Hash: hash, Estado: estadoConcluida, ReservadaEm: i.relogio.Agora().UnixMilli(),
		ExpiraEm: i.relogio.Agora().Add(validade).Unix(), ComResposta: comResposta,
	}
	if comResposta {
		reg.Status = c.statusFinal()
		reg.ContentType = c.Header().Get("Content-Type")
		reg.Location = c.Header().Get("Location")
		reg.Corpo = c.corpo.Bytes()
	}
	item, err := attributevalue.MarshalMap(reg)
	if err != nil {
		return err
	}
	_, err = i.cliente.API.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String(i.tabela), Item: item})
	return err
}

func (i *Idempotencia) liberar(ctx context.Context, pk string) error {
	_, err := i.cliente.API.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(i.tabela), Key: chaveDoItem(pk)})
	return err
}

func emAndamento(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "1")
	web.Responder(w, r, erros.Novo(erros.Conflito, CodigoEmAndamento,
		"Uma requisição com este Idempotency-Key ainda está em andamento. Tente de novo em instantes."))
}

// nomesDeSegredo: campo de resposta com um destes nomes nunca é guardado (mesma ideia do CamposSensiveis do Java).
var nomesDeSegredo = []string{"senha", "password", "token", "segredo", "secret", "pin", "credencial"}

// temSegredo procura, no JSON da resposta, um campo com nome de segredo e valor não booleano.
func temSegredo(corpo []byte) bool {
	var v any
	if json.Unmarshal(corpo, &v) != nil {
		return false
	}
	return procurar(v)
}

func procurar(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, valor := range x {
			if _, booleano := valor.(bool); !booleano && nomeDeSegredo(k) {
				return true
			}
			if procurar(valor) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if procurar(item) {
				return true
			}
		}
	}
	return false
}

func nomeDeSegredo(campo string) bool {
	c := strings.ToLower(campo)
	for _, n := range nomesDeSegredo {
		if strings.Contains(c, n) {
			return true
		}
	}
	return false
}

func chaveDoItem(pk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"PK": texto(pk), "SK": texto("IDEMP")}
}

func texto(s string) types.AttributeValue { return &types.AttributeValueMemberS{Value: s} }

func numero(n int64) types.AttributeValue {
	return &types.AttributeValueMemberN{Value: strconv.FormatInt(n, 10)}
}

// captura copia a resposta enquanto ela vai para o cliente.
type captura struct {
	http.ResponseWriter
	status int
	corpo  bytes.Buffer
}

func (c *captura) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
	c.ResponseWriter.WriteHeader(status)
}

func (c *captura) Write(b []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	if c.corpo.Len() <= MaximoResposta {
		c.corpo.Write(b)
	}
	return c.ResponseWriter.Write(b)
}

func (c *captura) statusFinal() int {
	if c.status == 0 {
		return http.StatusOK
	}
	return c.status
}

func (c *captura) Unwrap() http.ResponseWriter { return c.ResponseWriter }
