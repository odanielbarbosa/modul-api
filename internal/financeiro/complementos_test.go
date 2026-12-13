package financeiro

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

type contaComComplementos struct {
	ID               string   `json:"id"`
	Valor            float64  `json:"valor"`
	Situacao         string   `json:"situacao"`
	DataVencimento   string   `json:"dataVencimento"`
	Competencia      *string  `json:"competencia"`
	Desconto         float64  `json:"desconto"`
	Acrescimo        float64  `json:"acrescimo"`
	ValorLiquido     float64  `json:"valorLiquido"`
	FormaDePagamento *string  `json:"formaDePagamento"`
	Etiquetas        []string `json:"etiquetas"`
	Versao           *int64   `json:"versao"`
}

type paginaDeContas struct {
	Itens      []contaComComplementos `json:"itens"`
	TotalItens int64                  `json:"totalItens"`
}

func (a *ambiente) listar(caminho string) paginaDeContas {
	a.t.Helper()
	var p paginaDeContas
	a.ok(200, a.a, "GET", caminho, "", &p)
	return p
}

func TestComplementosDaConta(t *testing.T) {
	a := montar(t, nil)
	centro := a.criarCentroDeCusto(a.a, "Obra")
	var c contaComComplementos
	a.ok(201, a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":1000,"descricao":"Cimento","categoria":"Material",`+
		`"dataVencimento":"2026-12-10","centroDeCustoId":"`+centro+`","competencia":"2026-11","desconto":50,"acrescimo":"10.5",`+
		`"formaDePagamento":"boleto","etiquetas":["  obra   norte ","Urgente","OBRA NORTE",""]}`, &c)
	if *c.Competencia != "2026-11" || c.Desconto != 50 || c.Acrescimo != 10.5 || c.ValorLiquido != 960.5 ||
		*c.FormaDePagamento != "BOLETO" || strings.Join(c.Etiquetas, "|") != "obra norte|Urgente" {
		t.Fatalf("registrar: %+v", c)
	}
	// o resumo do centro de custo usa o líquido
	rec := a.ok(200, a.a, "GET", "/centros-de-custo/"+centro+"/resumo", "", nil)
	if !strings.Contains(rec.Body.String(), `"despesasPendentes":960.50`) {
		t.Fatalf("resumo pendente: %s", rec.Body.String())
	}

	// erros
	a.erro(422, "FINANCEIRO.DESCONTO_MAIOR_QUE_O_VALOR", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":10,"descricao":"x",`+
		`"categoria":"y","dataVencimento":"2026-12-01","desconto":11}`)
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":10,"descricao":"x",`+
		`"categoria":"y","dataVencimento":"2026-12-01","desconto":-1,"acrescimo":-1}`)
	if !temCampo(p, "desconto", "desconto não pode ser negativo") || !temCampo(p, "acrescimo", "acréscimo não pode ser negativo") {
		t.Fatalf("negativos: %+v", p)
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":10,"descricao":"x",`+
		`"categoria":"y","dataVencimento":"2026-12-01","formaDePagamento":"FIADO"}`)
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":10,"descricao":"x",`+
		`"categoria":"y","dataVencimento":"2026-12-01","competencia":"2026-13"}`)
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":10,"descricao":"x",`+
		`"categoria":"y","dataVencimento":"2026-12-01","etiquetas":["`+strings.Repeat("a", 31)+`"]}`)
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":10,"descricao":"x",`+
		`"categoria":"y","dataVencimento":"2026-12-01","etiquetas":["1","2","3","4","5","6","7","8","9","10","11"]}`)

	// outra conta, sem complementos (competência = mês do vencimento)
	var outra contaComComplementos
	a.ok(201, a.a, "POST", "/contas", `{"tipo":"RECEITA","valor":200,"descricao":"Medição","categoria":"Venda",`+
		`"dataVencimento":"2027-01-05","etiquetas":["Obra Norte","Cliente A"]}`, &outra)
	if outra.Competencia != nil || outra.ValorLiquido != 200 || outra.FormaDePagamento != nil {
		t.Fatalf("sem complementos: %+v", outra)
	}

	// filtros
	if l := a.listar("/contas?competenciaInicio=2026-11&competenciaFim=2026-11"); l.TotalItens != 1 || l.Itens[0].ID != c.ID {
		t.Fatalf("competência: %+v", l)
	}
	if l := a.listar("/contas?competenciaInicio=2027-01"); l.TotalItens != 1 || l.Itens[0].ID != outra.ID {
		t.Fatalf("competência pelo vencimento: %+v", l)
	}
	if l := a.listar("/contas?formaDePagamento=BOLETO"); l.TotalItens != 1 || l.Itens[0].ID != c.ID {
		t.Fatalf("forma: %+v", l)
	}
	if l := a.listar("/contas?etiqueta=obra%20norte"); l.TotalItens != 2 {
		t.Fatalf("etiqueta: %+v", l)
	}
	if l := a.listar("/contas?etiqueta=cliente%20a"); l.TotalItens != 1 || l.Itens[0].ID != outra.ID {
		t.Fatalf("etiqueta 2: %+v", l)
	}
	if l := a.listar("/contas?ordenar=competencia,asc"); l.Itens[0].ID != c.ID {
		t.Fatalf("ordenar por competência: %+v", l)
	}
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/contas?competenciaInicio=2026", "")
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/contas?formaDePagamento=FIADO", "")

	// sugestões: as etiquetas usadas pela empresa, sem repetir, em ordem; a outra empresa não vê
	rec = a.ok(200, a.a, "GET", "/contas/etiquetas", "", nil)
	if corpo(rec) != `["Cliente A","obra norte","Urgente"]` && corpo(rec) != `["Cliente A","Obra Norte","Urgente"]` {
		t.Fatalf("etiquetas: %s", rec.Body.String())
	}
	if rec := a.ok(200, a.b, "GET", "/contas/etiquetas", "", nil); corpo(rec) != "[]" {
		t.Fatalf("etiquetas de outra empresa: %s", rec.Body.String())
	}

	// editar troca os complementos (ausente = vazio)
	var editada contaComComplementos
	a.ok(200, a.a, "PUT", "/contas/"+c.ID, `{"tipo":"DESPESA","valor":1000,"descricao":"Cimento","categoria":"Material",`+
		`"dataVencimento":"2026-12-10","centroDeCustoId":"`+centro+`","versao":0}`, &editada)
	if editada.Competencia != nil || editada.Desconto != 0 || editada.ValorLiquido != 1000 || len(editada.Etiquetas) != 0 {
		t.Fatalf("editar: %+v", editada)
	}

	// baixa com desconto, juros e forma; o saldo do banco e o resumo recebem o líquido
	banco := a.criarConta(a.a, `{"nome":"Banco","tipo":"CONTA_CORRENTE"}`)
	var paga contaComComplementos
	a.ok(200, a.a, "POST", "/contas/"+c.ID+"/pagar", `{"contaBancariaId":"`+banco.ID+`","desconto":100,"acrescimo":20,`+
		`"formaDePagamento":"PIX"}`, &paga)
	if paga.Situacao != "PAGO" || paga.ValorLiquido != 920 || *paga.FormaDePagamento != "PIX" || paga.Valor != 1000 {
		t.Fatalf("pagar: %+v", paga)
	}
	if b := a.conta(a.a, banco.ID); b.Saidas != 920 || b.SaldoAtual != -920 {
		t.Fatalf("saldo: %+v", b)
	}
	rec = a.ok(200, a.a, "GET", "/centros-de-custo/"+centro+"/resumo", "", nil)
	if !strings.Contains(rec.Body.String(), `"despesasPagas":920.00`) || !strings.Contains(rec.Body.String(), `"despesasPendentes":0.00`) {
		t.Fatalf("resumo pago: %s", rec.Body.String())
	}
	// a conferência noturna chega no mesmo total
	if n, err := a.m.ConferirResumos(context.Background()); err != nil || n != 0 {
		t.Fatalf("conferência: %d %v", n, err)
	}
	// relatórios usam o líquido
	rec = a.ok(200, a.a, "GET", "/contas/fluxo-de-caixa?inicio=2026-12-01&fim=2027-01-31", "", nil)
	if !strings.Contains(rec.Body.String(), `"totalDespesas":920.00`) {
		t.Fatalf("fluxo: %s", rec.Body.String())
	}

	// baixa sem desconto informado mantém o da conta
	var terceira contaComComplementos
	a.ok(201, a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":100,"descricao":"x","categoria":"y",`+
		`"dataVencimento":"2026-12-02","desconto":10}`, &terceira)
	a.erro(422, "FINANCEIRO.DESCONTO_MAIOR_QUE_O_VALOR", a.a, "POST", "/contas/"+terceira.ID+"/pagar", `{"desconto":200}`)
	a.ok(200, a.a, "POST", "/contas/"+terceira.ID+"/pagar", `{}`, &paga)
	if paga.ValorLiquido != 90 || paga.Desconto != 10 {
		t.Fatalf("manter desconto: %+v", paga)
	}

	// exportação com as colunas novas
	rec = a.ok(200, a.a, "GET", "/contas/exportar?etiqueta=cliente%20a", "", nil)
	if !strings.HasSuffix(rec.Body.String(), ";0;01/2027;0,00;0,00;200,00;;\"Obra Norte, Cliente A\"\r\n") {
		t.Fatalf("csv: %q", rec.Body.String())
	}
}

