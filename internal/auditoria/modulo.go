// Package auditoria é o módulo que GUARDA a trilha de auditoria de cada empresa (no Java, o módulo auditoria e a
// tabela auditoria.registro): quem criou, alterou ou excluiu o quê, e quando. Não tem rotas: quem mostra é o módulo
// atividade, pela api.Leitura; quem grava são os módulos donos das entidades, pela api.Trilha, na mesma transação da
// mudança.
//
// Modelagem (docs/MODELAGEM.md), tudo na partição da empresa (PK = EMPRESA#<id>):
//
//	SK = REG#<id>     um registro; o id é um UUID v7 feito do "quando", então a SK já ordena pelo tempo
//
// A lista da tela (filtros por período, usuário, entidade e ação, paginada com o total) é uma Query no intervalo de
// SK do período, com os outros filtros no DynamoDB (FilterExpression) e sem as alterações (ficam só no detalhe). A
// retenção é o TTL (expiraEm = quando + 730 dias, o modul.auditoria.retencao-em-dias do Java).
package auditoria

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "auditoria"}

// Retencao da trilha (o padrão do Java: 2 anos).
const Retencao = 730 * 24 * time.Hour

const prefixo = "REG#"

// Modulo auditoria: implementa api.Trilha e api.Leitura.
type Modulo struct {
	c       *dynamo.Cliente
	relogio relogio.Relogio
	tabela  string
}

var (
	_ api.Trilha  = (*Modulo)(nil)
	_ api.Leitura = (*Modulo)(nil)
)

// Novo cria o módulo.
func Novo(c *dynamo.Cliente, r relogio.Relogio) *Modulo {
	m := &Modulo{c: c, relogio: r}
	if c != nil {
		m.tabela = c.Tabela(Tabela.Nome)
	}
	return m
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

// Rotas não registra nenhuma (a tela é do módulo atividade).
func (m *Modulo) Rotas(*web.Roteador) {}

// item é o registro como fica no DynamoDB.
type item struct {
	PK         string   `dynamodbav:"PK"`
	SK         string   `dynamodbav:"SK"`
	ID         string   `dynamodbav:"id"`
	Quando     int64    `dynamodbav:"quando"`
	UsuarioID  string   `dynamodbav:"usuarioId,omitempty"`
	Operador   bool     `dynamodbav:"operador"`
	Modulo     string   `dynamodbav:"modulo"`
	Entidade   string   `dynamodbav:"entidade"`
	EntidadeID string   `dynamodbav:"entidadeId"`
	Acao       string   `dynamodbav:"acao"`
	Campos     []string `dynamodbav:"campos"`
	// Alteracoes em JSON ({"campo": [antes, depois]}): guarda o tipo de cada valor (número, texto, booleano).
	Alteracoes string `dynamodbav:"alteracoes,omitempty"`
	RequestID  string `dynamodbav:"requestId,omitempty"`
	ExpiraEm   int64  `dynamodbav:"expiraEm"`
}

// Itens devolve um Put por registro, para a transação de quem muda.
func (m *Modulo) Itens(registros ...api.Registro) ([]types.TransactWriteItem, error) {
	var itens []types.TransactWriteItem
	for _, r := range registros {
		if !r.Empresa.Valida() || r.Vazio() {
			continue
		}
		av, err := m.itemDo(r)
		if err != nil {
			return nil, err
		}
		itens = append(itens, types.TransactWriteItem{Put: &types.Put{
			TableName: aws.String(m.tabela), Item: av, ConditionExpression: aws.String("attribute_not_exists(PK)"),
		}})
	}
	return itens, nil
}

func (m *Modulo) itemDo(r api.Registro) (map[string]types.AttributeValue, error) {
	id, err := idDoInstante(r.Quando)
	if err != nil {
		return nil, err
	}
	campos := make([]string, 0, len(r.Alteracoes))
	pares := make(map[string][2]any, len(r.Alteracoes))
	for campo, a := range r.Alteracoes {
		campos = append(campos, campo)
		pares[campo] = [2]any{a.Antes, a.Depois}
	}
	slices.Sort(campos)
	alteracoes, err := json.Marshal(pares)
	if err != nil {
		return nil, fmt.Errorf("auditoria: alterações de %s %s: %w", r.Entidade, r.EntidadeID, err)
	}
	it := item{
		PK: dynamo.DaEmpresa(r.Empresa), SK: prefixo + id.String(), ID: id.String(), Quando: r.Quando.UnixMilli(),
		Operador: r.Operador, Modulo: r.Modulo, Entidade: r.Entidade, EntidadeID: r.EntidadeID,
		Acao: string(r.Acao), Campos: campos, Alteracoes: string(alteracoes), RequestID: r.RequestID,
		ExpiraEm: r.Quando.Add(Retencao).Unix(),
	}
	if r.UsuarioID != uuid.Nil {
		it.UsuarioID = r.UsuarioID.String()
	}
	return attributevalue.MarshalMap(it)
}

// idDoInstante é um UUID v7 (RFC 9562) com o instante dado: os 48 bits de cima são os milissegundos, então a ordem
// dos ids é a ordem do tempo. Feito à mão porque a hora vem do relógio do módulo, não do sistema.
func idDoInstante(t time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	if _, err := rand.Read(id[6:]); err != nil {
		return uuid.Nil, err
	}
	return comInstante(id, t), nil
}

// comInstante põe os milissegundos, a versão 7 e a variante no id.
func comInstante(id uuid.UUID, t time.Time) uuid.UUID {
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(max(t.UnixMilli(), 0)))
	copy(id[:6], ms[2:])
	id[6] = id[6]&0x0f | 0x70
	id[8] = id[8]&0x3f | 0x80
	return id
}

