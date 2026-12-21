package cobranca

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

const tokenDoWebhook = "segredo-do-webhook"

// vigente aceita todo token: a conferência é da plataforma, testada lá.
type vigente struct{}

func (vigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

// licencasFalsas guarda o plano pago de cada empresa em memória.
type licencasFalsas struct {
	mu         sync.Mutex
	planos     []licencasapi.PlanoAVenda
	situacao   map[string]licencasapi.SituacaoDoPlano
	renovacoes int
}

func (l *licencasFalsas) PlanosAVenda(context.Context) ([]licencasapi.PlanoAVenda, error) {
	return l.planos, nil
}

func (l *licencasFalsas) SituacaoDoPlano(_ context.Context, e tenant.EmpresaID) (licencasapi.SituacaoDoPlano, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.situacao[e.String()], nil
}

func (l *licencasFalsas) RenovarPlanoPago(_ context.Context, e tenant.EmpresaID, plano, ate string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.situacao[e.String()]
	if s.PlanoID != plano || ate > s.ValidoAte {
		s.ValidoAte = ate
	}
	s.PlanoID = plano
	l.situacao[e.String()] = s
	l.renovacoes++
	return nil
}

func (l *licencasFalsas) EncerrarPlanoPago(_ context.Context, e tenant.EmpresaID) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := l.situacao[e.String()]
	s.ValidoAte = "2026-12-06"
	l.situacao[e.String()] = s
	return nil
}

// empresasFalsas: a empresa A tem CNPJ, a B não.
type empresasFalsas map[string]Pagador

// Titular: nos testes da cobrança, toda empresa é titular de si mesma.
func (e empresasFalsas) Titular(_ context.Context, id tenant.EmpresaID) (tenant.EmpresaID, error) {
	return id, nil
}

func (e empresasFalsas) Pagador(_ context.Context, id tenant.EmpresaID, _ string) (Pagador, bool, error) {
	p, ok := e[id.String()]
	return p, ok, nil
}

// asaasFalso guarda o que foi pedido ao Asaas.
type asaasFalso struct {
	mu          sync.Mutex
	n           int
	clientes    []ClienteNovo
	atualizados []string
	assinaturas []AssinaturaNova
	checkouts   []CheckoutNovo
	canceladas  []string
	// falharCancelar: quantos cancelamentos seguidos o Asaas recusa (fora do ar).
	falharCancelar int
	// criadaPeloCheckout: a assinatura que o Asaas cria quando o checkout é pago (sub → checkout).
	criadaPeloCheckout map[string]string
}

func (f *asaasFalso) id(prefixo string) string {
	f.n++
	return prefixo + strconv.Itoa(f.n)
}

func (f *asaasFalso) CriarCliente(_ context.Context, c ClienteNovo) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clientes = append(f.clientes, c)
	return f.id("cus_"), nil
}

func (f *asaasFalso) AtualizarCliente(_ context.Context, id string, c ClienteNovo) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.atualizados = append(f.atualizados, id+" "+c.Telefone)
	return nil
}

func (f *asaasFalso) CriarAssinatura(_ context.Context, a AssinaturaNova) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.assinaturas = append(f.assinaturas, a)
	return f.id("sub_"), nil
}

func (f *asaasFalso) PrimeiraCobranca(_ context.Context, assinatura string) (FaturaDoAsaas, error) {
	return FaturaDoAsaas{ID: "pay_" + assinatura, Link: "https://asaas.test/i/" + assinatura}, nil
}

func (f *asaasFalso) CriarCheckout(_ context.Context, c CheckoutNovo) (CheckoutCriado, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkouts = append(f.checkouts, c)
	id := f.id("chk_")
	return CheckoutCriado{ID: id, Link: "https://asaas.test/c/" + id}, nil
}

func (f *asaasFalso) BuscarAssinatura(_ context.Context, id string) (AssinaturaDoAsaas, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return AssinaturaDoAsaas{ID: id, Checkout: f.criadaPeloCheckout[id]}, nil
}

