package arquivos_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivostest"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

func ler(t *testing.T, a arquivos.Arquivos, e tenant.EmpresaID, id string) (string, error) {
	t.Helper()
	r, err := a.Abrir(context.Background(), e, "financeiro", id)
	if err != nil {
		return "", err
	}
	defer func() { _ = r.Close() }()
	b, err := io.ReadAll(r)
	return string(b), err
}

func TestGravarAbrirApagar(t *testing.T) {
	a := arquivostest.Cliente(t)
	ctx := context.Background()
	empresa := tenant.ParaOperador(uuid.New())
	outra := tenant.ParaOperador(uuid.New())
	id := uuid.NewString()

	if err := a.Gravar(ctx, empresa, "financeiro", id, []byte("%PDF-1.4 conteúdo"), "application/pdf"); err != nil {
		t.Fatal(err)
	}
	if got, err := ler(t, a, empresa, id); err != nil || got != "%PDF-1.4 conteúdo" {
		t.Fatalf("leu %q, %v", got, err)
	}
	// A chave nasce da empresa: a outra empresa não enxerga o arquivo.
	if _, err := ler(t, a, outra, id); !errors.Is(err, arquivos.ErrNaoExiste) {
		t.Fatalf("outra empresa: %v", err)
	}
	if err := a.Apagar(ctx, empresa, "financeiro", id); err != nil {
		t.Fatal(err)
	}
	if _, err := ler(t, a, empresa, id); !errors.Is(err, arquivos.ErrNaoExiste) {
		t.Fatalf("depois de apagar: %v", err)
	}
	if err := a.Apagar(ctx, empresa, "financeiro", id); err != nil {
		t.Fatalf("apagar de novo: %v", err)
	}
}

func TestApagarTodosSoDaEmpresaEDoModulo(t *testing.T) {
	a := arquivostest.Cliente(t)
	ctx := context.Background()
	empresa := tenant.ParaOperador(uuid.New())
	outra := tenant.ParaOperador(uuid.New())
	for i := 0; i < 3; i++ {
		if err := a.Gravar(ctx, empresa, "financeiro", uuid.NewString(), []byte("x"), ""); err != nil {
			t.Fatal(err)
		}
	}
	fica := uuid.NewString()
	if err := a.Gravar(ctx, outra, "financeiro", fica, []byte("y"), ""); err != nil {
		t.Fatal(err)
	}
	doContrato := uuid.NewString()
	if err := a.Gravar(ctx, empresa, "contratos", doContrato, []byte("z"), ""); err != nil {
		t.Fatal(err)
	}
	if err := a.ApagarTodos(ctx, empresa, "financeiro"); err != nil {
		t.Fatal(err)
	}
	if got, err := ler(t, a, outra, fica); err != nil || got != "y" {
		t.Fatalf("apagou da outra empresa: %q %v", got, err)
	}
	r, err := a.Abrir(ctx, empresa, "contratos", doContrato)
	if err != nil {
		t.Fatalf("apagou de outro módulo: %v", err)
	}
	_ = r.Close()
}

func TestChaveInsegura(t *testing.T) {
	a := arquivostest.Cliente(t)
	ctx := context.Background()
	empresa := tenant.ParaOperador(uuid.New())
	if err := a.Gravar(ctx, empresa, "financeiro", "../x", nil, ""); err == nil {
		t.Fatal("aceitou id com barra")
	}
	if err := a.Gravar(ctx, empresa, "Fin/x", "a", nil, ""); err == nil {
		t.Fatal("aceitou módulo inválido")
	}
	if err := a.Gravar(ctx, tenant.EmpresaID{}, "financeiro", "a", nil, ""); err == nil {
		t.Fatal("aceitou sem empresa")
	}
}
