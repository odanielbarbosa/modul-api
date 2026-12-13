package financeiro

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRelatoriosPorEmail(t *testing.T) {
	a := montar(t, nil) // hoje = 2026-12-07, uma segunda
	a.m.empresas = empresaFixa{}
	ctx := context.Background()
	a.usuarios[a.usuarioA.String()] = Destinatario{Email: "dono@empresa.com", Ativo: true, EmpresaID: a.empresaA.String(),
		Acessos: []string{AcessoVisualizar, AcessoEditar}}

	type resposta struct {
		Modelos       []string `json:"modelos"`
		Frequencia    string   `json:"frequencia"`
		Destinatarios []string `json:"destinatarios"`
		CSV           bool     `json:"csv"`
		Versao        int64    `json:"versao"`
	}
	var r resposta
	a.ok(200, a.a, "GET", "/relatorios-por-email", "", &r)
	if len(r.Modelos) != 0 || r.Frequencia != "SEMANAL" || len(r.Destinatarios) != 1 || r.Destinatarios[0] != "dono@empresa.com" || r.Versao != -1 {
		t.Fatalf("padrão: %+v", r)
	}
	a.erro(422, "FINANCEIRO.RELATORIOS_INVALIDOS", a.a, "PUT", "/relatorios-por-email", `{"modelos":["XYZ"],"frequencia":"SEMANAL"}`)
	a.erro(422, "FINANCEIRO.RELATORIOS_INVALIDOS", a.a, "PUT", "/relatorios-por-email", `{"modelos":[],"frequencia":"DIARIA"}`)
	a.erro(422, "FINANCEIRO.RELATORIOS_INVALIDOS", a.a, "PUT", "/relatorios-por-email", `{"modelos":[],"frequencia":"SEMANAL","destinatarios":["sem-arroba"]}`)
	a.erro(422, "FINANCEIRO.RELATORIOS_INVALIDOS", a.a, "PUT", "/relatorios-por-email",
		`{"modelos":[],"frequencia":"SEMANAL","destinatarios":["a@x.com","b@x.com","c@x.com","d@x.com","e@x.com","f@x.com"]}`)
	// o leitor (só visualizar) também escolhe os seus
	a.ok(200, a.leitor, "PUT", "/relatorios-por-email", `{"modelos":[],"frequencia":"MENSAL"}`, nil)

	a.ok(200, a.a, "PUT", "/relatorios-por-email", `{"modelos":["QUEM_ME_DEVE","RESUMO_DO_MES","CONTAS_A_PAGAR_DA_SEMANA","CONTAS_A_RECEBER_DA_SEMANA","DRE_DO_MES","QUEM_ME_DEVE"],`+
		`"frequencia":"SEMANAL","destinatarios":[" Contador@Escritorio.com ","dono@empresa.com"],"csv":true}`, &r)
	if len(r.Modelos) != 5 || r.Modelos[0] != "RESUMO_DO_MES" || r.Destinatarios[0] != "contador@escritorio.com" || r.Versao != 0 || !r.CSV {
		t.Fatalf("gravada: %+v", r)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/relatorios-por-email", `{"modelos":[],"frequencia":"SEMANAL","versao":3}`)

	var cliente struct {
		ID string `json:"id"`
	}
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Maria Cliente","tipo":"CLIENTE"}`, &cliente)
	a.lancar(a.a, `{"tipo":"RECEITA","valor":300,"descricao":"Medição atrasada","categoria":"Obras","dataVencimento":"2026-12-02","fornecedorOuClienteId":"`+cliente.ID+`"}`)
	a.lancar(a.a, `{"tipo":"DESPESA","valor":120,"descricao":"Cimento","categoria":"Material","dataVencimento":"2026-12-09"}`)
	a.lancar(a.a, `{"tipo":"DESPESA","valor":50,"descricao":"Fora da semana","categoria":"Material","dataVencimento":"2026-12-20"}`)

	if n, err := a.m.EnviarRelatorios(ctx); err != nil || n != 1 {
		t.Fatalf("rotina: %d %v", n, err)
	}
	if len(a.correio.enviados) != 2 {
		t.Fatalf("e-mails: %d", len(a.correio.enviados))
	}
	e := a.correio.enviados[0]
	if e.para != "contador@escritorio.com" || e.assunto != "Acme: Relatórios do Financeiro (07/12/2026)" {
		t.Fatalf("e-mail: %s %s", e.para, e.assunto)
	}
	for _, trecho := range []string{"Resumo do mês (dezembro de 2026)", "Contas a pagar da semana", "Cimento", "Medição atrasada",
		"DRE do mês", "Quem me deve", "Maria Cliente", Dinheiro(30000).reais(), "1 conta, total"} {
		if !strings.Contains(e.html, trecho) {
			t.Errorf("sem %q no corpo", trecho)
		}
	}
	if strings.Contains(e.html, "Fora da semana") {
		t.Error("conta fora da semana no relatório")
	}
	if len(e.anexos) != 5 || e.anexos[0].Nome != "resumo-do-mes-2026-12-07.csv" ||
		!strings.Contains(string(e.anexos[1].Conteudo), `"09/12/2026";"Cimento";;"Material";"120,00";`) {
		t.Fatalf("anexos: %d %q", len(e.anexos), e.anexos[1].Conteudo)
	}
	// de novo no mesmo dia: nada
	if n, _ := a.m.EnviarRelatorios(ctx); n != 0 {
		t.Fatalf("repetiu: %d", n)
	}
	// terça: semanal não sai
	a.relogio.Avancar(24 * time.Hour)
	if n, _ := a.m.EnviarRelatorios(ctx); n != 0 {
		t.Fatalf("terça: %d", n)
	}

	// enviar agora: só para a própria pessoa, sem CSV se pedir
	a.a = a.token(a.usuarioA, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
	a.correio.enviados = nil
	var agora struct {
		Para    string   `json:"para"`
		Modelos []string `json:"modelos"`
	}
	a.ok(200, a.a, "POST", "/relatorios-por-email/enviar-agora", `{"modelos":["QUEM_ME_DEVE"],"csv":false}`, &agora)
	if agora.Para != "dono@empresa.com" || len(a.correio.enviados) != 1 || a.correio.enviados[0].assunto != "Acme: Quem me deve (08/12/2026)" ||
		a.correio.enviados[0].anexos != nil {
		t.Fatalf("agora: %+v %+v", agora, a.correio.enviados)
	}
	a.leitor = a.token(uuid.New(), a.empresaA, []string{AcessoVisualizar})
	a.erro(422, "FINANCEIRO.SEM_EMAIL", a.leitor, "POST", "/relatorios-por-email/enviar-agora", `{"modelos":["QUEM_ME_DEVE"]}`)
	for i := 1; i < enviosAgoraPorDia; i++ {
		a.ok(200, a.a, "POST", "/relatorios-por-email/enviar-agora", "", nil)
	}
	a.erro(422, "FINANCEIRO.LIMITE_DE_ENVIOS", a.a, "POST", "/relatorios-por-email/enviar-agora", "")
}

func TestMesDosRelatorios(t *testing.T) {
	if d := mesDosRelatorios(novaData(2027, 1, 1)); d.String() != "2026-12-01" {
		t.Fatal(d)
	}
	if d := mesDosRelatorios(novaData(2026, 12, 15)); d.String() != "2026-12-01" {
		t.Fatal(d)
	}
}