func (f *asaasFalso) CancelarAssinatura(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.falharCancelar > 0 {
		f.falharCancelar--
		return errors.New("asaas fora do ar")
	}
	f.canceladas = append(f.canceladas, id)
	return nil
}

type ambiente struct {
	t        *testing.T
	h        http.Handler
	m        *Modulo
	asaas    *asaasFalso
	licencas *licencasFalsas
	emissor  *auth.Emissor
	empresaA uuid.UUID
	empresaB uuid.UUID
	gestorA  string
	leitorA  string
	gestorB  string
	operador string
}

var precoMensal, precoAnual = int64(9990), int64(99900)

func montar(t *testing.T, comAsaas bool) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), 15*time.Minute, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	a := &ambiente{t: t, emissor: emissor, empresaA: uuid.New(), empresaB: uuid.New(),
		asaas: &asaasFalso{criadaPeloCheckout: map[string]string{}}}
	a.licencas = &licencasFalsas{situacao: map[string]licencasapi.SituacaoDoPlano{
		a.empresaA.String(): {TesteAte: "2026-12-20"},
	}, planos: []licencasapi.PlanoAVenda{
		{ID: "plano-pro", Codigo: "PRO", Nome: "Pro", Modulos: []string{"LIA"}, PrecoMensal: &precoMensal,
			PrecoAnual: &precoAnual},
		{ID: "plano-mensal", Codigo: "MENSAL", Nome: "Só mensal", Modulos: []string{}, PrecoMensal: &precoMensal},
	}}
	empresas := empresasFalsas{
		a.empresaA.String(): {RazaoSocial: "Empresa A Ltda", Cnpj: "11222333000181", Email: "financeiro@a.test",
			Telefone: "47988887777", Endereco: &EnderecoDoPagador{Cep: "89000000", Logradouro: "Rua A", Numero: "10",
				Bairro: "Centro", Cidade: "Blumenau", Uf: "SC"}},
		a.empresaB.String(): {RazaoSocial: "Empresa B"},
	}
	deps := Deps{Dynamo: c, Relogio: r, Licencas: a.licencas, Empresas: empresas}
	if comAsaas {
		deps.Asaas = a.asaas
	}
	a.m = Novo(deps, Config{URLDoApp: "https://app.test", TokenDoWebhook: tokenDoWebhook})
	a.h = app.Handler(app.NovasDeps(c, r, emissor), app.Opcoes{Conferencia: vigente{}}, a.m)
	a.gestorA = a.token(a.empresaA, acessoVer, acessoAssinar)
	a.leitorA = a.token(a.empresaA, acessoVer)
	a.gestorB = a.token(a.empresaB, acessoVer, acessoAssinar)
	a.operador = a.token(uuid.Nil, acessoOperador)
	return a
}

func (a *ambiente) token(empresa uuid.UUID, acessos ...string) string {
	a.t.Helper()
	versao := int64(0)
	tok, err := a.emissor.Emitir(auth.DadosDoToken{UsuarioID: uuid.New(), EmpresaID: empresa, Acessos: acessos, Versao: &versao})
	if err != nil {
		a.t.Fatal(err)
	}
	return tok.Token
}

func (a *ambiente) chamar(metodo, caminho, token, corpo string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	if corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if metodo == http.MethodPost {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func (a *ambiente) erro(rec *httptest.ResponseRecorder, status int, codigo string) {
	a.t.Helper()
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != status || p.Codigo != codigo {
		a.t.Fatalf("esperado %d %s, veio %d %s", status, codigo, rec.Code, rec.Body.String())
	}
}

func (a *ambiente) assinatura(token string) assinaturaJSON {
	a.t.Helper()
	rec := a.chamar("GET", "/cobranca/assinatura", token, "")
	if rec.Code != 200 {
		a.t.Fatalf("GET assinatura: %d %s", rec.Code, rec.Body.String())
	}
	var r assinaturaJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		a.t.Fatal(err)
	}
	return r
}

func (a *ambiente) assinar(token, corpo string) assinaturaJSON {
	a.t.Helper()
	rec := a.chamar("POST", "/cobranca/assinatura", token, corpo)
	if rec.Code != 201 {
		a.t.Fatalf("POST assinatura: %d %s", rec.Code, rec.Body.String())
	}
	var r assinaturaJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		a.t.Fatal(err)
	}
	return r
}

