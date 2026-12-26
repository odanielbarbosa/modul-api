package comercial

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
)

// trilhaFalsa grava cada registro como um item da própria tabela do módulo (PK = TESTE#AUDITORIA), na transação de
// quem muda: o que a transação não gravou não aparece em registros.
type trilhaFalsa struct {
	c      *dynamo.Cliente
	tabela string
	ordem  atomic.Int64
}

func (f *trilhaFalsa) Itens(registros ...auditoriaapi.Registro) ([]types.TransactWriteItem, error) {
	var itens []types.TransactWriteItem
	for _, r := range registros {
		if !r.Empresa.Valida() || r.Vazio() {
			continue
		}
		b, err := json.Marshal(r)
		if err != nil {
			return nil, err
		}
		itens = append(itens, types.TransactWriteItem{Put: &types.Put{TableName: aws.String(f.tabela),
			Item: map[string]types.AttributeValue{
				dynamo.PK: s(dynamo.Global("TESTE", "AUDITORIA")), dynamo.SK: s(uuid.NewString()),
				"registro": s(string(b)), "empresa": s(r.Empresa.String()), "ordem": n(f.ordem.Add(1)),
			}}})
	}
	return itens, nil
}

// registroLido é o Registro gravado (os valores das alterações voltam do JSON).
type registroLido struct {
	Empresa    string `json:"-"`
	UsuarioID  uuid.UUID
	Modulo     string
	Entidade   string
	EntidadeID string
	Acao       auditoriaapi.Acao
	Alteracoes map[string]struct{ Antes, Depois any }
}

