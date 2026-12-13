package financeiro

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

type empresaFixa struct{}

func (empresaFixa) Dados(context.Context, tenant.EmpresaID) (DadosDaEmpresa, bool, error) {
	return DadosDaEmpresa{RazaoSocial: "Construtora Acme Ltda", NomeFantasia: "Acme", Cnpj: "12345678000190",
		Telefone: "11987654321", Endereco: "Rua A, 10 - Centro - São Paulo/SP", Cidade: "São Paulo"}, true, nil
}

func TestPorExtenso(t *testing.T) {
	casos := map[Dinheiro]string{
		1:           "um centavo",
		100:         "um real",
		105:         "um real e cinco centavos",
		10000:       "cem reais",
		15000:       "cento e cinquenta reais",
		150000:      "mil e quinhentos reais",
		123456:      "mil duzentos e trinta e quatro reais e cinquenta e seis centavos",
		2100000:     "vinte e um mil reais",
		100000000:   "um milhão de reais",
		150000000:   "um milhão e quinhentos mil reais",
		230000100:   "dois milhões, trezentos mil e um reais",
		99999999999: "novecentos e noventa e nove milhões, novecentos e noventa e nove mil novecentos e noventa e nove reais e noventa e nove centavos",
	}
	for v, queria := range casos {
		if got := porExtenso(v); got != queria {
			t.Errorf("%d: %q, queria %q", v, got, queria)
		}
	}
	if reaisBr(123456789) != "R$ 1.234.567,89" || reaisBr(5) != "R$ 0,05" {
		t.Fatalf("reaisBr: %s %s", reaisBr(123456789), reaisBr(5))
	}
}

func TestQuemMeDeveERecibo(t *testing.T) {
	a := montar(t, nil) // hoje = 2026-12-07
	a.m.empresas = empresaFixa{}
	var ana, beto comID
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes",
		`{"nome":"Ana Souza","tipo":"CLIENTE","documento":"52998224725","telefone":"11912345678","email":"ana@ex.com"}`, &ana)
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Beto","tipo":"CLIENTE"}`, &beto)
	receita := func(desc, valor, venc, cliente string) lanc {
		corpo := `{"tipo":"RECEITA","descricao":"` + desc + `","valor":` + valor + `,"categoria":"Obras","dataVencimento":"` + venc + `"`
		if cliente != "" {
			corpo += `,"fornecedorOuClienteId":"` + cliente + `"`
		}
		return a.lancar(a.a, corpo+`}`)
	}
	receita("Medição 1", "1000", "2026-11-01", ana.ID)
	receita("Medição 2", "500", "2026-12-01", ana.ID)
	receita("Serviço", "2000", "2026-12-06", beto.ID)
	receita("Avulsa", "300", "2026-10-07", "")
	receita("Futura", "999", "2026-12-07", ana.ID) // vence hoje: ainda não está atrasada
	a.lancar(a.a, `{"tipo":"DESPESA","descricao":"Luz","valor":80,"categoria":"Utilidades","dataVencimento":"2026-11-01"}`)

	var devedores []struct {
		ID         *string `json:"fornecedorOuClienteId"`
		Nome       string  `json:"nome"`
		Telefone   *string `json:"telefone"`
		Email      *string `json:"email"`
		Total      float64 `json:"total"`
		Quantidade int     `json:"quantidade"`
		Atraso     int     `json:"maiorAtrasoEmDias"`
		Antigo     string  `json:"vencimentoMaisAntigo"`
	}
	a.ok(200, a.leitor, "GET", "/contas/quem-me-deve", "", &devedores)
	if len(devedores) != 3 {
		t.Fatalf("devedores: %+v", devedores)
	}
	b, an, sem := devedores[0], devedores[1], devedores[2]
	if b.Nome != "Beto" || b.Total != 2000 || b.Quantidade != 1 || b.Atraso != 1 || b.Telefone != nil {
		t.Fatalf("beto: %+v", b)
	}
	if an.Nome != "Ana Souza" || an.Total != 1500 || an.Quantidade != 2 || an.Atraso != 36 || an.Antigo != "2026-11-01" ||
		an.Telefone == nil || *an.Telefone != "11912345678" || an.Email == nil || *an.Email != "ana@ex.com" {
		t.Fatalf("ana: %+v", an)
	}
	if sem.ID != nil || sem.Nome != semClienteInformado || sem.Total != 300 || sem.Atraso != 61 {
		t.Fatalf("sem cliente: %+v", sem)
	}
	var vazio []any
	a.ok(200, a.b, "GET", "/contas/quem-me-deve", "", &vazio)
	if len(vazio) != 0 {
		t.Fatalf("outra empresa: %+v", vazio)
	}

	// recibo
	paga := receita("Medição 3 (final)", "1500", "2026-12-05", ana.ID)
	a.erro(422, "FINANCEIRO.CONTA_NAO_PAGA", a.leitor, "GET", "/contas/"+paga.ID+"/recibo", "")
	a.ok(200, a.a, "POST", "/contas/"+paga.ID+"/pagar", `{"dataPagamento":"2026-12-05","formaDePagamento":"PIX"}`, nil)
	rec := a.ok(200, a.leitor, "GET", "/contas/"+paga.ID+"/recibo", "", nil)
	if rec.Header().Get("Content-Type") != "application/pdf" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "recibo-") {
		t.Fatalf("cabeçalhos: %v", rec.Header())
	}
	pdf := rec.Body.Bytes()
	for _, trecho := range []string{"%PDF-1.4", "Construtora Acme Ltda", "CNPJ 12.345.678/0001-90",
		"Recebemos de Ana Souza, CPF 529.982.247-25 a import\\342ncia de R$ 1.500,00",
		"quinhentos reais", "Medi\\347\\343o 3 \\(final\\)", "Forma de pagamento: Pix",
		"Data do pagamento: 05/12/2026", "S\\343o Paulo, 5 de dezembro de 2026.", "startxref", "%%EOF"} {
		if !bytes.Contains(pdf, []byte(trecho)) {
			t.Errorf("o PDF não tem %q", trecho)
		}
	}
	if destino := os.Getenv("MODUL_RECIBO_DE_TESTE"); destino != "" {
		_ = os.WriteFile(destino, pdf, 0o600) // para abrir e conferir o desenho à mão
	}
	a.erro(404, "FINANCEIRO.CONTA_NAO_ENCONTRADA", a.b, "GET", "/contas/"+paga.ID+"/recibo", "")

	// despesa paga: quem dá o recibo é o fornecedor, para a empresa
	luz := a.lancar(a.a, `{"tipo":"DESPESA","descricao":"Areia","valor":80,"categoria":"Material","dataVencimento":"2026-12-01","fornecedorOuClienteId":"`+beto.ID+`"}`)
	a.ok(200, a.a, "POST", "/contas/"+luz.ID+"/pagar", `{"dataPagamento":"2026-12-02"}`, nil)
	pdf = a.ok(200, a.a, "GET", "/contas/"+luz.ID+"/recibo", "", nil).Body.Bytes()
	if !bytes.Contains(pdf, []byte("Recebi de Construtora Acme Ltda, CNPJ 12.345.678/0001-90 a import")) ||
		bytes.Contains(pdf, []byte("Forma de pagamento")) {
		t.Fatalf("recibo da despesa: %s", pdf)
	}
}