// webhook manda um evento do Asaas com o token certo.
func (a *ambiente) webhook(id, evento, corpo string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest("POST", "/cobranca/webhook/asaas",
		strings.NewReader(`{"id":"`+id+`","event":"`+evento+`",`+corpo+`}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(cabecalhoDoToken, tokenDoWebhook)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func pagamento(id, cliente, assinatura, vencimento, situacao string) string {
	return `"payment":{"id":"` + id + `","customer":"` + cliente + `","subscription":"` + assinatura +
		`","dueDate":"` + vencimento + `","value":99.9,"billingType":"PIX","status":"` + situacao +
		`","invoiceUrl":"https://asaas.test/i/` + id + `"}`
}

type assinadoJSON struct {
	PlanoID, PlanoNome, Ciclo, Forma string
	Valor                            json.Number
	Situacao, Link                   *string
}

type assinaturaJSON struct {
	Situacao       string
	PlanoID        *string
	PlanoNome      *string
	ValidoAte      *string
	TesteAte       *string
	Vigente        *assinadoJSON
	Pendente       *assinadoJSON
	EmAtraso       bool
	CobrancaLigada bool
	Planos         []struct {
		ID          string
		PrecoMensal *json.Number
		PrecoAnual  *json.Number
	}
}

func valor(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// Pix ou boleto: a assinatura nasce pendente com o link da fatura; o pagamento libera o plano até o próximo
// vencimento mais 7 dias; evento repetido não conta duas vezes; atraso e estorno aparecem.
func TestAssinaturaPixBoleto(t *testing.T) {
	a := montar(t, true)
	r := a.assinatura(a.leitorA)
	if r.Situacao != SituacaoEmTeste || valor(r.TesteAte) != "2026-12-20" || !r.CobrancaLigada || len(r.Planos) != 2 ||
		r.Planos[0].PrecoMensal.String() != "99.90" || r.Planos[1].PrecoAnual != nil {
		t.Fatalf("antes de assinar: %+v", r)
	}

	r = a.assinar(a.gestorA, `{"planoId":"plano-pro","ciclo":"MENSAL","forma":"PIX_BOLETO"}`)
	if r.Pendente == nil || valor(r.Pendente.Link) != "https://asaas.test/i/sub_2" || r.Pendente.Valor.String() != "99.90" ||
		r.Vigente != nil || r.Situacao != SituacaoEmTeste {
		t.Fatalf("depois de assinar: %+v %+v", r, r.Pendente)
	}
	if c := a.asaas.clientes; len(c) != 1 || c[0].Nome != "Empresa A Ltda" || c[0].CpfCnpj != "11222333000181" ||
		c[0].Email != "financeiro@a.test" || c[0].Referencia != a.empresaA.String() || c[0].Telefone != "47988887777" ||
		c[0].Endereco == nil || c[0].Endereco.Bairro != "Centro" {
		t.Fatalf("cliente: %+v", a.asaas.clientes)
	}
	if s := a.asaas.assinaturas[0]; s.Cliente != "cus_1" || s.Ciclo != "MONTHLY" || s.Valor != 9990 ||
		s.Vencimento != "2026-12-07" || s.Referencia != a.empresaA.String() {
		t.Fatalf("assinatura: %+v", s)
	}

	// Pedir de novo troca a pendente (a anterior sai do Asaas) e não cria outro cliente.
	r = a.assinar(a.gestorA, `{"planoId":"plano-pro","ciclo":"MENSAL","forma":"PIX_BOLETO"}`)
	if valor(r.Pendente.Link) != "https://asaas.test/i/sub_3" || len(a.asaas.clientes) != 1 ||
		!slices.Equal(a.asaas.canceladas, []string{"sub_2"}) {
		t.Fatalf("segunda: %+v %v", r.Pendente, a.asaas.canceladas)
	}

	// A fatura nasce e vence: fica registrada.
	if rec := a.webhook("evt_1", "PAYMENT_CREATED", pagamento("pay_1", "cus_1", "sub_3", "2026-12-07", "PENDING")); rec.Code != 200 {
		t.Fatalf("webhook: %d %s", rec.Code, rec.Body.String())
	}
	// Pagou: plano até 07/01 + 7 = 14/01/2027.
	for range 2 {
		if rec := a.webhook("evt_2", "PAYMENT_RECEIVED", pagamento("pay_1", "cus_1", "sub_3", "2026-12-07", "RECEIVED")); rec.Code != 200 {
			t.Fatalf("webhook: %d %s", rec.Code, rec.Body.String())
		}
	}
	if a.licencas.renovacoes != 1 {
		t.Fatalf("evento repetido renovou de novo: %d", a.licencas.renovacoes)
	}
	r = a.assinatura(a.leitorA)
	if r.Situacao != SituacaoAtiva || valor(r.ValidoAte) != "2027-01-14" || valor(r.PlanoNome) != "Pro" ||
		r.Pendente != nil || r.Vigente == nil || valor(r.Vigente.Situacao) != AssinaturaAtiva {
		t.Fatalf("depois de pagar: %+v", r)
	}

	// A próxima atrasa.
	a.webhook("evt_3", "PAYMENT_OVERDUE", pagamento("pay_2", "cus_1", "sub_3", "2027-01-07", "OVERDUE"))
	if r = a.assinatura(a.leitorA); r.Situacao != SituacaoEmAtraso || !r.EmAtraso {
		t.Fatalf("atraso: %+v", r)
	}
	rec := a.chamar("GET", "/cobranca/cobrancas", a.leitorA, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":"pay_2","vencimento":"2027-01-07","valor":99.90`) ||
		strings.Index(rec.Body.String(), "pay_2") > strings.Index(rec.Body.String(), "pay_1") {
		t.Fatalf("cobranças: %s", rec.Body.String())
	}

	// Recebido: só a paga conta (a atrasada não), e o estorno tira.
	recebido := func() int64 {
		v, err := a.m.Recebido(context.Background(), tenant.ParaOperador(a.empresaA))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := recebido(); v != 9990 {
		t.Fatalf("recebido: %d", v)
	}

	// Estorno: o plano vence.
	a.webhook("evt_4", "PAYMENT_REFUNDED", pagamento("pay_1", "cus_1", "sub_3", "2026-12-07", "REFUNDED"))
	if v := recebido(); v != 0 {
		t.Fatalf("recebido depois do estorno: %d", v)
	}
	if s := a.licencas.situacao[a.empresaA.String()]; s.ValidoAte != "2026-12-06" {
		t.Fatalf("estorno: %+v", s)
	}
}

// Cartão: checkout recorrente; o Asaas cria a assinatura no pagamento e o webhook a liga ao checkout. A nova vigente
// cancela a anterior no Asaas.
func TestAssinaturaCartao(t *testing.T) {
	a := montar(t, true)
	r := a.assinar(a.gestorA, `{"planoId":"plano-pro","ciclo":"ANUAL","forma":"CARTAO"}`)
	if r.Pendente == nil || valor(r.Pendente.Link) != "https://asaas.test/c/chk_2" || r.Pendente.Valor.String() != "999.00" {
		t.Fatalf("checkout: %+v", r.Pendente)
	}
	if c := a.asaas.checkouts[0]; c.Pagador.CpfCnpj == "" || c.Pagador.Telefone != "47988887777" ||
		c.Pagador.Endereco == nil || c.Pagador.Endereco.Cep != "89000000" || c.Ciclo != "YEARLY" || c.Valor != 99900 ||
		c.URLDeSucesso != "https://app.test/assinatura?pagamento=concluido" || c.URLDeCancelamento != "https://app.test/assinatura" {
		t.Fatalf("checkout pedido: %+v", c)
	}

	// O pagamento chega antes do SUBSCRIPTION_CREATED: a assinatura é achada pelo checkout no Asaas.
	a.asaas.criadaPeloCheckout["sub_cartao"] = "chk_2"
	if rec := a.webhook("evt_1", "PAYMENT_CONFIRMED", pagamento("pay_1", "cus_1", "sub_cartao", "2026-12-07", "CONFIRMED")); rec.Code != 200 {
		t.Fatalf("webhook: %d %s", rec.Code, rec.Body.String())
	}
	r = a.assinatura(a.leitorA)
	if r.Situacao != SituacaoAtiva || valor(r.ValidoAte) != "2027-12-14" || r.Pendente != nil ||
		r.Vigente == nil || r.Vigente.Forma != FormaCartao || r.Vigente.Ciclo != CicloAnual {
		t.Fatalf("depois do cartão: %+v %+v", r, r.Vigente)
	}
	// Mesma assinatura de novo → 409.
	a.erro(a.chamar("POST", "/cobranca/assinatura", a.gestorA, `{"planoId":"plano-pro","ciclo":"ANUAL","forma":"CARTAO"}`),
		409, "COBRANCA.JA_ASSINADO")

	// Troca para Pix mensal: a de cartão só sai quando a nova é paga.
	a.assinar(a.gestorA, `{"planoId":"plano-mensal","ciclo":"MENSAL","forma":"PIX_BOLETO"}`)
	if len(a.asaas.canceladas) != 0 {
		t.Fatalf("cancelou antes do pagamento: %v", a.asaas.canceladas)
	}
	a.webhook("evt_2", "PAYMENT_RECEIVED", pagamento("pay_2", "cus_1", "sub_3", "2026-12-07", "RECEIVED"))
	if !slices.Equal(a.asaas.canceladas, []string{"sub_cartao"}) {
		t.Fatalf("anterior não cancelada: %v", a.asaas.canceladas)
	}
	r = a.assinatura(a.leitorA)
	if valor(r.PlanoID) != "plano-mensal" || r.Vigente.Forma != FormaPixBoleto || valor(r.ValidoAte) != "2027-01-14" {
		t.Fatalf("troca: %+v", r)
	}
	// O Asaas avisa que a de cartão saiu: não mexe na vigente nova.
	a.webhook("evt_3", "SUBSCRIPTION_DELETED", `"subscription":{"id":"sub_cartao"}`)
	if r = a.assinatura(a.leitorA); valor(r.Vigente.Situacao) != AssinaturaAtiva {
		t.Fatalf("vigente mexida: %+v", r.Vigente)
	}

	// Cancelar: sai do Asaas e vale até o fim do pago.
	if rec := a.chamar("DELETE", "/cobranca/assinatura", a.gestorA, ""); rec.Code != 204 {
		t.Fatalf("cancelar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar("DELETE", "/cobranca/assinatura", a.gestorA, ""); rec.Code != 204 {
		t.Fatalf("cancelar de novo: %d", rec.Code)
	}
	if r = a.assinatura(a.leitorA); r.Situacao != SituacaoCancelada || valor(r.ValidoAte) != "2027-01-14" ||
		!slices.Equal(a.asaas.canceladas, []string{"sub_cartao", "sub_3"}) {
		t.Fatalf("cancelada: %+v %v", r, a.asaas.canceladas)
	}

	// O operador vê a assinatura e as cobranças.
	rec := a.chamar("GET", "/cobranca/empresas/"+a.empresaA.String(), a.operador, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"situacao":"CANCELADA"`) ||
		!strings.Contains(rec.Body.String(), `"id":"pay_2"`) || !strings.Contains(rec.Body.String(), `"planos":[]`) {
		t.Fatalf("operador: %d %s", rec.Code, rec.Body.String())
	}
	a.erro(a.chamar("GET", "/cobranca/empresas/"+a.empresaA.String(), a.gestorA, ""), 403, "COMUM.ACESSO_NEGADO")
	// a segunda assinatura reaproveita o cliente e regrava nele o telefone e o endereço
	if len(a.asaas.clientes) != 1 || len(a.asaas.atualizados) != 1 || a.asaas.atualizados[0] != "cus_1 47988887777" {
		t.Fatalf("cliente: criados %d, atualizados %v", len(a.asaas.clientes), a.asaas.atualizados)
	}
}

func TestRecusas(t *testing.T) {
	a := montar(t, true)
	pedido := `{"planoId":"plano-pro","ciclo":"MENSAL","forma":"PIX_BOLETO"}`
	a.erro(a.chamar("POST", "/cobranca/assinatura", a.leitorA, pedido), 403, "COMUM.ACESSO_NEGADO")
	a.erro(a.chamar("POST", "/cobranca/assinatura", a.operador, pedido), 403, "COMUM.ACESSO_NEGADO")
	a.erro(a.chamar("POST", "/cobranca/assinatura", a.gestorA, `{"planoId":"plano-mensal","ciclo":"ANUAL","forma":"CARTAO"}`),
		422, "COBRANCA.PLANO_INDISPONIVEL")
	a.erro(a.chamar("POST", "/cobranca/assinatura", a.gestorA, `{"planoId":"outro","ciclo":"MENSAL","forma":"CARTAO"}`),
		422, "COBRANCA.PLANO_INDISPONIVEL")
	a.erro(a.chamar("POST", "/cobranca/assinatura", a.gestorA, `{"planoId":"plano-pro","ciclo":"SEMANAL","forma":"CARTAO"}`),
		400, "COMUM.DADOS_INVALIDOS")
	a.erro(a.chamar("POST", "/cobranca/assinatura", a.gestorB, pedido), 422, "COBRANCA.CADASTRO_INCOMPLETO")
	if len(a.asaas.clientes) != 0 {
		t.Fatal("chamou o Asaas numa recusa")
	}
	if r := a.assinatura(a.gestorB); r.Situacao != SituacaoSemAssinatura {
		t.Fatalf("B: %+v", r)
	}

	// Webhook sem o token certo.
	req := httptest.NewRequest("POST", "/cobranca/webhook/asaas", strings.NewReader(`{"id":"evt_1","event":"PAYMENT_RECEIVED"}`))
	req.Header.Set(cabecalhoDoToken, "errado")
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	a.erro(rec, 401, "COBRANCA.WEBHOOK_NAO_AUTORIZADO")
	// De cliente que não é nosso: ignora com 200 (senão a fila do Asaas para).
	if rec := a.webhook("evt_x", "PAYMENT_RECEIVED", pagamento("pay_x", "cus_x", "sub_x", "2026-12-07", "RECEIVED")); rec.Code != 200 ||
		a.licencas.renovacoes != 0 {
		t.Fatalf("estranho: %d %d", rec.Code, a.licencas.renovacoes)
	}
	a.erro(a.webhook("evt_y", "", `"x":1`), 400, "COMUM.REQUISICAO_INVALIDA")

	// Sem o Asaas configurado: mostra os planos e não deixa assinar.
	d := montar(t, false)
	if r := d.assinatura(d.leitorA); r.CobrancaLigada || len(r.Planos) != 2 {
		t.Fatalf("desligada: %+v", r)
	}
	d.erro(d.chamar("POST", "/cobranca/assinatura", d.gestorA, pedido), 503, "COBRANCA.DESLIGADA")
	d.m.cfg.TokenDoWebhook = ""
	d.erro(d.webhook("evt_1", "PAYMENT_RECEIVED", pagamento("p", "c", "s", "2026-12-07", "RECEIVED")), 401,
		"COBRANCA.WEBHOOK_NAO_AUTORIZADO")
}

func TestFimDoPeriodo(t *testing.T) {
	casos := map[[2]string]string{
		{"2026-12-07", CicloMensal}: "2027-01-14",
		{"2026-01-31", CicloMensal}: "2026-03-10", // 31/01 + 1 mês = 03/03 (Go normaliza) + 7
		{"2026-12-07", CicloAnual}:  "2027-12-14",
	}
	for c, quer := range casos {
		if veio, ok := fimDoPeriodo(c[0], c[1]); !ok || veio != quer {
			t.Errorf("%v: %s, quer %s", c, veio, quer)
		}
	}
	if _, ok := fimDoPeriodo("", CicloMensal); ok {
		t.Error("vencimento vazio")
	}
}

// Troca de plano com o Asaas fora do ar na hora de cancelar a antiga: o webhook falha, o Asaas reenvia e a antiga é
// cancelada na nova tentativa (antes ela ficava para sempre e o cliente pagava as duas).
func TestTrocaDePlanoCancelaAAntigaMesmoComFalha(t *testing.T) {
	a := montar(t, true)
	a.assinar(a.gestorA, `{"planoId":"plano-pro","ciclo":"ANUAL","forma":"CARTAO"}`)
	a.asaas.criadaPeloCheckout["sub_cartao"] = "chk_2"
	if rec := a.webhook("evt_1", "PAYMENT_CONFIRMED", pagamento("pay_1", "cus_1", "sub_cartao", "2026-12-07", "CONFIRMED")); rec.Code != 200 {
		t.Fatalf("webhook: %d %s", rec.Code, rec.Body.String())
	}
	a.assinar(a.gestorA, `{"planoId":"plano-mensal","ciclo":"MENSAL","forma":"PIX_BOLETO"}`)

	a.asaas.falharCancelar = 1
	if rec := a.webhook("evt_2", "PAYMENT_RECEIVED", pagamento("pay_2", "cus_1", "sub_3", "2026-12-07", "RECEIVED")); rec.Code < 500 {
		t.Fatalf("falha do asaas devia pedir o reenvio: %d %s", rec.Code, rec.Body.String())
	}
	if len(a.asaas.canceladas) != 0 {
		t.Fatalf("canceladas: %v", a.asaas.canceladas)
	}
	// O Asaas reenvia o mesmo evento: a nova já é a vigente, mas a antiga continua na fila e sai agora.
	if rec := a.webhook("evt_2", "PAYMENT_RECEIVED", pagamento("pay_2", "cus_1", "sub_3", "2026-12-07", "RECEIVED")); rec.Code != 200 {
		t.Fatalf("reenvio: %d %s", rec.Code, rec.Body.String())
	}
	if !slices.Equal(a.asaas.canceladas, []string{"sub_cartao"}) {
		t.Fatalf("antiga não cancelada: %v", a.asaas.canceladas)
	}
	// O pagamento do mês seguinte não cancela nada de novo.
	a.webhook("evt_3", "PAYMENT_RECEIVED", pagamento("pay_3", "cus_1", "sub_3", "2027-01-07", "RECEIVED"))
	if !slices.Equal(a.asaas.canceladas, []string{"sub_cartao"}) {
		t.Fatalf("cancelou de novo: %v", a.asaas.canceladas)
	}
	if r := a.assinatura(a.leitorA); valor(r.PlanoID) != "plano-mensal" || valor(r.Vigente.Situacao) != AssinaturaAtiva {
		t.Fatalf("vigente: %+v", r)
	}
}
