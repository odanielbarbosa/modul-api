package financeiro

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPassoDevido(t *testing.T) {
	r := reguaPadrao()
	casos := map[int]string{-5: "", -3: "ANTES_3", -2: "ANTES_3", -1: "ANTES_1", 0: "NO_DIA", 3: "DEPOIS_1", 5: "DEPOIS_5", 40: "DEPOIS_15"}
	for atraso, esperado := range casos {
		p, ok := r.passoDevido(atraso)
		if (esperado == "" && ok) || (esperado != "" && p.nome != esperado) {
			t.Errorf("atraso %d: %v %v", atraso, p, ok)
		}
	}
}

func TestReguaDeCobranca(t *testing.T) {
	a := montar(t, nil) // hoje = 2026-12-07
	a.m.empresas = empresaFixa{}
	ctx := context.Background()

	var r struct {
		Ligada     bool   `json:"ligada"`
		DiasAntes  []int  `json:"diasAntes"`
		DiasDepois []int  `json:"diasDepois"`
		Texto      string `json:"texto"`
		Versao     int64  `json:"versao"`
	}
	a.ok(200, a.leitor, "GET", "/regua-de-cobranca", "", &r)
	if r.Ligada || len(r.DiasAntes) != 2 || len(r.DiasDepois) != 3 || r.Versao != -1 || !strings.Contains(r.Texto, "{cliente}") {
		t.Fatalf("padrão: %+v", r)
	}
	a.erro(422, "FINANCEIRO.REGUA_INVALIDA", a.a, "PUT", "/regua-de-cobranca", `{"ligada":true,"diasAntes":[0]}`)
	a.erro(422, "FINANCEIRO.REGUA_INVALIDA", a.a, "PUT", "/regua-de-cobranca", `{"ligada":true,"diasAntes":[],"noDia":false,"diasDepois":[]}`)
	a.ok(200, a.a, "PUT", "/regua-de-cobranca", `{"ligada":true,"diasAntes":[1,3],"noDia":true,"diasDepois":[15,1,5],`+
		`"assunto":"{empresa}: {descricao}","texto":"Olá, {cliente}. {descricao} de {valor} {prazo}.","comoPagar":"Pix: 12.345.678/0001-90"}`, &r)
	if r.Versao != 0 || r.DiasAntes[0] != 3 || r.DiasDepois[0] != 15 {
		t.Fatalf("gravada: %+v", r)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/regua-de-cobranca", `{"ligada":true,"diasAntes":[3],"versao":5}`)

	var cliente, semEmail struct {
		ID string `json:"id"`
	}
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Maria Cliente","tipo":"CLIENTE","email":"maria@cliente.com"}`, &cliente)
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Sem E-mail","tipo":"CLIENTE"}`, &semEmail)
	receita := func(desc, venc, quem string) string {
		var c struct {
			ID string `json:"id"`
		}
		a.ok(201, a.a, "POST", "/contas", `{"tipo":"RECEITA","valor":100,"descricao":"`+desc+`","categoria":"Obras",`+
			`"dataVencimento":"`+venc+`","fornecedorOuClienteId":"`+quem+`"}`, &c)
		return c.ID
	}
	receita("Antes", "2026-12-10", cliente.ID)                // ANTES_3
	receita("Hoje", "2026-12-07", cliente.ID)                 // NO_DIA
	atrasada := receita("Atrasada", "2026-12-02", cliente.ID) // DEPOIS_5
	receita("Longe", "2026-12-30", cliente.ID)                // nada ainda
	receita("Sem e-mail", "2026-12-07", semEmail.ID)
	paga := receita("Paga", "2026-12-07", cliente.ID)
	a.ok(200, a.a, "POST", "/contas/"+paga+"/pagar", `{"dataPagamento":"2026-12-07"}`, nil)
	desligada := receita("Desligada", "2026-12-07", cliente.ID)
	var cob struct {
		ReguaLigada bool    `json:"reguaLigada"`
		Desligada   bool    `json:"desligada"`
		Email       *string `json:"email"`
		Envios      []struct {
			Passo string `json:"passo"`
			Para  string `json:"para"`
		} `json:"envios"`
	}
	a.ok(200, a.a, "PUT", "/contas/"+desligada+"/cobranca", `{"desligada":true}`, &cob)
	if !cob.Desligada || !cob.ReguaLigada || *cob.Email != "maria@cliente.com" {
		t.Fatalf("desligar: %+v", cob)
	}
	a.lancar(a.a, `{"tipo":"DESPESA","valor":10,"descricao":"Despesa","categoria":"x","dataVencimento":"2026-12-07"}`)

	if n, err := a.m.EnviarCobrancas(ctx); err != nil || n != 3 {
		t.Fatalf("enviar: %d %v", n, err)
	}
	var atrasadoMail email
	for _, e := range a.correio.enviados {
		if strings.Contains(e.assunto, "Atrasada") {
			atrasadoMail = e
		}
	}
	if atrasadoMail.para != "maria@cliente.com" || !strings.Contains(atrasadoMail.html, "Olá, Maria Cliente. Atrasada de R$") || !strings.Contains(atrasadoMail.html, "venceu há 5 dias, em 02/12/2026.") ||
		!strings.Contains(atrasadoMail.html, "<b>Como pagar</b>") || !strings.Contains(atrasadoMail.html, "Pix: 12.345.678/0001-90") {
		t.Fatalf("e-mail: %+v", atrasadoMail)
	}
	// no mesmo dia, nada de novo
	if n, _ := a.m.EnviarCobrancas(ctx); n != 0 {
		t.Fatalf("mandou de novo: %d", n)
	}
	a.ok(200, a.leitor, "GET", "/contas/"+atrasada+"/cobranca", "", &cob)
	if len(cob.Envios) != 1 || cob.Envios[0].Passo != "DEPOIS_5" || cob.Desligada {
		t.Fatalf("histórico: %+v", cob)
	}
	// dois dias depois: "Antes" vence amanhã (ANTES_1), "Hoje" passou de 1 dia (DEPOIS_1)
	a.relogio.Avancar(48 * time.Hour)
	if n, _ := a.m.EnviarCobrancas(ctx); n != 2 {
		t.Fatalf("depois de dois dias: %d", n)
	}
	// desligar a régua da empresa para tudo (o relógio andou: token novo)
	a.a = a.token(a.usuarioA, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
	a.ok(200, a.a, "PUT", "/regua-de-cobranca", `{"ligada":false,"diasAntes":[3],"versao":0}`, nil)
	a.relogio.Avancar(24 * time.Hour)
	if n, _ := a.m.EnviarCobrancas(ctx); n != 0 {
		t.Fatalf("desligada: %d", n)
	}
	a.a = a.token(a.usuarioA, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
	a.erro(422, "FINANCEIRO.REGUA_SO_NA_RECEITA", a.a, "PUT", "/contas/"+a.lancar(a.a, `{"tipo":"DESPESA","valor":1,"descricao":"d","categoria":"x","dataVencimento":"2026-12-07"}`).ID+"/cobranca", `{"desligada":true}`)
}
