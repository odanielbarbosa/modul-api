package licencas

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Preço do plano: reais com 2 casas, nulo = não vendido; só plano ativo com preço é vendido.
func TestPrecoDoPlano(t *testing.T) {
	a := montar(t)
	vendido := a.criarPlano(`{"codigo":"PRO","nome":"Pro","modulos":["COGNITIVO"],"precoMensal":99.9,"precoAnual":"999.00"}`)
	if vendido.PrecoMensal == nil || *vendido.PrecoMensal != 9990 || vendido.PrecoAnual == nil || *vendido.PrecoAnual != 99900 {
		t.Fatalf("preços: %+v", vendido)
	}
	rec := a.chamar("GET", "/planos/"+vendido.ID, a.operador, "")
	if !strings.Contains(rec.Body.String(), `"precoMensal":99.90,"precoAnual":999.00`) {
		t.Fatalf("JSON do preço: %s", rec.Body.String())
	}
	a.criarPlano(`{"codigo":"GRATIS","nome":"Grátis","modulos":[]}`)
	a.criarPlano(`{"codigo":"PARADO","nome":"Parado","modulos":[],"ativo":false,"precoMensal":10}`)
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"X","nome":"X","modulos":[],"precoMensal":1.234}`), 400,
		"COMUM.REQUISICAO_INVALIDA")
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"Y","nome":"Y","modulos":[],"precoMensal":0}`), 422,
		"CONTRATO_LICENCA.DADOS_INVALIDOS")

	planos, err := a.m.PlanosAVenda(context.Background())
	if err != nil || len(planos) != 1 || planos[0].ID != vendido.ID || *planos[0].PrecoAnual != 99900 {
		t.Fatalf("à venda: %+v %v", planos, err)
	}

	// Editar sem preço tira o plano da venda.
	a.exigir(a.chamar("PUT", "/planos/"+vendido.ID, a.operador,
		`{"nome":"Pro","modulos":["COGNITIVO"],"ativo":true,"precoMensal":120}`), 200, "")
	planos, _ = a.m.PlanosAVenda(context.Background())
	if len(planos) != 1 || *planos[0].PrecoMensal != 12000 || planos[0].PrecoAnual != nil {
		t.Fatalf("depois de editar: %+v", planos)
	}
}

// O plano pago vale até a data, o pagamento estende sem encurtar e o estorno encerra.
func TestPlanoPago(t *testing.T) {
	a := montar(t)
	ctx := context.Background()
	e := tenant.ParaOperador(a.empresaA)
	pro := a.criarPlano(`{"codigo":"PRO","nome":"Pro","modulos":["COGNITIVO"],"precoMensal":99.9}`)
	a.erro(a.chamar("GET", "/cognitivo/acoes", a.membroA, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")

	if err := a.m.RenovarPlanoPago(ctx, e, pro.ID, "2026-12-10"); err != nil {
		t.Fatal(err)
	}
	a.exigir(a.chamar("GET", "/cognitivo/acoes", a.membroA, ""), 204, "")
	// Pagamento repetido ou mais curto não encurta.
	if err := a.m.RenovarPlanoPago(ctx, e, pro.ID, "2026-12-08"); err != nil {
		t.Fatal(err)
	}
	s, err := a.m.SituacaoDoPlano(ctx, e)
	if err != nil || s.PlanoID != pro.ID || s.ValidoAte != "2026-12-10" {
		t.Fatalf("situação: %+v %v", s, err)
	}
	if !strings.Contains(a.chamar("GET", "/empresas/"+a.empresaA.String()+"/plano", a.operador, "").Body.String(),
		`"validoAte":"2026-12-10"`) {
		t.Fatal("operador não vê o prazo")
	}

	// Vence no dia seguinte ao prazo (fuso de São Paulo).
	a.relogio.Avancar(4 * 24 * time.Hour)
	a.membroA = a.token(a.empresaA)
	a.operador = a.token(uuid.Nil, "LICENCAS_VISUALIZAR", "LICENCAS_EDITAR")
	a.erro(a.chamar("GET", "/cognitivo/acoes", a.membroA, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")
	if err := a.m.RenovarPlanoPago(ctx, e, pro.ID, "2027-01-17"); err != nil {
		t.Fatal(err)
	}
	a.exigir(a.chamar("GET", "/cognitivo/acoes", a.membroA, ""), 204, "")

	// Estorno: vence ontem.
	if err := a.m.EncerrarPlanoPago(ctx, e); err != nil {
		t.Fatal(err)
	}
	a.erro(a.chamar("GET", "/cognitivo/acoes", a.membroA, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")
	if s, _ := a.m.SituacaoDoPlano(ctx, e); s.ValidoAte != "2026-12-10" {
		t.Fatalf("estorno: %+v", s)
	}

	// O plano que o operador atribui não vence, e o pagamento não o encurta nem o estorno o encerra.
	a.exigir(a.chamar("PUT", "/empresas/"+a.empresaA.String()+"/plano", a.operador, `{"planoId":"`+pro.ID+`"}`), 200, "")
	if err := a.m.RenovarPlanoPago(ctx, e, pro.ID, "2027-01-01"); err != nil {
		t.Fatal(err)
	}
	if err := a.m.EncerrarPlanoPago(ctx, e); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.m.SituacaoDoPlano(ctx, e); s.ValidoAte != "" {
		t.Fatalf("plano do operador ganhou prazo: %+v", s)
	}
	a.exigir(a.chamar("GET", "/cognitivo/acoes", a.membroA, ""), 204, "")
}
