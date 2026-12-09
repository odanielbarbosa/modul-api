package financeiro

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

type contaDeTeste struct {
	ID           string  `json:"id"`
	Nome         string  `json:"nome"`
	Tipo         string  `json:"tipo"`
	Banco        *string `json:"banco"`
	SaldoInicial float64 `json:"saldoInicial"`
	Entradas     float64 `json:"entradas"`
	Saidas       float64 `json:"saidas"`
	SaldoAtual   float64 `json:"saldoAtual"`
	Movimentos   int64   `json:"movimentos"`
	Ativa        bool    `json:"ativa"`
	Versao       int64   `json:"versao"`
}

func (a *ambiente) criarConta(token, corpo string) contaDeTeste {
	a.t.Helper()
	var c contaDeTeste
	a.ok(201, token, "POST", "/contas-bancarias", corpo, &c)
	return c
}

func (a *ambiente) conta(token, id string) contaDeTeste {
	a.t.Helper()
	var c contaDeTeste
	a.ok(200, token, "GET", "/contas-bancarias/"+id, "", &c)
	return c
}

func TestContasBancariasCadastro(t *testing.T) {
	a := montar(t, nil)
	rec := a.ok(201, a.a, "POST", "/contas-bancarias", `{"nome":"  Banco   do Brasil ","tipo":"conta_corrente",`+
		`"banco":"BB","saldoInicial":"1500.50"}`, nil)
	id := uuidNoTexto.FindString(rec.Body.String())
	esperado := `{"id":"` + id + `","nome":"Banco do Brasil","tipo":"CONTA_CORRENTE","banco":"BB",` +
		`"saldoInicial":1500.50,"entradas":0.00,"saidas":0.00,"saldoAtual":1500.50,"movimentos":0,"ativa":true,"versao":0}`
	if corpo(rec) != esperado {
		t.Fatalf("criar:\n%s\n%s", rec.Body.String(), esperado)
	}
	caixa := a.criarConta(a.a, `{"nome":"Caixa","tipo":"CAIXA"}`)
	if caixa.SaldoInicial != 0 || caixa.Tipo != Caixa {
		t.Fatalf("sem saldo inicial = zero: %+v", caixa)
	}
	// saldo inicial negativo vale (conta no cheque especial)
	a.criarConta(a.a, `{"nome":"Itaú","saldoInicial":-200}`)

	a.erro(409, "GESTAO_FINANCEIRA.CONTA_BANCARIA_JA_EXISTE", a.a, "POST", "/contas-bancarias", `{"nome":"banco do brasil"}`)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/contas-bancarias", `{"nome":""}`)
	a.erro(422, "GESTAO_FINANCEIRA.DADOS_INVALIDOS", a.a, "POST", "/contas-bancarias", `{"nome":"X","tipo":"CARTAO"}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/contas-bancarias", `{"nome":"Y"}`)

	// lista em ordem de nome; a outra empresa não vê
	var lista []contaDeTeste
	a.ok(200, a.leitor, "GET", "/contas-bancarias", "", &lista)
	if len(lista) != 3 || lista[0].Nome != "Banco do Brasil" || lista[1].Nome != "Caixa" || lista[2].SaldoAtual != -200 {
		t.Fatalf("lista: %+v", lista)
	}
	var daB []contaDeTeste
	a.ok(200, a.b, "GET", "/contas-bancarias", "", &daB)
	if len(daB) != 0 {
		t.Fatalf("isolamento: %+v", daB)
	}
	a.erro(404, "GESTAO_FINANCEIRA.CONTA_BANCARIA_NAO_ENCONTRADA", a.b, "GET", "/contas-bancarias/"+id, "")

	// editar: versão, nome único, desativar some do ativas=true
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/contas-bancarias/"+caixa.ID, `{"nome":"Caixa","versao":7}`)
	a.erro(409, "GESTAO_FINANCEIRA.CONTA_BANCARIA_JA_EXISTE", a.a, "PUT", "/contas-bancarias/"+caixa.ID, `{"nome":"Itaú","versao":0}`)
	var editada contaDeTeste
	a.ok(200, a.a, "PUT", "/contas-bancarias/"+caixa.ID, `{"nome":"Caixa da obra","tipo":"CAIXA","saldoInicial":50,"ativa":false,"versao":0}`, &editada)
	if editada.Nome != "Caixa da obra" || editada.Ativa || editada.SaldoAtual != 50 || editada.Versao != 1 {
		t.Fatalf("editar: %+v", editada)
	}
	a.criarConta(a.a, `{"nome":"Caixa"}`) // o nome antigo ficou livre
	var ativas []contaDeTeste
	a.ok(200, a.a, "GET", "/contas-bancarias?ativas=true", "", &ativas)
	for _, c := range ativas {
		if c.ID == caixa.ID {
			t.Fatalf("inativa na lista de ativas: %+v", ativas)
		}
	}

	// excluir sem movimentos
	a.ok(204, a.a, "DELETE", "/contas-bancarias/"+caixa.ID, "", nil)
	a.erro(404, "GESTAO_FINANCEIRA.CONTA_BANCARIA_NAO_ENCONTRADA", a.a, "DELETE", "/contas-bancarias/"+caixa.ID, "")
}

func TestPagarNumaContaBancariaMexeNoSaldo(t *testing.T) {
	a := montar(t, nil)
	banco := a.criarConta(a.a, `{"nome":"Banco","saldoInicial":1000}`)
	despesa := a.lancar(a.a, `{"tipo":"DESPESA","valor":300,"descricao":"Cimento","categoria":"Material","dataVencimento":"2026-12-10"}`)
	receita := a.lancar(a.a, `{"tipo":"RECEITA","valor":2000,"descricao":"Medição","categoria":"Medição","dataVencimento":"2026-12-10"}`)
	sem := a.lancar(a.a, `{"tipo":"DESPESA","valor":5,"descricao":"Café","categoria":"Outros","dataVencimento":"2026-12-10"}`)

	rec := a.ok(200, a.a, "POST", "/lancamentos/"+despesa.ID+"/pagar", `{"contaBancariaId":"`+banco.ID+`"}`, nil)
	if !strings.Contains(rec.Body.String(), `"contaBancariaId":"`+banco.ID+`"`) {
		t.Fatalf("pagar: %s", rec.Body.String())
	}
	a.ok(200, a.a, "POST", "/lancamentos/"+receita.ID+"/pagar", `{"dataPagamento":"2026-12-06","contaBancariaId":"`+banco.ID+`"}`, nil)
	a.ok(200, a.a, "POST", "/lancamentos/"+sem.ID+"/pagar", "", nil) // sem conta: não mexe em saldo

	c := a.conta(a.a, banco.ID)
	if c.Entradas != 2000 || c.Saidas != 300 || c.SaldoAtual != 2700 || c.Movimentos != 2 {
		t.Fatalf("saldo: %+v", c)
	}
	// filtro da lista de contas pelo caixa ou banco
	rec = a.ok(200, a.a, "GET", "/lancamentos?contaBancariaId="+banco.ID, "", nil)
	if strings.Count(rec.Body.String(), `"contaBancariaId":"`+banco.ID+`"`) != 2 || strings.Contains(rec.Body.String(), "Café") {
		t.Fatalf("filtro: %s", rec.Body.String())
	}
	// com movimentos não exclui
	a.erro(409, "GESTAO_FINANCEIRA.CONTA_BANCARIA_EM_USO", a.a, "DELETE", "/contas-bancarias/"+banco.ID, "")

	// conta de outra empresa, inexistente ou inativa: recusa sem pagar
	outro := a.lancar(a.a, `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"Outros","dataVencimento":"2026-12-10"}`)
	daB := a.criarConta(a.b, `{"nome":"Banco B"}`)
	a.erro(404, "GESTAO_FINANCEIRA.CONTA_BANCARIA_NAO_ENCONTRADA", a.a, "POST", "/lancamentos/"+outro.ID+"/pagar", `{"contaBancariaId":"`+daB.ID+`"}`)
	inativa := a.criarConta(a.a, `{"nome":"Velha"}`)
	a.ok(200, a.a, "PUT", "/contas-bancarias/"+inativa.ID, `{"nome":"Velha","ativa":false,"versao":0}`, nil)
	a.erro(422, "GESTAO_FINANCEIRA.CONTA_BANCARIA_INATIVA", a.a, "POST", "/lancamentos/"+outro.ID+"/pagar", `{"contaBancariaId":"`+inativa.ID+`"}`)
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "POST", "/lancamentos/"+outro.ID+"/pagar", `{"contaBancariaId":"x"}`)
	rec = a.ok(200, a.a, "GET", "/lancamentos?situacao=PENDENTE", "", nil)
	if !strings.Contains(rec.Body.String(), outro.ID) {
		t.Fatalf("a conta recusada continua pendente: %s", rec.Body.String())
	}
}

func TestTransferencias(t *testing.T) {
	a := montar(t, nil)
	banco := a.criarConta(a.a, `{"nome":"Banco","saldoInicial":1000}`)
	caixa := a.criarConta(a.a, `{"nome":"Caixa","tipo":"CAIXA"}`)

	rec := a.ok(201, a.a, "POST", "/transferencias", `{"origemId":"`+banco.ID+`","destinoId":"`+caixa.ID+`",`+
		`"valor":"250.40","data":"2026-12-05","descricao":" Saque "}`, nil)
	id := uuidNoTexto.FindString(rec.Body.String())
	esperado := `{"id":"` + id + `","origemId":"` + banco.ID + `","destinoId":"` + caixa.ID + `","valor":250.40,` +
		`"data":"2026-12-05","descricao":"Saque","criadoEm":"2026-12-07T12:00:00Z"}`
	if corpo(rec) != esperado {
		t.Fatalf("transferir:\n%s\n%s", rec.Body.String(), esperado)
	}
	// sem data = hoje
	a.ok(201, a.a, "POST", "/transferencias", `{"origemId":"`+caixa.ID+`","destinoId":"`+banco.ID+`","valor":50}`, nil)

	if b, c := a.conta(a.a, banco.ID), a.conta(a.a, caixa.ID); b.SaldoAtual != 799.6 || c.SaldoAtual != 200.4 ||
		b.Movimentos != 2 || c.Movimentos != 2 {
		t.Fatalf("saldos: %+v %+v", b, c)
	}
	var lista []respostaDaTransferenciaDeTeste
	a.ok(200, a.leitor, "GET", "/transferencias?contaBancariaId="+caixa.ID, "", &lista)
	if len(lista) != 2 || lista[0].Data != "2026-12-07" || lista[1].ID != id {
		t.Fatalf("lista: %+v", lista)
	}

	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/transferencias", `{"valor":0}`)
	for campo, msg := range map[string]string{"valor": "valor deve ser maior que zero", "origemId": "de onde sai é obrigatório",
		"destinoId": "para onde vai é obrigatório"} {
		if !temCampo(p, campo, msg) {
			t.Fatalf("falta %s: %+v", campo, p)
		}
	}
	a.erro(422, "GESTAO_FINANCEIRA.TRANSFERENCIA_MESMA_CONTA", a.a, "POST", "/transferencias",
		`{"origemId":"`+banco.ID+`","destinoId":"`+banco.ID+`","valor":1}`)
	a.erro(404, "GESTAO_FINANCEIRA.CONTA_BANCARIA_NAO_ENCONTRADA", a.a, "POST", "/transferencias",
		`{"origemId":"`+banco.ID+`","destinoId":"`+uuid.NewString()+`","valor":1}`)

	// excluir desfaz nos dois saldos
	a.ok(204, a.a, "DELETE", "/transferencias/"+id, "", nil)
	if b := a.conta(a.a, banco.ID); b.SaldoAtual != 1050 || b.Movimentos != 1 {
		t.Fatalf("depois de excluir: %+v", b)
	}
	a.erro(404, "GESTAO_FINANCEIRA.TRANSFERENCIA_NAO_ENCONTRADA", a.a, "DELETE", "/transferencias/"+id, "")
	a.erro(404, "GESTAO_FINANCEIRA.TRANSFERENCIA_NAO_ENCONTRADA", a.b, "DELETE", "/transferencias/"+uuid.NewString(), "")
}

type respostaDaTransferenciaDeTeste struct {
	ID   string `json:"id"`
	Data string `json:"data"`
}

func TestConferenciaDosSaldosDasContas(t *testing.T) {
	a := montar(t, nil)
	banco := a.criarConta(a.a, `{"nome":"Banco","saldoInicial":100}`)
	caixa := a.criarConta(a.a, `{"nome":"Caixa"}`)
	l := a.lancar(a.a, `{"tipo":"DESPESA","valor":30,"descricao":"x","categoria":"c","dataVencimento":"2026-12-10"}`)
	a.ok(200, a.a, "POST", "/lancamentos/"+l.ID+"/pagar", `{"contaBancariaId":"`+banco.ID+`"}`, nil)
	a.ok(201, a.a, "POST", "/transferencias", `{"origemId":"`+banco.ID+`","destinoId":"`+caixa.ID+`","valor":20}`, nil)
	ctx := context.Background()
	if n, err := a.m.ConferirResumos(ctx); err != nil || n != 0 {
		t.Fatalf("sem divergência (lançamento e transferência contam): %d %v", n, err)
	}
	e := tenant.DaRotina(a.empresaA)
	_, err := a.m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(a.m.tabela), Key: a.m.chave(e, skResumoDaConta(banco.ID)),
		UpdateExpression:          aws.String("SET saidas = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":v": n(1)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := a.m.ConferirResumos(ctx); err != nil || n != 1 {
		t.Fatalf("corrigir: %d %v", n, err)
	}
	if b := a.conta(a.a, banco.ID); b.SaldoAtual != 50 || b.Saidas != 50 {
		t.Fatalf("saldo corrigido: %+v", b)
	}
}
