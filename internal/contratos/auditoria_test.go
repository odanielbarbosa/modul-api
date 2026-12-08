package contratos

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
	a := montar(t, nil)
	c := a.criar(a.a, corpoCompleto)
	regs := a.trilha.registros(t)
	if len(regs) != 1 {
		t.Fatalf("criar: %+v", regs)
	}
	criou := regs[0]
	if criou.Modulo != "contratos" || criou.Entidade != "contrato" || criou.EntidadeID != c.ID ||
		criou.Acao != auditoriaapi.Criou || criou.UsuarioID != a.usuarioA || criou.Empresa != a.empresaA.String() {
		t.Fatalf("criou: %+v", criou)
	}
	if fmt.Sprint(criou.campos()) != "[dataFim dataInicio diasDeAviso emailDeAviso indiceDeReajuste inicioDoAviso "+
		"mesesDeRenovacao numero parteDocumento parteEmail parteNome periodicidade renovacaoAutomatica tipo titulo valor]" {
		t.Fatalf("campos da criação: %v", criou.campos())
	}
	for campo, esperado := range map[string]string{
		"titulo": "<nil> → Locação de andaime", "valor": "<nil> → 1500.00", "dataFim": "<nil> → 2027-01-09",
		"inicioDoAviso": "<nil> → 2026-11-25", "parteEmail": "<nil> → c***@silva.com",
		"parteDocumento": "<nil> → 112*********81", "renovacaoAutomatica": "<nil> → true",
	} {
		if v := criou.valor(campo); v != esperado {
			t.Fatalf("%s: %q, esperava %q", campo, v, esperado)
		}
	}

	// Alterar: só o que mudou; com versão velha (409) nada vai para a trilha.
	a.ok(200, a.a, "PUT", "/"+c.ID, `{"tipo":"fornecedor","titulo":"Andaime novo","parte":{"nome":" Andaimes Silva ",`+
		`"documento":"11.222.333/0001-81","email":" Contato@Silva.com "},"valor":1500,"periodicidade":"mensal",`+
		`"dataInicio":"2026-01-10","dataFim":"2027-01-09","renovacaoAutomatica":true,"mesesDeRenovacao":12,`+
		`"indiceDeReajuste":"ipca","diasDeAviso":45,"emailDeAviso":"Financeiro@Empresa.com","versao":0}`, nil)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/"+c.ID, `{"tipo":"cliente","titulo":"x","parte":{"nome":"y"},`+
		`"dataInicio":"2026-01-10","versao":0}`)
	regs = a.trilha.registros(t)
	if len(regs) != 2 {
		t.Fatalf("alterar: %+v", regs)
	}
	alterou := regs[1]
	if alterou.Acao != auditoriaapi.Alterou || alterou.Entidade != "contrato" || alterou.UsuarioID != a.usuarioA ||
		fmt.Sprint(alterou.campos()) != "[titulo]" || alterou.valor("titulo") != "Locação de andaime → Andaime novo" {
		t.Fatalf("alterou: %+v", alterou)
	}

	// Renovar: o contrato e a alteração do histórico, na mesma transação.
	a.ok(200, a.a, "POST", "/"+c.ID+"/renovar", `{"novaDataFim":"2028-01-09","versao":1}`, nil)
	regs = a.trilha.registros(t)
	if len(regs) != 4 {
		t.Fatalf("renovar: %+v", regs)
	}
	entidades := map[string]registroLido{regs[2].Entidade: regs[2], regs[3].Entidade: regs[3]}
	if r := entidades["contrato"]; r.Acao != auditoriaapi.Alterou || r.valor("dataFim") != "2027-01-09 → 2028-01-09" {
		t.Fatalf("renovou o contrato: %+v", r)
	}
	if r := entidades["alteracao"]; r.Acao != auditoriaapi.Criou || r.valor("tipo") != "<nil> → RENOVACAO" ||
		r.valor("contratoId") != "<nil> → "+c.ID || r.valor("usuarioNome") != "<nil> → Ana Souza" {
		t.Fatalf("alteração do histórico: %+v", r)
	}

	// Excluir: só o contrato (o histórico sai em lote).
	a.ok(204, a.a, "DELETE", "/"+c.ID, "", nil)
	regs = a.trilha.registros(t)
	if len(regs) != 5 {
		t.Fatalf("excluir: %+v", regs)
	}
	excluiu := regs[4]
	if excluiu.Acao != auditoriaapi.Excluiu || excluiu.EntidadeID != c.ID || excluiu.UsuarioID != a.usuarioA ||
		excluiu.valor("titulo") != "Andaime novo → <nil>" || excluiu.valor("dataFim") != "2028-01-09 → <nil>" {
		t.Fatalf("excluiu: %+v", excluiu)
	}
}

func TestTrilhaDaRotinaSemUsuario(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"Locação","parte":{"nome":"P"},"dataInicio":"2025-12-02",`+
		`"dataFim":"2026-12-01","renovacaoAutomatica":true,"mesesDeRenovacao":12}`)
	if _, err := a.m.ProcessarVencimentos(context.Background()); err != nil {
		t.Fatal(err)
	}
	regs := a.trilha.registros(t)
	if len(regs) != 3 {
		t.Fatalf("rotina: %+v", regs)
	}
	for _, r := range regs[1:] {
		if r.UsuarioID != uuid.Nil {
			t.Fatalf("rotina com usuário: %+v", r)
		}
	}
	entidades := map[string]registroLido{regs[1].Entidade: regs[1], regs[2].Entidade: regs[2]}
	if r := entidades["contrato"]; r.EntidadeID != c.ID || r.valor("dataFim") != "2026-12-01 → 2027-12-01" {
		t.Fatalf("renovação automática: %+v", r)
	}
	r := entidades["alteracao"]
	if _, temAutor := r.Alteracoes["usuarioId"]; r.Acao != auditoriaapi.Criou || temAutor ||
		r.valor("tipo") != "<nil> → RENOVACAO" {
		t.Fatalf("alteração da rotina (sem autor): %+v", r)
	}
}
