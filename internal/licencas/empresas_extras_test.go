package licencas

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Empresas extras: como o pacote extra da Lia, o operador libera (quantidade, validade, valor ou cortesia) e o
// limite da conta é o do plano mais as vigentes.
func TestEmpresasExtras(t *testing.T) {
	a := montar(t)
	ctx := context.Background()
	e := tenant.ParaOperador(a.empresaA)
	caminho := "/empresas/" + a.empresaA.String() + "/empresas-extras"

	if l, err := a.m.LimiteDeEmpresas(ctx, e); err != nil || l.DoPlano != 1 || l.Extras != 0 {
		t.Fatalf("sem plano: %+v %v", l, err)
	}
	plano := a.criarPlano(`{"codigo":"DUAS","nome":"Duas","modulos":[],"limiteDeEmpresas":2,"precoDaEmpresaExtra":49}`)
	a.exigir(a.chamar("PUT", "/empresas/"+a.empresaA.String()+"/plano", a.operador, `{"planoId":"`+plano.ID+`"}`), 200, "")
	if b := a.chamar("GET", "/planos/"+plano.ID, a.operador, "").Body.String(); !strings.Contains(b, `"precoDaEmpresaExtra":49.00`) {
		t.Fatalf("preço da extra no plano: %s", b)
	}

	a.erro(a.chamar("POST", caminho, a.operador, `{"quantidade":0}`), 400, "COMUM.DADOS_INVALIDOS")
	a.erro(a.chamar("POST", caminho, a.operador, `{"quantidade":1,"validoAte":"2026-12-01"}`), 422,
		"CONTRATO_LICENCA.EMPRESA_EXTRA_INVALIDA")
	a.erro(a.chamar("POST", caminho, a.membroA, `{"quantidade":1}`), 403, "COMUM.ACESSO_NEGADO")
	a.erro(a.chamar("POST", "/empresas/"+a.inativa.String()+"/empresas-extras", a.operador, `{"quantidade":1}`), 422,
		"CONTRATO_LICENCA.EMPRESA_INATIVA")

	antes := len(a.trilha.registros)
	rec := a.chamar("POST", caminho, a.operador, `{"quantidade":1,"valor":49,"observacao":" locadora "}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"quantidade":1,"validoAte":"2027-12-07","valor":49.00,"cortesia":false,"observacao":"locadora"`) {
		t.Fatalf("liberar: %d %s", rec.Code, rec.Body.String())
	}
	if len(a.trilha.registros) != antes+1 || a.trilha.registros[antes].Entidade != "empresa_extra" {
		t.Fatalf("trilha: %+v", a.trilha.registros[antes:])
	}
	a.exigir(a.chamar("POST", caminho, a.operador, `{"quantidade":2,"validoAte":"2026-12-31","cortesia":true,"valor":10}`), 201, "")

	if l, _ := a.m.LimiteDeEmpresas(ctx, e); l.DoPlano != 2 || l.Extras != 3 || l.Total() != 5 {
		t.Fatalf("limite: %+v", l)
	}
	b := a.chamar("GET", caminho, a.operador, "").Body.String()
	if !strings.Contains(b, `"doPlano":2,"extras":3,"limite":5,"precoDaEmpresaExtra":49.00`) ||
		!strings.Contains(b, `"valor":null,"cortesia":true`) {
		t.Fatalf("consulta: %s", b)
	}

	// revogar: deixa de contar na hora, fica no histórico e vai para a trilha
	var liberada struct{ ID string }
	if err := json.Unmarshal(rec.Body.Bytes(), &liberada); err != nil {
		t.Fatal(err)
	}
	revogar := caminho + "/" + liberada.ID + "/revogar"
	a.erro(a.chamar("POST", revogar, a.membroA, `{}`), 403, "COMUM.ACESSO_NEGADO")
	a.erro(a.chamar("POST", caminho+"/"+uuid.NewString()+"/revogar", a.operador, `{}`), 404,
		"CONTRATO_LICENCA.EMPRESA_EXTRA_NAO_ENCONTRADA")
	antes = len(a.trilha.registros)
	rec = a.chamar("POST", revogar, a.operador, `{"motivo":" lançada por engano "}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"revogada":true`) ||
		!strings.Contains(rec.Body.String(), `"motivoDaRevogacao":"lançada por engano"`) {
		t.Fatalf("revogar: %d %s", rec.Code, rec.Body.String())
	}
	if len(a.trilha.registros) != antes+1 || a.trilha.registros[antes].Entidade != "empresa_extra" {
		t.Fatalf("trilha da revogação: %+v", a.trilha.registros[antes:])
	}
	if l, _ := a.m.LimiteDeEmpresas(ctx, e); l.Extras != 2 || l.Total() != 4 {
		t.Fatalf("limite depois de revogar: %+v", l)
	}
	a.erro(a.chamar("POST", revogar, a.operador, `{}`), 422, "CONTRATO_LICENCA.EMPRESA_EXTRA_INVALIDA")
	if b := a.chamar("GET", caminho, a.operador, "").Body.String(); !strings.Contains(b, `"extras":2,"limite":4`) {
		t.Fatalf("consulta depois de revogar: %s", b)
	}

	// a de cortesia vence no fim do mês: deixa de contar
	a.relogio.Avancar(30 * 24 * time.Hour)
	a.operador = a.token(uuid.Nil, "LICENCAS_VISUALIZAR", "LICENCAS_EDITAR")
	if l, _ := a.m.LimiteDeEmpresas(ctx, e); l.Extras != 0 {
		t.Fatalf("depois da validade: %+v", l)
	}
	if b := a.chamar("GET", caminho, a.operador, "").Body.String(); !strings.Contains(b, `"vencida":true`) {
		t.Fatalf("vencida: %s", b)
	}
}
