package idempotencia_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/idempotencia"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

type vigente struct{}

func (vigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

type cenario struct {
	h         http.Handler
	token     string
	colega    string // outro usuário da mesma empresa
	execucoes *atomic.Int32
	cliente   *dynamo.Cliente
	relogio   *relogio.Fixo
}

// novoCenario monta: request id → autenticação → idempotência → rota. A rota grava um item (efeito) e devolve 201,
// ou responde o que o corpo pedir: {"falhar":true} = 422 sem gravar; {"falharDepois":true} = grava e devolve 500;
// {"segredo":true} = 201 com token na resposta.
func novoCenario(t *testing.T) *cenario {
	t.Helper()
	c := dynamotest.Cliente(t, comum.Tabela)
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	empresa := uuid.New()
	emitido, _ := emissor.Emitir(auth.DadosDoToken{UsuarioID: uuid.New(), EmpresaID: empresa})
	colega, _ := emissor.Emitir(auth.DadosDoToken{UsuarioID: uuid.New(), EmpresaID: empresa})
	execucoes := new(atomic.Int32)
	rota := web.Handler(func(w http.ResponseWriter, req *http.Request) error {
		if req.URL.Path == "/tamanho" { // devolve quantos bytes do corpo chegaram à rota
			lido, _ := io.ReadAll(req.Body)
			return web.JSON(w, http.StatusOK, map[string]int{"bytes": len(lido)})
		}
		execucoes.Add(1)
		var corpo struct {
			Falhar, FalharDepois, Segredo bool
		}
		_ = json.NewDecoder(req.Body).Decode(&corpo)
		if corpo.Falhar {
			return erros.Novo(erros.RegraDeNegocio, "X.REGRA", "não pode")
		}
		_, err := c.Gravar(req.Context(), &dynamodb.PutItemInput{
			TableName: aws.String(c.Tabela(comum.Tabela.Nome)),
			Item: map[string]types.AttributeValue{
				"PK": &types.AttributeValueMemberS{Value: "TESTE#" + uuid.NewString()},
				"SK": &types.AttributeValueMemberS{Value: "X"},
			},
		})
		if err != nil {
			return err
		}
		if corpo.FalharDepois {
			panic("caiu depois de gravar")
		}
		w.Header().Set("Location", "/coisas/1")
		if corpo.Segredo {
			return web.JSON(w, http.StatusCreated, map[string]any{"accessToken": "abc", "ok": true})
		}
		return web.JSON(w, http.StatusCreated, map[string]any{"execucao": execucoes.Load()})
	})
	h := web.Encadear(rota, web.RequestID, web.Recuperar, auth.Autenticar(emissor, vigente{}, nil),
		idempotencia.Nova(c, r).Middleware)
	return &cenario{h: h, token: emitido.Token, colega: colega.Token, execucoes: execucoes, cliente: c, relogio: r}
}

func (c *cenario) post(t *testing.T, chave, caminho, corpo string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, caminho, strings.NewReader(corpo))
	req.Header.Set("Authorization", "Bearer "+c.token)
	if chave != "" {
		req.Header.Set(idempotencia.Header, chave)
	}
	rec := httptest.NewRecorder()
	func() {
		defer func() { _ = recover() }()
		c.h.ServeHTTP(rec, req)
	}()
	return rec
}

func codigo(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	return p.Codigo
}

func TestRepeteARespostaSemRodarDeNovo(t *testing.T) {
	c := novoCenario(t)
	chave := uuid.NewString()
	primeira := c.post(t, chave, "/coisas", `{}`)
	segunda := c.post(t, chave, "/coisas", `{}`)
	if primeira.Code != 201 || segunda.Code != 201 || c.execucoes.Load() != 1 {
		t.Fatalf("status %d/%d, execuções %d", primeira.Code, segunda.Code, c.execucoes.Load())
	}
	if segunda.Body.String() != primeira.Body.String() || segunda.Header().Get(idempotencia.HeaderRepetida) != "true" ||
		segunda.Header().Get("Location") != "/coisas/1" {
		t.Fatalf("repetição diferente: %q %v", segunda.Body.String(), segunda.Header())
	}
}

func TestSemChaveRodaSempre(t *testing.T) {
	c := novoCenario(t)
	c.post(t, "", "/coisas", `{}`)
	c.post(t, "", "/coisas", `{}`)
	if c.execucoes.Load() != 2 {
		t.Fatalf("execuções %d", c.execucoes.Load())
	}
}

