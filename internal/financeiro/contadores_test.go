package financeiro

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

func TestContadorAConciliar(t *testing.T) {
	a := montar(t, nil)
	aConciliar := func() int64 {
		t.Helper()
		var r struct {
			Total int64 `json:"total"`
		}
		a.ok(200, a.leitor, "GET", "/extrato/a-conciliar", "", &r)
		return r.Total
	}
	if n := aConciliar(); n != 0 {
		t.Fatalf("sem extrato: %d", n)
	}
	banco := a.criarConta(a.a, `{"nome":"Banco do Brasil","saldoInicial":1000}`)
	cimento := a.lancar(a.a, `{"tipo":"DESPESA","valor":350,"descricao":"Cimento","categoria":"Material","dataVencimento":"2026-12-05"}`)
	caminho := "/contas-bancarias/" + banco.ID + "/extrato"
	arquivo := extratoOFX(
		trn("A1", "20261204", "-350.00", "PAG BOLETO CIMENTO"),
		trn("A2", "20261203", "5000.00", "TED RECEBIDA"),
		trn("A3", "20261206", "-42.90", "TARIFA PACOTE"),
	)
	if rec := a.enviar(a.a, caminho, "extrato.ofx", arquivo); rec.Code != 200 {
		t.Fatalf("importar: %d", rec.Code)
	}
	a.enviar(a.a, caminho, "extrato.ofx", arquivo) // repetidas não contam
	if n := aConciliar(); n != 3 {
		t.Fatalf("importado: %d", n)
	}
	linhas := a.extrato(a.leitor, banco.ID, "")
	a.ok(200, a.a, "POST", caminho+"/"+porDescricao(linhas, "CIMENTO").ID+"/conciliar", `{"contaId":"`+cimento.ID+`"}`, nil)
	tarifa := caminho + "/" + porDescricao(linhas, "TARIFA").ID
	a.ok(200, a.a, "POST", tarifa+"/ignorar", "", nil)
	if n := aConciliar(); n != 1 {
		t.Fatalf("conciliada e ignorada: %d", n)
	}
	a.ok(200, a.a, "POST", tarifa+"/desfazer", "", nil)
	if n := aConciliar(); n != 2 {
		t.Fatalf("desfeita: %d", n)
	}

	// dados de antes do contador: sem o item, reconta
	_, err := a.m.c.API.DeleteItem(context.Background(), &dynamodb.DeleteItemInput{
		TableName: aws.String(a.m.tabela), Key: a.m.chave(tenant.DaRotina(a.empresaA), skContadorDoExtrato)})
	if err != nil {
		t.Fatal(err)
	}
	if n := aConciliar(); n != 2 {
		t.Fatalf("recontado: %d", n)
	}

	// caixa excluído leva as pendentes dele
	caixa := a.criarConta(a.a, `{"nome":"Caixa da obra","saldoInicial":0}`)
	a.enviar(a.a, "/contas-bancarias/"+caixa.ID+"/extrato", "extrato.ofx", extratoOFX(trn("C1", "20261205", "-10.00", "LANCHE")))
	if n := aConciliar(); n != 3 {
		t.Fatalf("com o caixa: %d", n)
	}
	a.ok(204, a.a, "DELETE", "/contas-bancarias/"+caixa.ID, "", nil)
	if n := aConciliar(); n != 2 {
		t.Fatalf("caixa excluído: %d", n)
	}
}
