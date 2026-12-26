package plataforma

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
)

// Sessao de login = um refresh token opaco (256 bits; só o hash fica no banco), que mora num cookie HttpOnly. Cada
// refresh ROTACIONA: a sessão apresentada fica marcada como usada e nasce outra na mesma família (a família é o login).
//
// Reuso: apresentar de novo uma sessão já usada é sinal de roubo e encerra a família, exceto dentro da tolerância de
// reuso (abas abrindo juntas com o mesmo cookie): aí só sai um token de acesso novo, sem rotacionar.
//
// Limites: cada sessão vale a validade (1 h) desde que nasceu, e a família vale no máximo a duração máxima (8 h)
// desde o login (IniciadaEm), mesmo para quem usa sem parar.
type Sessao struct {
	ID        string `dynamodbav:"id"`
	Familia   string `dynamodbav:"familia"`
	UsuarioID string `dynamodbav:"usuarioId"`
	EmpresaID string `dynamodbav:"empresaId,omitempty"`
	// Escopo da sessão restrita (auth.EscopoComercial, sem MFA); vazio = a inteira. Passa de uma rotação para a outra.
	Escopo string `dynamodbav:"escopo,omitempty"`
	// Geracao do usuário quando a sessão nasceu: se o usuário encerrou todas as sessões depois, esta não renova.
	Geracao    int64 `dynamodbav:"geracao"`
	CriadaEm   int64 `dynamodbav:"criadaEm"`
	IniciadaEm int64 `dynamodbav:"iniciadaEm"`
	// VenceEm em milissegundos; o atributo de TTL (expiraEm, em segundos) apaga o item depois.
	VenceEm int64 `dynamodbav:"venceEm"`
	UsadaEm int64 `dynamodbav:"usadaEm,omitempty"`
}

// ToleranciaDeReuso é a janela em que o mesmo refresh token de novo conta como abas abrindo juntas, não como roubo.
const ToleranciaDeReuso = 10 * time.Second

// Vale diz se a sessão não venceu e está dentro dos limites atuais (validade desde que nasceu, duração máxima desde
// o login).
func (s Sessao) Vale(agora time.Time, validade, duracaoMaxima time.Duration) bool {
	ms := agora.UnixMilli()
	return ms < s.VenceEm && ms < s.CriadaEm+validade.Milliseconds() && ms < s.IniciadaEm+duracaoMaxima.Milliseconds()
}

// Usada diz se a sessão já foi rotacionada.
func (s Sessao) Usada() bool { return s.UsadaEm != 0 }

// UsadaHaPouco diz se foi rotacionada há menos que a tolerância (abas concorrentes, não reuso de verdade).
func (s Sessao) UsadaHaPouco(agora time.Time) bool {
	return s.Usada() && agora.UnixMilli() < s.UsadaEm+ToleranciaDeReuso.Milliseconds()
}

// SessaoEmitida é a sessão nova e o token em claro (só existe aqui, para ir no cookie).
type SessaoEmitida struct {
	Sessao Sessao
	Token  string
}

// VenceEm da sessão emitida.
func (e SessaoEmitida) VenceEm() time.Time { return time.UnixMilli(e.Sessao.VenceEm).UTC() }

// novaSessao emite a sessão de uma família (nova no login; a mesma na rotação).
func novaSessao(u Usuario, escopo, familia string, iniciadaEm, agora time.Time, validade, duracaoMaxima time.Duration) SessaoEmitida {
	token := gerarTokenOpaco()
	vence := agora.Add(validade)
	if teto := iniciadaEm.Add(duracaoMaxima); teto.Before(vence) {
		vence = teto
	}
	return SessaoEmitida{Token: token, Sessao: Sessao{
		ID: uuid.NewString(), Familia: familia, UsuarioID: u.ID, EmpresaID: u.EmpresaID, Escopo: escopo, Geracao: u.GeracaoDeSessoes,
		CriadaEm: agora.UnixMilli(), IniciadaEm: iniciadaEm.UnixMilli(), VenceEm: vence.UnixMilli(),
	}}
}

// gerarTokenOpaco: 256 bits aleatórios em base64url, como o TokenOpaco do Java.
func gerarTokenOpaco() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashDoToken é o SHA-256 em hexa, o que o banco guarda e procura (igual ao Java).
func hashDoToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// sessoes guarda as sessões na tabela plataforma:
//   - SESSAO#<hash do token> / META: a sessão, com TTL;
//   - FAMILIA#<id> / META: a família encerrada (logout, reuso, usuário ou empresa inativos), com TTL no teto do login.
type sessoes struct {
	c      *dynamo.Cliente
	tabela string
}

func chaveDaSessao(hash string) map[string]types.AttributeValue {
	return chave(dynamo.Global("SESSAO", hash), "META")
}

func chaveDaFamilia(familia string) map[string]types.AttributeValue {
	return chave(dynamo.Global("FAMILIA", familia), "META")
}

// gravar cria a sessão emitida.
func (s sessoes) gravar(ctx context.Context, e SessaoEmitida) error {
	item, err := attributevalue.MarshalMap(e.Sessao)
	if err != nil {
		return err
	}
	for k, v := range chaveDaSessao(hashDoToken(e.Token)) {
		item[k] = v
	}
	item[dynamo.ExpiraEm] = numero(e.Sessao.VenceEm/1000 + 1)
	_, err = s.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(s.tabela), Item: item})
	return err
}

// buscar lê a sessão pelo token em claro e diz se a família dela foi encerrada.
func (s sessoes) buscar(ctx context.Context, token string) (sessao Sessao, encontrada, encerrada bool, err error) {
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDaSessao(hashDoToken(token)), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return Sessao{}, false, false, err
	}
	if err := attributevalue.UnmarshalMap(out.Item, &sessao); err != nil {
		return Sessao{}, false, false, err
	}
	familia, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDaFamilia(sessao.Familia), ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return Sessao{}, false, false, err
	}
	return sessao, true, familia.Item != nil, nil
}

// marcarUsada marca a sessão como rotacionada. Falso se outra requisição marcou antes (abas concorrentes).
func (s sessoes) marcarUsada(ctx context.Context, token string, agora time.Time) (bool, error) {
	_, err := s.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(s.tabela),
		Key:                       chaveDaSessao(hashDoToken(token)),
		UpdateExpression:          aws.String("SET usadaEm = :agora"),
		ConditionExpression:       aws.String("attribute_exists(PK) AND attribute_not_exists(usadaEm)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":agora": numero(agora.UnixMilli())},
	})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

// encerrarFamilia encerra todas as sessões do login. O registro some sozinho depois do teto do login.
func (s sessoes) encerrarFamilia(ctx context.Context, sessao Sessao, agora time.Time, duracaoMaxima time.Duration) error {
	item := chaveDaFamilia(sessao.Familia)
	item["encerradaEm"] = numero(agora.UnixMilli())
	item[dynamo.ExpiraEm] = numero((sessao.IniciadaEm+duracaoMaxima.Milliseconds())/1000 + 1)
	_, err := s.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(s.tabela), Item: item})
	return err
}
