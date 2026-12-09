package dynamo

import (
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

func TestChaveDaEmpresa(t *testing.T) {
	id := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	e := tenant.ParaOperador(id)
	if got := DaEmpresa(e); got != "EMPRESA#11111111-2222-3333-4444-555555555555" {
		t.Errorf("sem partes: %s", got)
	}
	if got := DaEmpresa(e, "CONTA", "9"); got != "EMPRESA#11111111-2222-3333-4444-555555555555#CONTA#9" {
		t.Errorf("com partes: %s", got)
	}
}

func TestChaveDaEmpresaSemEmpresaEntraEmPanico(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("montou chave sem empresa")
		}
	}()
	DaEmpresa(tenant.EmpresaID{}, "X")
}

func TestChaveGlobal(t *testing.T) {
	if got := Global("USUARIO", "1"); got != "USUARIO#1" {
		t.Errorf("%s", got)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("chave global fingindo ser de empresa")
		}
	}()
	Global("EMPRESA", "x")
}

func TestIndice(t *testing.T) {
	if n, pk, sk := Indice(12); n != "GSI12" || pk != "GSI12PK" || sk != "GSI12SK" {
		t.Errorf("%s %s %s", n, pk, sk)
	}
}
