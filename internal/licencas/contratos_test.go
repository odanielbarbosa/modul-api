package licencas

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// POST /contratos-de-licenca: o ContratoController do Java (contrato com vigência e uma licença por módulo).
func TestCriarContrato(t *testing.T) {
	a := montar(t)
	corpo := `{"empresaId":"` + a.empresaA.String() + `","inicioVigencia":"2026-12-01","fimVigencia":"2027-11-30",` +
		`"modulos":["lia","LIA","CONTRATOS"]}`
	rec := a.chamar("POST", "/contratos-de-licenca", a.operador, corpo)
	var k contratoResposta
	_ = json.Unmarshal(rec.Body.Bytes(), &k)
	a.exigir(rec, 201, `{"id":"`+k.ID+`","empresaId":"`+a.empresaA.String()+`","status":"ATIVO",`+
		`"inicioVigencia":"2026-12-01","fimVigencia":"2027-11-30","criadoEm":"2026-12-07T12:00:00Z"}`)
	if rec.Header().Get("Location") != "/contratos-de-licenca/"+k.ID {
		t.Fatalf("Location: %s", rec.Header().Get("Location"))
	}
	a.exigir(a.chamar("GET", a.licencas(a.empresaA), a.operador, ""), 200, `[
		{"modulo":"CONTRATOS","nome":"Contratos","status":"ATIVA","validade":"2027-11-30","vigente":true},
		{"modulo":"LIA","nome":"Lia","status":"ATIVA","validade":"2027-11-30","vigente":true}]`)
	a.exigir(a.chamar("GET", "/lia/acoes", a.membroA, ""), 204, "")

	// Sem fim: licenças sem validade; o contrato novo toma o lugar da licença do mesmo módulo.
	rec = a.chamar("POST", "/contratos-de-licenca", a.operador,
		`{"empresaId":"`+a.empresaA.String()+`","inicioVigencia":"2026-12-07","modulos":["LIA"]}`)
	a.exigir(rec, 201, "")
	_ = json.Unmarshal(rec.Body.Bytes(), &k)
	if k.FimVigencia != nil || k.Status != "ATIVO" {
		t.Fatalf("contrato sem fim: %s", rec.Body.String())
	}
	a.exigir(a.chamar("GET", a.licencas(a.empresaA), a.operador, ""), 200, `[
		{"modulo":"CONTRATOS","nome":"Contratos","status":"ATIVA","validade":"2027-11-30","vigente":true},
		{"modulo":"LIA","nome":"Lia","status":"ATIVA","validade":null,"vigente":true}]`)

	// Isolamento: o contrato da A não dá nada à B.
	a.exigir(a.chamar("GET", a.licencas(a.empresaB), a.operador, ""), 200, `[]`)
	a.erro(a.chamar("GET", "/lia/acoes", a.membroB, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")
	if ok, _ := a.m.EmpresaTemAcessoAoModulo(context.Background(), tenant.DaRotina(a.empresaB), "LIA"); ok {
		t.Fatal("B com acesso ao LIA")
	}
}

func TestCriarContratoErros(t *testing.T) {
	a := montar(t)
	empresa := `"empresaId":"` + a.empresaA.String() + `",`
	p := a.erro(a.chamar("POST", "/contratos-de-licenca", a.operador, `{"modulos":[]}`), 400, "COMUM.DADOS_INVALIDOS")
	campos := map[string]string{}
	for _, c := range p.Campos {
		campos[c.Campo] = c.Mensagem
	}
	quer := map[string]string{"empresaId": "empresaId é obrigatório", "inicioVigencia": "início da vigência é obrigatório",
		"modulos": "informe ao menos um módulo"}
	for campo, msg := range quer {
		if campos[campo] != msg {
			t.Fatalf("campos: %+v", p.Campos)
		}
	}
	a.erro(a.chamar("POST", "/contratos-de-licenca", a.operador, `{"empresaId":"x","inicioVigencia":"2026-12-01","modulos":["LIA"]}`),
		400, "COMUM.REQUISICAO_INVALIDA")
	a.erro(a.chamar("POST", "/contratos-de-licenca", a.operador, `{`+empresa+`"inicioVigencia":"01/12/2026","modulos":["LIA"]}`),
		400, "COMUM.REQUISICAO_INVALIDA")
	p = a.erro(a.chamar("POST", "/contratos-de-licenca", a.operador, `{`+empresa+`"inicioVigencia":"2026-12-01","modulos":["EMPRESA"]}`),
		422, "CONTRATO_LICENCA.MODULO_INVALIDO")
	if p.Detail == "" {
		t.Fatal("sem mensagem")
	}
	p = a.erro(a.chamar("POST", "/contratos-de-licenca", a.operador,
		`{`+empresa+`"inicioVigencia":"2026-12-01","fimVigencia":"2026-11-30","modulos":["LIA"]}`),
		422, "CONTRATO_LICENCA.DADOS_INVALIDOS")
	if p.Detail != "Fim da vigência não pode ser antes do início." {
		t.Fatalf("mensagem: %s", p.Detail)
	}
	a.erro(a.chamar("POST", "/contratos-de-licenca", a.operador,
		`{"empresaId":"`+a.inativa.String()+`","inicioVigencia":"2026-12-01","modulos":["LIA"]}`),
		422, "CONTRATO_LICENCA.EMPRESA_INATIVA")
	ok := `{` + empresa + `"inicioVigencia":"2026-12-01","modulos":["LIA"]}`
	a.erro(a.chamar("POST", "/contratos-de-licenca", "", ok), 401, "COMUM.NAO_AUTENTICADO")
	a.erro(a.chamar("POST", "/contratos-de-licenca", a.membroB, ok), 403, "COMUM.ACESSO_NEGADO")
	// Membro com LICENCAS_EDITAR também não: é rota do operador (ver o roteiro, fase 2).
	a.erro(a.chamar("POST", "/contratos-de-licenca", a.membroA, ok), 403, "COMUM.ACESSO_NEGADO")
	a.exigir(a.chamar("GET", a.licencas(a.empresaA), a.operador, ""), 200, `[]`)
}

// A exclusão da empresa apaga a contratação e os contratos dela (em lotes), e só os dela.
func TestLimparEmpresa(t *testing.T) {
	a := montar(t)
	plano := a.criarPlano(corpoDoPlano)
	for _, e := range []string{a.empresaA.String(), a.empresaB.String()} {
		a.exigir(a.chamar("PUT", "/empresas/"+e+"/plano", a.operador, `{"planoId":"`+plano.ID+`"}`), 200, "")
		for range 2 {
			a.exigir(a.chamar("POST", "/contratos-de-licenca", a.operador,
				`{"empresaId":"`+e+`","inicioVigencia":"2026-12-01","modulos":["CONTRATOS"]}`), 201, "")
		}
	}
	ctx := context.Background()
	e := tenant.DaRotina(a.empresaA)
	if ok, _ := a.m.EmpresaTemAcessoAoModulo(ctx, e, "CONTRATOS"); !ok {
		t.Fatal("A sem acesso antes da limpeza")
	}
	total := 0
	for {
		n, err := a.m.LimparEmpresa(ctx, e, 2)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		total += n
	}
	if total != 3 { // a contratação e os dois contratos
		t.Fatalf("apagou %d", total)
	}
	if ok, _ := a.m.EmpresaTemAcessoAoModulo(ctx, e, "CONTRATOS"); ok {
		t.Fatal("A com acesso depois da limpeza (cache?)")
	}
	a.exigir(a.chamar("GET", a.licencas(a.empresaA), a.operador, ""), 200, `[]`)
	a.exigir(a.chamar("GET", "/empresas/"+a.empresaA.String()+"/plano", a.operador, ""), 200,
		`{"empresaId":"`+a.empresaA.String()+`","plano":null,"atribuidoEm":null,"validoAte":null}`)
	// A B continua com tudo (e o plano continua em uso por ela).
	a.exigir(a.chamar("GET", a.licencas(a.empresaB), a.operador, ""), 200,
		`[{"modulo":"CONTRATOS","nome":"Contratos","status":"ATIVA","validade":null,"vigente":true}]`)
	if n, _ := a.m.s.contarEmpresasDoPlano(ctx, plano.ID); n != 1 {
		t.Fatalf("empresas no plano: %d", n)
	}
}