// registros gravados de verdade, na ordem de gravação.
func (f *trilhaFalsa) registros(t *testing.T) []registroLido {
	t.Helper()
	out, err := f.c.API.Query(context.Background(), &dynamodb.QueryInput{
		TableName: aws.String(f.tabela), KeyConditionExpression: aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(dynamo.Global("TESTE", "AUDITORIA"))},
		ConsistentRead:            aws.Bool(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	type lido struct {
		ordem string
		r     registroLido
	}
	var lidos []lido
	for _, item := range out.Items {
		var r registroLido
		dec := json.NewDecoder(strings.NewReader(item["registro"].(*types.AttributeValueMemberS).Value))
		dec.UseNumber() // 4202404 continua 4202404
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		r.Empresa = item["empresa"].(*types.AttributeValueMemberS).Value
		lidos = append(lidos, lido{fmt.Sprintf("%020s", item["ordem"].(*types.AttributeValueMemberN).Value), r})
	}
	sort.SliceStable(lidos, func(i, j int) bool { return lidos[i].ordem < lidos[j].ordem })
	var r []registroLido
	for _, l := range lidos {
		r = append(r, l.r)
	}
	return r
}

// campos do registro, em ordem.
func (r registroLido) campos() []string {
	var c []string
	for k := range r.Alteracoes {
		c = append(c, k)
	}
	sort.Strings(c)
	return c
}

func (r registroLido) valor(campo string) string {
	a := r.Alteracoes[campo]
	return fmt.Sprint(a.Antes, " → ", a.Depois)
}

func TestTrilhaDeAuditoria(t *testing.T) {
	a := montar(t, Config{})
	l := a.adicionar(a.a, cnpj1)
	regs := a.trilha.registros(t)
	if len(regs) != 1 {
		t.Fatalf("adicionar: %+v", regs)
	}
	criou := regs[0]
	if criou.Modulo != "comercial" || criou.Entidade != "lead" || criou.EntidadeID != l.ID ||
		criou.Acao != auditoriaapi.Criou || criou.UsuarioID != a.usuarioA || criou.Empresa != a.empresaA.String() {
		t.Fatalf("criou: %+v", criou)
	}
	if fmt.Sprint(criou.campos()) != "[ativa cnaeCodigo cnpj dataAbertura etapa municipio municipioIbge nomeFantasia origem "+
		"razaoSocial uf]" {
		t.Fatalf("campos da criação: %v", criou.campos())
	}
	for campo, esperado := range map[string]string{
		"etapa": "<nil> → NOVO", "razaoSocial": "<nil> → PADARIA BOM PAO LTDA", "municipioIbge": "<nil> → 4202404",
		"cnpj": "<nil> → 114*********61", "ativa": "<nil> → true",
	} {
		if v := criou.valor(campo); v != esperado {
			t.Fatalf("%s: %q, esperava %q", campo, v, esperado)
		}
	}

	// Alterar: só o que mudou; com versão velha (409) nada vai para a trilha.
	a.ok(200, a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"contatado","anotacoes":"Ligar","versao":0}`, nil)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"cliente","versao":0}`)
	regs = a.trilha.registros(t)
	if len(regs) != 2 {
		t.Fatalf("alterar: %+v", regs)
	}
	alterou := regs[1]
	if alterou.Acao != auditoriaapi.Alterou || alterou.EntidadeID != l.ID || alterou.UsuarioID != a.usuarioA ||
		fmt.Sprint(alterou.campos()) != "[anotacoes etapa]" || alterou.valor("etapa") != "NOVO → CONTATADO" ||
		alterou.valor("anotacoes") != "<nil> → Ligar" {
		t.Fatalf("alterou: %+v", alterou)
	}

	// Interação que muda o funil: a interação e o lead, na mesma transação.
	caminho := "/empresas/" + l.ID + "/interacoes"
	var i interacaoJSON
	a.ok(201, a.a, "POST", caminho, `{"tipo":"ligacao","texto":" Pediu proposta ","dataHora":"2026-12-06T10:00:00-03:00",`+
		`"etapa":"interessado"}`, &i)
	regs = a.trilha.registros(t)
	if len(regs) != 4 {
		t.Fatalf("interação: %+v", regs)
	}
	if r := regs[2]; r.Entidade != "lead" || r.Acao != auditoriaapi.Alterou ||
		fmt.Sprint(r.campos()) != "[etapa]" || r.valor("etapa") != "CONTATADO → INTERESSADO" {
		t.Fatalf("lead pela interação: %+v", r)
	}
	interacao := regs[3]
	if interacao.Entidade != "interacao" || interacao.EntidadeID != i.ID || interacao.Acao != auditoriaapi.Criou ||
		interacao.UsuarioID != a.usuarioA ||
		fmt.Sprint(interacao.campos()) != "[autorId autorNome dataHora leadId texto tipo]" ||
		interacao.valor("dataHora") != "<nil> → 2026-12-06T13:00:00Z" || interacao.valor("tipo") != "<nil> → LIGACAO" ||
		interacao.valor("texto") != "<nil> → Pediu proposta" || interacao.valor("autorNome") != "<nil> → Ana Souza" ||
		interacao.valor("autorId") != "<nil> → "+a.usuarioA.String() {
		t.Fatalf("interação: %+v", interacao)
	}

	// Interação sem mudar o funil: só ela.
	a.ok(201, a.a, "POST", caminho, `{"tipo":"NOTA","texto":"x"}`, nil)
	if regs = a.trilha.registros(t); len(regs) != 5 || regs[4].Entidade != "interacao" {
		t.Fatalf("nota: %+v", regs)
	}

	// Excluir a interação (de outra empresa: 404 e nada na trilha) e o lead.
	a.erro(404, "COMERCIAL.INTERACAO_NAO_ENCONTRADA", a.b, "DELETE", caminho+"/"+i.ID, "")
	a.ok(204, a.a, "DELETE", caminho+"/"+i.ID, "", nil)
	a.ok(204, a.a, "DELETE", "/empresas/"+l.ID, "", nil)
	regs = a.trilha.registros(t)
	if len(regs) != 7 {
		t.Fatalf("excluir: %+v", regs)
	}
	if r := regs[5]; r.Entidade != "interacao" || r.Acao != auditoriaapi.Excluiu || r.EntidadeID != i.ID ||
		r.valor("texto") != "Pediu proposta → <nil>" {
		t.Fatalf("excluiu a interação: %+v", r)
	}
	if r := regs[6]; r.Entidade != "lead" || r.Acao != auditoriaapi.Excluiu || r.EntidadeID != l.ID ||
		r.UsuarioID != a.usuarioA || r.valor("etapa") != "INTERESSADO → <nil>" {
		t.Fatalf("excluiu o lead: %+v", r)
	}
}
