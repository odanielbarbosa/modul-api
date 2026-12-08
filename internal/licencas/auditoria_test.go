package licencas

import (
	"context"
	"reflect"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// trilhaFalsa faz o papel do módulo auditoria (que o teste não pode importar): guarda os registros e devolve, para
// cada um, um item na tabela do módulo, para o teste ver que ele entrou na mesma transação.
type trilhaFalsa struct {
	tabela    string
	mu        sync.Mutex
	registros []auditoriaapi.Registro
}

const pkDaTrilhaFalsa = "TRILHA_DE_TESTE"

func (f *trilhaFalsa) Itens(registros ...auditoriaapi.Registro) ([]types.TransactWriteItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var itens []types.TransactWriteItem
	for _, r := range registros {
		if !r.Empresa.Valida() || r.Vazio() {
			continue
		}
		f.registros = append(f.registros, r)
		itens = append(itens, types.TransactWriteItem{Put: &types.Put{
			TableName: aws.String(f.tabela),
			Item: map[string]types.AttributeValue{
				"PK": texto(pkDaTrilhaFalsa), "SK": texto(uuid.NewString()), "entidade": texto(r.Entidade),
			},
			ConditionExpression: aws.String("attribute_not_exists(PK)"),
		}})
	}
	return itens, nil
}

// tirar devolve os registros guardados até aqui e esvazia a lista.
func (f *trilhaFalsa) tirar() []auditoriaapi.Registro {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.registros
	f.registros = nil
	return r
}

// gravados conta os itens da trilha falsa que chegaram ao banco.
func (a *ambiente) gravados() int32 {
	a.t.Helper()
	out, err := a.m.s.c.API.Query(context.Background(), &dynamodb.QueryInput{
		TableName: aws.String(a.trilha.tabela), KeyConditionExpression: aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": texto(pkDaTrilhaFalsa)},
		ConsistentRead:            aws.Bool(true), Select: types.SelectCount,
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return out.Count
}

// umRegistro exige exatamente um registro novo, da entidade, ação e id, com essas alterações.
func (a *ambiente) umRegistro(empresa uuid.UUID, entidade, id string, acao auditoriaapi.Acao, alteracoes map[string]auditoriaapi.Alteracao) auditoriaapi.Registro {
	a.t.Helper()
	regs := a.trilha.tirar()
	if len(regs) != 1 {
		a.t.Fatalf("esperava 1 registro, veio %d: %+v", len(regs), regs)
	}
	r := regs[0]
	if r.Empresa.UUID() != empresa || r.Modulo != "contratolicenca" || r.Entidade != entidade || r.EntidadeID != id ||
		r.Acao != acao {
		a.t.Fatalf("registro: %+v", r)
	}
	if !reflect.DeepEqual(r.Alteracoes, alteracoes) {
		a.t.Fatalf("alterações: %+v (esperado %+v)", r.Alteracoes, alteracoes)
	}
	return r
}

type alt = auditoriaapi.Alteracao

// Conceder, suspender e renovar licença pelo operador vão para a trilha da empresa (AtividadeTest do Java).
func TestAuditoriaDasLicencas(t *testing.T) {
	a := montar(t)
	caminho := a.licencas(a.empresaA)

	a.exigir(a.chamar("POST", caminho, a.operador, `{"modulo":"COGNITIVO","validade":"2027-06-30"}`), 200, "")
	r := a.umRegistro(a.empresaA, "licenca", "COGNITIVO", auditoriaapi.Criou, map[string]alt{
		"modulo": {Depois: "COGNITIVO"}, "status": {Depois: "ATIVA"}, "validade": {Depois: "2027-06-30"},
	})
	if !r.Operador || r.UsuarioID == uuid.Nil {
		t.Fatalf("quem: %+v", r)
	}
	if n := a.gravados(); n != 1 {
		t.Fatalf("itens da trilha gravados: %d", n)
	}

	a.exigir(a.chamar("POST", caminho+"/COGNITIVO/suspender", a.operador, ""), 200, "")
	a.umRegistro(a.empresaA, "licenca", "COGNITIVO", auditoriaapi.Alterou, map[string]alt{
		"status": {Antes: "ATIVA", Depois: "SUSPENSA"},
	})

	// Renovar: volta a ATIVA e troca a validade.
	a.exigir(a.chamar("POST", caminho, a.operador, `{"modulo":"COGNITIVO","validade":"2028-01-31"}`), 200, "")
	a.umRegistro(a.empresaA, "licenca", "COGNITIVO", auditoriaapi.Alterou, map[string]alt{
		"status": {Antes: "SUSPENSA", Depois: "ATIVA"}, "validade": {Antes: "2027-06-30", Depois: "2028-01-31"},
	})
	// Sem validade: a validade deixa de existir.
	a.exigir(a.chamar("POST", caminho, a.operador, `{"modulo":"COGNITIVO"}`), 200, "")
	a.umRegistro(a.empresaA, "licenca", "COGNITIVO", auditoriaapi.Alterou, map[string]alt{
		"validade": {Antes: "2028-01-31"},
	})

	// Nada mudou (reativar a ativa, conceder igual): nada na trilha, como o UPDATE sem mudança do Java.
	a.exigir(a.chamar("POST", caminho+"/COGNITIVO/reativar", a.operador, ""), 200, "")
	a.exigir(a.chamar("POST", caminho, a.operador, `{"modulo":"COGNITIVO"}`), 200, "")
	if regs := a.trilha.tirar(); len(regs) != 0 {
		t.Fatalf("registro sem mudança: %+v", regs)
	}
	// Recusado: nada na trilha.
	a.erro(a.chamar("POST", caminho+"/LEADS/suspender", a.operador, ""), 404, "CONTRATO_LICENCA.LICENCA_NAO_ENCONTRADA")
	if regs := a.trilha.tirar(); len(regs) != 0 {
		t.Fatalf("registro de pedido recusado: %+v", regs)
	}
	if n := a.gravados(); n != 4 {
		t.Fatalf("itens da trilha gravados: %d", n)
	}
}

// Atribuir, trocar e tirar o plano da empresa: entidade plano_empresa, id = a empresa, campo planoId.
func TestAuditoriaDoPlanoDaEmpresa(t *testing.T) {
	a := montar(t)
	basico := a.criarPlano(`{"codigo":"BASICO","nome":"Básico","modulos":["COGNITIVO"]}`)
	avancado := a.criarPlano(`{"codigo":"AVANCADO","nome":"Avançado","modulos":["LEADS"]}`)
	a.trilha.tirar() // plano é da plataforma, sem empresa: a trilha não grava (como no Java)
	caminho := "/empresas/" + a.empresaA.String() + "/plano"
	id := a.empresaA.String()

	a.exigir(a.chamar("PUT", caminho, a.operador, `{"planoId":"`+basico.ID+`"}`), 200, "")
	a.umRegistro(a.empresaA, "plano_empresa", id, auditoriaapi.Criou, map[string]alt{"planoId": {Depois: basico.ID}})

	a.exigir(a.chamar("PUT", caminho, a.operador, `{"planoId":"`+avancado.ID+`"}`), 200, "")
	r := a.umRegistro(a.empresaA, "plano_empresa", id, auditoriaapi.Alterou,
		map[string]alt{"planoId": {Antes: basico.ID, Depois: avancado.ID}})
	if !r.Operador {
		t.Fatalf("operador: %+v", r)
	}

	a.exigir(a.chamar("PUT", caminho, a.operador, `{"planoId":"`+avancado.ID+`"}`), 200, "")
	if regs := a.trilha.tirar(); len(regs) != 0 {
		t.Fatalf("registro sem mudança: %+v", regs)
	}

	a.exigir(a.chamar("DELETE", caminho, a.operador, ""), 204, "")
	a.umRegistro(a.empresaA, "plano_empresa", id, auditoriaapi.Excluiu, map[string]alt{"planoId": {Antes: avancado.ID}})
	if n := a.gravados(); n != 3 {
		t.Fatalf("itens da trilha gravados: %d", n)
	}
}

// Empresa nova: o contrato, as licenças e o plano padrão vão para a trilha, com os itens no fim da lista.
func TestAuditoriaDaEmpresaNova(t *testing.T) {
	a := montar(t)
	ctx := context.Background()
	padrao := a.criarPlano(`{"codigo":"INICIAL","nome":"Inicial","modulos":["LEADS"],"padrao":true}`)
	a.trilha.tirar()

	e := tenant.ParaOperador(uuid.New())
	nova, err := a.m.ItensDoCadastro(ctx, e, []string{"COGNITIVO"}, "2099-01-31")
	if err != nil {
		t.Fatal(err)
	}
	regs := a.trilha.tirar()
	if len(regs) != 3 {
		t.Fatalf("registros: %+v", regs)
	}
	contratoID := regs[0].EntidadeID
	if regs[0].Entidade != "contrato" || regs[0].Acao != auditoriaapi.Criou || !reflect.DeepEqual(regs[0].Alteracoes,
		map[string]alt{"status": {Depois: "ATIVO"}, "inicioVigencia": {Depois: "2026-12-07"}, "fimVigencia": {Depois: "2099-01-31"}}) {
		t.Fatalf("contrato: %+v", regs[0])
	}
	if regs[1].Entidade != "licenca" || regs[1].EntidadeID != "COGNITIVO" || regs[1].Acao != auditoriaapi.Criou ||
		regs[1].Alteracoes["contratoId"] != (alt{Depois: contratoID}) {
		t.Fatalf("licença: %+v", regs[1])
	}
	if regs[2].Entidade != "plano_empresa" || regs[2].EntidadeID != e.String() ||
		regs[2].Alteracoes["planoId"] != (alt{Depois: padrao.ID}) {
		t.Fatalf("plano da empresa: %+v", regs[2])
	}
	for _, r := range regs {
		if r.Empresa != e || r.Operador || r.UsuarioID != uuid.Nil {
			t.Fatalf("registro sem usuário da empresa nova: %+v", r)
		}
	}
	// Os itens da trilha vêm no fim: contratação, contrato, conferência do plano e então os 3 da trilha.
	if len(nova.Itens) != 6 || nova.Itens[0].Put == nil || nova.Itens[2].ConditionCheck == nil {
		t.Fatalf("itens: %d", len(nova.Itens))
	}
	for _, it := range nova.Itens[3:] {
		if it.Put == nil || it.Put.Item["PK"].(*types.AttributeValueMemberS).Value != pkDaTrilhaFalsa {
			t.Fatalf("item da trilha fora do fim: %+v", it)
		}
	}
	if _, err := a.m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: nova.Itens}); err != nil {
		t.Fatal(err)
	}
	if n := a.gravados(); n != 3 {
		t.Fatalf("itens da trilha gravados: %d", n)
	}

	// Setup com os módulos informados: contrato e licenças, sem plano.
	outra := tenant.ParaOperador(uuid.New())
	if _, err := a.m.ItensDaEmpresaNova(ctx, outra, []string{"COGNITIVO", "LEADS"}); err != nil {
		t.Fatal(err)
	}
	var entidades []string
	for _, r := range a.trilha.tirar() {
		entidades = append(entidades, r.Entidade+":"+r.EntidadeID)
	}
	if len(entidades) != 3 || entidades[1] != "licenca:COGNITIVO" || entidades[2] != "licenca:LEADS" {
		t.Fatalf("registros do setup: %v", entidades)
	}
}

// Sem a trilha (Deps.Auditoria nil), nada muda: Desligada.
func TestSemAuditoria(t *testing.T) {
	a := montar(t)
	m, err := Novo(Deps{Dynamo: a.m.s.c, Relogio: a.relogio}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.trilha.(auditoriaapi.Desligada); !ok {
		t.Fatalf("trilha: %T", m.trilha)
	}
}
