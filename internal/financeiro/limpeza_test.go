package financeiro

import (
	"context"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivostest"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// A exclusão da empresa apaga os itens dela (em lotes) e os comprovantes no serviço de arquivos, e só os dela.
func TestLimparEmpresa(t *testing.T) {
	arqs := arquivostest.Cliente(t)
	a := montar(t, arqs)
	empresaB := uuid.New()
	b := a.token(uuid.New(), empresaB, []string{AcessoVisualizar, AcessoEditar})
	corpo := `{"tipo":"DESPESA","valor":10,"descricao":"x","categoria":"Material","dataVencimento":"2026-12-10"}`
	comprovantes := map[string]string{}
	for nome, token := range map[string]string{"A": a.a, "B": b} {
		l := a.lancar(token, corpo)
		a.lancar(token, `{"tipo":"RECEITA","valor":5,"descricao":"y","categoria":"Venda","dataVencimento":"2026-12-11"}`)
		rec := a.enviar(token, "/lancamentos/"+l.ID+"/comprovantes", "nota.png", png)
		if rec.Code != 201 {
			t.Fatalf("anexar: %d %s", rec.Code, rec.Body.String())
		}
		comprovantes[nome] = uuidNoTexto.FindString(rec.Body.String())
	}
	ctx := context.Background()
	e := tenant.DaRotina(a.empresaA)
	total := 0
	for {
		n, err := a.m.LimparEmpresa(ctx, e, 3)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		total += n
	}
	if total < 6 {
		t.Fatalf("apagou %d", total)
	}
	if n := a.itensDaEmpresa(e); n != 0 {
		t.Fatalf("sobraram %d itens da A", n)
	}
	if n := a.itensDaEmpresa(tenant.DaRotina(empresaB)); n < 6 {
		t.Fatalf("a B ficou com %d itens", n)
	}
	if _, err := arqs.Abrir(ctx, e, pastaDosArquivos, comprovantes["A"]); !errors.Is(err, arquivos.ErrNaoExiste) {
		t.Fatalf("comprovante da A ficou: %v", err)
	}
	// A B continua com tudo.
	rb, err := arqs.Abrir(ctx, tenant.DaRotina(empresaB), pastaDosArquivos, comprovantes["B"])
	if err != nil {
		t.Fatalf("comprovante da B: %v", err)
	}
	_ = rb.Close()
	if n, err := a.m.LimparEmpresa(ctx, e, 3); n != 0 || err != nil {
		t.Fatalf("de novo: %d %v", n, err)
	}
}

// itensDaEmpresa conta os itens da partição da empresa na tabela do módulo.
func (a *ambiente) itensDaEmpresa(e tenant.EmpresaID) int32 {
	a.t.Helper()
	out, err := a.m.c.API.Query(context.Background(), &dynamodb.QueryInput{
		TableName:                 aws.String(a.m.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(dynamo.DaEmpresa(e))},
		Select:                    types.SelectCount, ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		a.t.Fatal(err)
	}
	return out.Count
}