func TestChaveInvalida(t *testing.T) {
	c := novoCenario(t)
	rec := c.post(t, "nao-e-uuid", "/coisas", `{}`)
	if rec.Code != 400 || codigo(t, rec) != idempotencia.CodigoChaveInvalida || c.execucoes.Load() != 0 {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestMesmaChaveOutroPedido(t *testing.T) {
	c := novoCenario(t)
	chave := uuid.NewString()
	c.post(t, chave, "/coisas", `{}`)
	rec := c.post(t, chave, "/coisas", `{"outro":1}`)
	if rec.Code != 422 || codigo(t, rec) != idempotencia.CodigoChaveReusada {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	rec = c.post(t, chave, "/outra-rota", `{}`)
	if rec.Code != 422 {
		t.Fatalf("outra rota com a mesma chave: %d", rec.Code)
	}
}

func TestErroSemGravarLiberaAChave(t *testing.T) {
	c := novoCenario(t)
	chave := uuid.NewString()
	if rec := c.post(t, chave, "/coisas", `{"falhar":true}`); rec.Code != 422 {
		t.Fatalf("%d", rec.Code)
	}
	// mesma chave, mesmo corpo: roda de novo (nada foi gravado)
	if rec := c.post(t, chave, "/coisas", `{"falhar":true}`); rec.Code != 422 || c.execucoes.Load() != 2 {
		t.Fatalf("%d execuções %d", rec.Code, c.execucoes.Load())
	}
}

func TestErroDepoisDeGravarNaoRodaDeNovo(t *testing.T) {
	c := novoCenario(t)
	chave := uuid.NewString()
	c.post(t, chave, "/coisas", `{"falharDepois":true}`)
	rec := c.post(t, chave, "/coisas", `{"falharDepois":true}`)
	if rec.Code != 409 || codigo(t, rec) != idempotencia.CodigoJaConcluida || c.execucoes.Load() != 1 {
		t.Fatalf("%d %s execuções %d", rec.Code, rec.Body.String(), c.execucoes.Load())
	}
}

func TestRespostaComSegredoNaoEGuardada(t *testing.T) {
	c := novoCenario(t)
	chave := uuid.NewString()
	if rec := c.post(t, chave, "/login", `{"segredo":true}`); rec.Code != 201 {
		t.Fatalf("%d", rec.Code)
	}
	rec := c.post(t, chave, "/login", `{"segredo":true}`)
	if rec.Code != 409 || codigo(t, rec) != idempotencia.CodigoJaConcluida || strings.Contains(rec.Body.String(), "abc") {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestEmAndamentoEDepoisAbandonada(t *testing.T) {
	c := novoCenario(t)
	chave := uuid.NewString()
	// Simula uma cópia que reservou a chave e caiu: a reserva está lá, em andamento.
	primeira := c.post(t, chave, "/coisas", `{}`)
	if primeira.Code != 201 {
		t.Fatal(primeira.Code)
	}
	_, err := c.cliente.API.UpdateItem(context.Background(), &dynamodb.UpdateItemInput{
		TableName: aws.String(c.cliente.Tabela(comum.Tabela.Nome)),
		Key: map[string]types.AttributeValue{
			"PK": &types.AttributeValueMemberS{Value: chavePK(t, c, chave)},
			"SK": &types.AttributeValueMemberS{Value: "IDEMP"},
		},
		UpdateExpression: aws.String("SET estado = :a, comResposta = :f"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":a": &types.AttributeValueMemberS{Value: "ANDAMENTO"}, ":f": &types.AttributeValueMemberBOOL{Value: false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := c.post(t, chave, "/coisas", `{}`)
	if rec.Code != 409 || codigo(t, rec) != idempotencia.CodigoEmAndamento || rec.Header().Get("Retry-After") != "1" {
		t.Fatalf("em andamento: %d %s", rec.Code, rec.Body.String())
	}
	c.relogio.Avancar(3 * time.Minute)
	if rec := c.post(t, chave, "/coisas", `{}`); rec.Code != 201 || c.execucoes.Load() != 2 {
		t.Fatalf("abandonada: %d execuções %d", rec.Code, c.execucoes.Load())
	}
}

// chavePK acha a PK da reserva (o escopo é a empresa do token).
func chavePK(t *testing.T, c *cenario, chave string) string {
	t.Helper()
	out, err := c.cliente.API.Scan(context.Background(), &dynamodb.ScanInput{TableName: aws.String(c.cliente.Tabela(comum.Tabela.Nome))})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range out.Items {
		pk := item["PK"].(*types.AttributeValueMemberS).Value
		if strings.HasPrefix(pk, "IDEMP#") && strings.HasSuffix(pk, chave) {
			return pk
		}
	}
	t.Fatal("reserva não encontrada")
	return ""
}

// Corpo acima do limite (ex.: upload de 5 MB com a chave, como o front manda) passa inteiro para a rota, sem
// idempotência; antes chegava cortado em 1 MB e a conexão ficava presa.
func TestCorpoGrandePassaInteiro(t *testing.T) {
	c := novoCenario(t)
	tamanho := 3*idempotencia.MaximoDoPedido + 17
	rec := c.post(t, uuid.NewString(), "/tamanho", strings.Repeat("a", tamanho))
	var r struct{ Bytes int }
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	if rec.Code != 200 || r.Bytes != tamanho {
		t.Fatalf("status %d, chegaram %d de %d bytes", rec.Code, r.Bytes, tamanho)
	}
}

// A chave é do usuário, não só da empresa: o colega com a mesma chave e o mesmo corpo roda a rota (e passa pela
// autorização dela) em vez de receber a resposta guardada de outro.
func TestMesmaChaveDeOutroUsuarioDaEmpresaNaoRepete(t *testing.T) {
	c := novoCenario(t)
	chave := uuid.NewString()
	if rec := c.post(t, chave, "/coisas", `{}`); rec.Code != 201 {
		t.Fatal(rec.Code)
	}
	dono := c.token
	c.token = c.colega
	if rec := c.post(t, chave, "/coisas", `{}`); rec.Code != 201 || c.execucoes.Load() != 2 {
		t.Fatalf("colega: %d execuções %d", rec.Code, c.execucoes.Load())
	}
	c.token = dono
	if rec := c.post(t, chave, "/coisas", `{}`); rec.Code != 201 || c.execucoes.Load() != 2 {
		t.Fatalf("o dono repete: %d execuções %d", rec.Code, c.execucoes.Load())
	}
}
