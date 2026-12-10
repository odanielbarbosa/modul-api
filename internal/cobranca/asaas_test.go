package cobranca

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// O cliente fala com um servidor falso no formato do Asaas (nunca com o Asaas de verdade).
func TestClienteDoAsaas(t *testing.T) {
	var pedidos []string
	var corpos []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("access_token") != "chave" || r.Header.Get("User-Agent") == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		pedidos = append(pedidos, r.Method+" "+r.URL.Path)
		var corpo map[string]any
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			_ = json.Unmarshal(b, &corpo)
		}
		corpos = append(corpos, corpo)
		switch r.Method + " " + r.URL.Path {
		case "POST /v3/customers":
			if corpo["cpfCnpj"] == "" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"errors":[{"code":"invalid_cpfCnpj","description":"CPF/CNPJ inválido."}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"object":"customer","id":"cus_1"}`))
		case "POST /v3/customers/cus_1":
			_, _ = w.Write([]byte(`{"object":"customer","id":"cus_1"}`))
		case "POST /v3/subscriptions":
			if _, pix := corpo["pixAutomaticAuthorizationMode"]; pix && corpo["description"] == "sem-pix" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"errors":[{"code":"invalid_action","description":"Você não possui permissão para utilizar este recurso. Entre em contato com seu gerente de contas."}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"object":"subscription","id":"sub_1"}`))
		case "GET /v3/subscriptions/sub_1/payments":
			_, _ = w.Write([]byte(`{"data":[{"id":"pay_2","dueDate":"2027-01-07","value":49.9,"invoiceUrl":"u2"},` +
				`{"id":"pay_1","subscription":"sub_1","customer":"cus_1","dueDate":"2026-12-07","value":49.9,` +
				`"billingType":"UNDEFINED","status":"PENDING","invoiceUrl":"https://sandbox.asaas.com/i/1"}]}`))
		case "POST /v3/checkouts":
			if d, ok := corpo["customerData"].(map[string]any); ok && d["name"] == "Recusa" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"errors":[{"code":"invalid_customerData","description":"Dados inválidos."}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"chk-1","link":"https://sandbox.asaas.com/checkoutSession/show/chk-1"}`))
		case "GET /v3/subscriptions/sub_1":
			_, _ = w.Write([]byte(`{"id":"sub_1","customer":"cus_1","checkoutSession":"chk-1"}`))
		case "DELETE /v3/subscriptions/sub_1":
			_, _ = w.Write([]byte(`{"deleted":true,"id":"sub_1"}`))
		case "DELETE /v3/subscriptions/sub_sumiu":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	a := NovoAsaas(srv.URL+"/v3/", "chave")

	if id, err := a.CriarCliente(ctx, ClienteNovo{Nome: "A", CpfCnpj: "11222333000181", Referencia: "e"}); err != nil || id != "cus_1" {
		t.Fatalf("cliente: %q %v", id, err)
	}
	if _, temEmail := corpos[0]["email"]; temEmail {
		t.Fatal("mandou e-mail vazio")
	}
	_, err := a.CriarCliente(ctx, ClienteNovo{Nome: "A"})
	var e *erros.Erro
	if !errors.As(err, &e) || e.Codigo != "COBRANCA.ASAAS_RECUSOU" || !strings.Contains(e.Mensagem, "CPF/CNPJ inválido.") {
		t.Fatalf("recusa: %v", err)
	}

	if id, err := a.CriarAssinatura(ctx, AssinaturaNova{Cliente: "cus_1", Ciclo: cicloMensalDoAsaas, Vencimento: "2026-12-07",
		Descricao: "d", Referencia: "e", Valor: 4990}); err != nil || id != "sub_1" {
		t.Fatalf("assinatura: %q %v", id, err)
	}
	b, _ := json.Marshal(corpos[2])
	if !strings.Contains(string(b), `"billingType":"UNDEFINED"`) || !strings.Contains(string(b), `"value":49.9`) ||
		!strings.Contains(string(b), `"cycle":"MONTHLY"`) || !strings.Contains(string(b), `"pixAutomaticAuthorizationMode":"OPTIONAL"`) {
		t.Fatalf("corpo da assinatura: %s", b)
	}
	c, err := a.PrimeiraCobranca(ctx, "sub_1")
	if err != nil || c.ID != "pay_1" || c.Link != "https://sandbox.asaas.com/i/1" || c.Valor != 4990 || c.Assinatura != "sub_1" {
		t.Fatalf("primeira: %+v %v", c, err)
	}

	k, err := a.CriarCheckout(ctx, CheckoutNovo{Pagador: ClienteNovo{Nome: "Beta Ltda", CpfCnpj: "11222333000181", Telefone: "47988887777",
		Endereco: &EnderecoDoPagador{Cep: "89000000", Logradouro: "Rua A", Numero: "10", Bairro: "Centro"}}, Ciclo: cicloAnualDoAsaas, Vencimento: "2026-12-07",
		Nome: "Plano com um nome bem comprido demais", Valor: 49900, URLDeSucesso: "s", URLDeCancelamento: "c"})
	if err != nil || k.ID != "chk-1" || !strings.HasSuffix(k.Link, "/chk-1") {
		t.Fatalf("checkout: %+v %v", k, err)
	}
	b, _ = json.Marshal(corpos[4])
	if !strings.Contains(string(b), `"chargeTypes":["RECURRENT"]`) || !strings.Contains(string(b), `"billingTypes":["CREDIT_CARD"]`) ||
		!strings.Contains(string(b), `"name":"Plano com um nome bem comprido"`) || !strings.Contains(string(b), `"cycle":"YEARLY"`) || strings.Contains(string(b), `"customer"`) ||
		!strings.Contains(string(b), `"customerData":{"address":"Rua A","addressNumber":"10","cpfCnpj":"11222333000181",`+
			`"name":"Beta Ltda","phone":"47988887777","phoneNumber":"47988887777","postalCode":"89000000","province":"Centro"}`) {
		t.Fatalf("corpo do checkout: %s", b)
	}

	// customerData recusado: cria sem ele
	n0 := len(pedidos)
	if k, err := a.CriarCheckout(ctx, CheckoutNovo{Pagador: ClienteNovo{Nome: "Recusa"}, Ciclo: cicloMensalDoAsaas,
		Vencimento: "2026-12-07", Nome: "P", Valor: 500}); err != nil || k.ID != "chk-1" || len(pedidos)-n0 != 2 {
		t.Fatalf("checkout sem customerData: %+v %v %v", k, err, pedidos[n0:])
	}
	if _, tem := corpos[len(corpos)-1]["customerData"]; tem {
		t.Fatal("a segunda tentativa levou o customerData")
	}

	if s, err := a.BuscarAssinatura(ctx, "sub_1"); err != nil || s.Checkout != "chk-1" || s.Cliente != "cus_1" {
		t.Fatalf("buscar: %+v %v", s, err)
	}
	if err := a.CancelarAssinatura(ctx, "sub_1"); err != nil {
		t.Fatal(err)
	}
	if err := a.CancelarAssinatura(ctx, "sub_sumiu"); err != nil {
		t.Fatalf("já removida: %v", err)
	}
	// conta sem Pix Automático: recusa com ele, cria sem ele e não pede mais
	n := len(pedidos)
	if id, err := a.CriarAssinatura(ctx, AssinaturaNova{Cliente: "cus_1", Ciclo: cicloMensalDoAsaas, Vencimento: "2026-12-07",
		Descricao: "sem-pix", Referencia: "e", Valor: 4990}); err != nil || id != "sub_1" {
		t.Fatalf("assinatura sem pix automático: %q %v", id, err)
	}
	if _, pix := corpos[len(corpos)-1]["pixAutomaticAuthorizationMode"]; pix || len(pedidos)-n != 2 {
		t.Fatalf("esperava 2 pedidos, o último sem Pix Automático: %v", pedidos[n:])
	}
	n = len(pedidos)
	if _, err := a.CriarAssinatura(ctx, AssinaturaNova{Cliente: "cus_1", Ciclo: cicloMensalDoAsaas, Vencimento: "2026-12-07",
		Descricao: "d", Referencia: "e", Valor: 4990}); err != nil || len(pedidos)-n != 1 {
		t.Fatalf("depois da recusa, um pedido só: %v %v", pedidos[n:], err)
	}
	if _, pix := corpos[len(corpos)-1]["pixAutomaticAuthorizationMode"]; pix {
		t.Fatal("voltou a pedir o Pix Automático")
	}

	if err := a.AtualizarCliente(ctx, "cus_1", ClienteNovo{Nome: "A", CpfCnpj: "11222333000181", Telefone: "47988887777",
		Endereco: &EnderecoDoPagador{Cep: "89000000", Logradouro: "Rua A", Numero: "10", Bairro: "Centro"}}); err != nil {
		t.Fatalf("atualizar: %v", err)
	}
	if c := corpos[len(corpos)-1]; c["mobilePhone"] != "47988887777" || c["postalCode"] != "89000000" ||
		c["addressNumber"] != "10" || c["province"] != "Centro" {
		t.Fatalf("corpo do cliente: %v", c)
	}
	_, err = a.BuscarAssinatura(ctx, "sub_erro")
	if !errors.As(err, &e) || e.Codigo != "COBRANCA.ASAAS_INDISPONIVEL" {
		t.Fatalf("5xx: %v", err)
	}
	if _, err := NovoAsaas(srv.URL+"/v3", "outra").CriarCliente(ctx, ClienteNovo{CpfCnpj: "1"}); !errors.As(err, &e) ||
		e.Codigo != "COBRANCA.ASAAS_INDISPONIVEL" {
		t.Fatalf("chave errada: %v", err)
	}
}

func TestValoresDoAsaas(t *testing.T) {
	for texto, quer := range map[string]int64{"49.9": 4990, "49.90": 4990, "50": 5000, "0.05": 5, "x": 0, "-1": 0} {
		if veio := centavos(json.Number(texto)); veio != quer {
			t.Errorf("%s: %d", texto, veio)
		}
	}
	if reais(4990) != "49.90" || reais(5) != "0.05" {
		t.Error("reais")
	}
}