// limite é o menor (ou o maior) id possível num milissegundo: as pontas do intervalo de SK de um período.
func limite(t time.Time, maior bool) string {
	var id uuid.UUID
	if maior {
		for i := range id {
			id[i] = 0xff
		}
	}
	return prefixo + comInstante(id, t).String()
}

// Listar lê os registros do período (todas as páginas, para o total) e corta a página pedida.
func (m *Modulo) Listar(ctx context.Context, e tenant.EmpresaID, f api.Filtro, pagina, tamanho int,
	decrescente bool) (api.Pagina, error) {
	valores := map[string]types.AttributeValue{":pk": texto(dynamo.DaEmpresa(e))}
	chave := "PK = :pk AND begins_with(SK, :prefixo)"
	switch {
	case !f.De.IsZero() || !f.Ate.IsZero():
		de, ate := time.UnixMilli(0), time.UnixMilli(1<<47)
		if !f.De.IsZero() {
			de = f.De
		}
		if !f.Ate.IsZero() {
			ate = f.Ate.Add(-time.Millisecond)
		}
		if ate.Before(de) {
			return api.Pagina{Itens: []api.RegistroAuditado{}}, nil
		}
		chave = "PK = :pk AND SK BETWEEN :de AND :ate"
		valores[":de"], valores[":ate"] = texto(limite(de, false)), texto(limite(ate, true))
	default:
		valores[":prefixo"] = texto(prefixo)
	}
	nomes := map[string]string{"#acao": "acao"}
	var filtros []string
	if f.UsuarioID != uuid.Nil {
		filtros = append(filtros, "usuarioId = :usuario")
		valores[":usuario"] = texto(f.UsuarioID.String())
	}
	if f.Entidade != "" {
		filtros = append(filtros, "entidade = :entidade")
		valores[":entidade"] = texto(f.Entidade)
	}
	if f.Acao != "" {
		filtros = append(filtros, "#acao = :acao")
		valores[":acao"] = texto(string(f.Acao))
	}
	in := &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		KeyConditionExpression:    aws.String(chave),
		ExpressionAttributeValues: valores,
		ExpressionAttributeNames:  nomes,
		// Sem as alterações: a lista mostra só os nomes dos campos.
		ProjectionExpression: aws.String("id, quando, usuarioId, operador, modulo, entidade, entidadeId, #acao, campos, requestId, expiraEm"),
		ScanIndexForward:     aws.Bool(!decrescente),
	}
	// O DynamoDB Local pode não apagar o que o TTL venceu: a leitura ignora.
	filtros = append(filtros, "expiraEm > :agora")
	valores[":agora"] = &types.AttributeValueMemberN{Value: strconv.FormatInt(m.relogio.Agora().Unix(), 10)}
	in.FilterExpression = aws.String(strings.Join(filtros, " AND "))
	var todos []item
	for p := dynamodb.NewQueryPaginator(m.c.API, in); p.HasMorePages(); {
		out, err := p.NextPage(ctx)
		if err != nil {
			return api.Pagina{}, err
		}
		var lidos []item
		if err := attributevalue.UnmarshalListOfMaps(out.Items, &lidos); err != nil {
			return api.Pagina{}, err
		}
		todos = append(todos, lidos...)
	}
	total := len(todos)
	inicio := min(pagina*tamanho, total)
	fim := min(inicio+tamanho, total)
	r := api.Pagina{Itens: make([]api.RegistroAuditado, 0, fim-inicio), TotalItens: int64(total)}
	for _, it := range todos[inicio:fim] {
		reg, err := auditado(it)
		if err != nil {
			return api.Pagina{}, err
		}
		r.Itens = append(r.Itens, reg)
	}
	return r, nil
}

