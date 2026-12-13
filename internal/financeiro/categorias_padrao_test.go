package financeiro

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/odanielbarbosa/modul-api/internal/comum/eventos"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
)

// Empresa nova começa com as categorias comuns (a mensagem EmpresaCriada da plataforma); a que já existe pelo nome
// fica como está, e a mensagem repetida não duplica nada.
func TestCategoriasDaEmpresaNova(t *testing.T) {
	a := montar(t, nil)
	a.ok(201, a.a, "POST", "/categorias", `{"nome":"material","tipo":"DESPESA"}`, nil)

	dados, _ := json.Marshal(eventos.DadosDaEmpresaCriada{EmpresaID: a.empresaA.String()})
	for range 2 {
		if err := a.m.categoriasDaEmpresaNova(context.Background(), fila.Mensagem{Tipo: eventos.EmpresaCriada, Dados: dados}); err != nil {
			t.Fatal(err)
		}
	}

	var lista []respostaDaCategoria
	a.ok(200, a.a, "GET", "/categorias", "", &lista)
	if len(lista) != len(categoriasPadrao) {
		t.Fatalf("categorias: %d %+v", len(lista), lista)
	}
	tipos := map[string]string{}
	for _, c := range lista {
		tipos[c.Nome] = ""
		if c.Tipo != nil {
			tipos[c.Nome] = *c.Tipo
		}
	}
	if _, ok := tipos["Material"]; ok {
		t.Fatalf("a que já existia (material) ganhou outra: %v", tipos)
	}
	if tipos["material"] != "DESPESA" || tipos["Medição"] != "RECEITA" || tipos["Serviços"] != "" || tipos["Mão de obra"] != "DESPESA" {
		t.Fatalf("tipos: %v", tipos)
	}

	// a outra empresa não ganhou nada
	var daB []respostaDaCategoria
	a.ok(200, a.b, "GET", "/categorias", "", &daB)
	if len(daB) != 0 {
		t.Fatalf("empresa B: %+v", daB)
	}
}