func TestParceladoComComplementos(t *testing.T) {
	a := montar(t, nil)
	var parcelas []contaComComplementos
	a.ok(201, a.a, "POST", "/contas/parcelado", `{"tipo":"DESPESA","valor":300,"parcelas":3,"primeiroVencimento":"2026-12-10",`+
		`"descricao":"Betoneira","categoria":"Equipamento","competencia":"2026-12","formaDePagamento":"CARTAO_CREDITO",`+
		`"etiquetas":["Equipamento"]}`, &parcelas)
	for _, p := range parcelas {
		if *p.Competencia != "2026-12" || *p.FormaDePagamento != "CARTAO_CREDITO" || len(p.Etiquetas) != 1 {
			t.Fatalf("parcela: %+v", p)
		}
	}
	if l := a.listar("/contas?competenciaFim=2026-12"); l.TotalItens != 3 {
		t.Fatalf("competência das parcelas: %+v", l)
	}
}

// Conta gravada antes dos complementos (sem os atributos) continua valendo: líquido = valor.
func TestContaAntigaSemComplementos(t *testing.T) {
	a := montar(t, nil)
	var c contaComComplementos
	a.ok(201, a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":10,"descricao":"x","categoria":"y","dataVencimento":"2026-12-10",`+
		`"desconto":1,"formaDePagamento":"PIX","etiquetas":["a"],"competencia":"2026-10"}`, &c)
	e := tenant.DaRotina(a.empresaA)
	_, err := a.m.c.Atualizar(context.Background(), &dynamodb.UpdateItemInput{
		TableName: aws.String(a.m.tabela), Key: a.m.chave(e, skConta(c.DataVencimento, c.ID)),
		UpdateExpression: aws.String("REMOVE desconto, formaDePagamento, etiquetas, competencia"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var lida paginaDeContas
	a.ok(200, a.a, "GET", "/contas", "", &lida)
	x := lida.Itens[0]
	if x.ValorLiquido != 10 || x.Desconto != 0 || x.Competencia != nil || x.FormaDePagamento != nil || x.Etiquetas == nil {
		t.Fatalf("antiga: %+v", x)
	}
}