// Buscar lê um registro da empresa, com as alterações.
func (m *Modulo) Buscar(ctx context.Context, e tenant.EmpresaID, id uuid.UUID) (api.RegistroAuditado, bool, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela),
		Key: map[string]types.AttributeValue{
			dynamo.PK: texto(dynamo.DaEmpresa(e)), dynamo.SK: texto(prefixo + id.String()),
		},
	})
	if err != nil || out.Item == nil {
		return api.RegistroAuditado{}, false, err
	}
	var it item
	if err := attributevalue.UnmarshalMap(out.Item, &it); err != nil {
		return api.RegistroAuditado{}, false, err
	}
	reg, err := auditado(it)
	return reg, err == nil, err
}

func auditado(it item) (api.RegistroAuditado, error) {
	id, err := uuid.Parse(it.ID)
	if err != nil {
		return api.RegistroAuditado{}, fmt.Errorf("auditoria: id inválido %q: %w", it.ID, err)
	}
	r := api.RegistroAuditado{
		ID: id, Quando: time.UnixMilli(it.Quando).UTC(), Operador: it.Operador, Modulo: it.Modulo,
		Entidade: it.Entidade, EntidadeID: it.EntidadeID, Acao: api.Acao(it.Acao), Campos: it.Campos,
		RequestID: it.RequestID,
	}
	if r.Campos == nil {
		r.Campos = []string{}
	}
	if it.UsuarioID != "" {
		r.UsuarioID, _ = uuid.Parse(it.UsuarioID)
	}
	if it.Alteracoes != "" {
		var pares map[string][2]any
		dec := json.NewDecoder(strings.NewReader(it.Alteracoes))
		dec.UseNumber()
		if err := dec.Decode(&pares); err != nil {
			return api.RegistroAuditado{}, fmt.Errorf("auditoria: alterações de %s: %w", it.ID, err)
		}
		r.Alteracoes = make(map[string]api.Alteracao, len(pares))
		for campo, p := range pares {
			r.Alteracoes[campo] = api.Alteracao{Antes: p[0], Depois: p[1]}
		}
	}
	return r, nil
}

// LimparEmpresa apaga um lote da trilha da empresa (a exclusão de empresa em etapas da plataforma; no Java o
// EmpresaExcluidaListener) e diz quantos apagou (zero = acabou).
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	lote = min(max(lote, 1), 100)
	out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": texto(dynamo.DaEmpresa(e))},
		ProjectionExpression:      aws.String("PK, SK"),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(int32(lote)),
	})
	if err != nil || len(out.Items) == 0 {
		return 0, err
	}
	itens := make([]types.TransactWriteItem, 0, len(out.Items))
	for _, chave := range out.Items {
		itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chave}})
	}
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	return len(out.Items), err
}

func texto(s string) types.AttributeValue { return &types.AttributeValueMemberS{Value: s} }
