package cobranca

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// Gateway é o que a cobrança usa do Asaas. O Asaas de verdade é o *Asaas; os testes usam um falso.
type Gateway interface {
	CriarCliente(ctx context.Context, c ClienteNovo) (string, error)
	// AtualizarCliente regrava os dados do cliente (o telefone e o endereço podem ter chegado depois).
	AtualizarCliente(ctx context.Context, id string, c ClienteNovo) error
	// CriarAssinatura cria a assinatura de Pix ou boleto (billingType UNDEFINED, com Pix Automático opcional).
	CriarAssinatura(ctx context.Context, a AssinaturaNova) (string, error)
	// PrimeiraCobranca é a cobrança que a assinatura acabou de gerar (o link da fatura).
	PrimeiraCobranca(ctx context.Context, assinatura string) (FaturaDoAsaas, error)
	// CriarCheckout cria o checkout recorrente de cartão: o Asaas cria a assinatura quando o pagador conclui.
	CriarCheckout(ctx context.Context, c CheckoutNovo) (CheckoutCriado, error)
	// BuscarAssinatura devolve a assinatura, com o checkout que a criou (se veio de um).
	BuscarAssinatura(ctx context.Context, id string) (AssinaturaDoAsaas, error)
	// CancelarAssinatura remove a assinatura (as cobranças pendentes dela somem). Já removida = sucesso.
	CancelarAssinatura(ctx context.Context, id string) error
}

// Ciclos do Asaas.
const (
	cicloMensalDoAsaas = "MONTHLY"
	cicloAnualDoAsaas  = "YEARLY"
)

// ClienteNovo é o cliente do Asaas da empresa (o pagador): razão social e CNPJ do cadastro.
type ClienteNovo struct {
	Nome, CpfCnpj, Email, Referencia string
	// Telefone (só dígitos, DDD + número) e Endereco: opcionais.
	Telefone string
	Endereco *EnderecoDoPagador
}

// EnderecoDoPagador é o endereço da empresa, como o cadastro da plataforma guarda (CEP só com dígitos).
type EnderecoDoPagador struct {
	Cep, Logradouro, Numero, Complemento, Bairro, Cidade, Uf string
}

// AssinaturaNova é a assinatura de Pix ou boleto. Valor em centavos, vencimento AAAA-MM-DD.
type AssinaturaNova struct {
	Cliente, Ciclo, Vencimento, Descricao, Referencia string
	Valor                                             int64
}

// CheckoutNovo é o checkout recorrente de cartão.
type CheckoutNovo struct {
	// Pagador preenche a tela do checkout (nome, CPF/CNPJ e e-mail); o resto o pagador informa lá.
	Pagador                                        ClienteNovo
	Ciclo, Vencimento, Nome, Descricao, Referencia string
	Valor                                          int64
	URLDeSucesso, URLDeCancelamento                string
}

// CheckoutCriado é o id e o link do checkout.
type CheckoutCriado struct{ ID, Link string }

// AssinaturaDoAsaas é o que interessa de uma assinatura do Asaas.
type AssinaturaDoAsaas struct{ ID, Cliente, Checkout string }

// FaturaDoAsaas é o que interessa de uma cobrança do Asaas.
type FaturaDoAsaas struct {
	ID, Assinatura, Cliente, Vencimento, Forma, Situacao, Link, Referencia string
	Valor                                                                  int64
}

// Asaas é o Gateway pela API v3 do Asaas (autenticação pelo cabeçalho access_token).
type Asaas struct {
	url, chave string
	http       *http.Client
	// semPixAutomatico: a conta recusou o Pix Automático; as assinaturas saem sem ele.
	semPixAutomatico atomic.Bool
}

// NovoAsaas cria o cliente. endereco é a base da API com o /v3 (no sandbox, https://api-sandbox.asaas.com/v3).
func NovoAsaas(endereco, chave string) *Asaas {
	// O Asaas pede ao menos 60 s na criação e nada de repetir sozinho: uma repetição pode duplicar a assinatura.
	return &Asaas{url: strings.TrimRight(endereco, "/"), chave: chave, http: &http.Client{Timeout: 60 * time.Second}}
}

// imagemDoItem é o PNG 1x1 transparente que vai como imagem do item do checkout (o esquema do Asaas a exige).
const imagemDoItem = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

// CriarCliente cria o cliente e devolve o id (cus_...).
func (a *Asaas) CriarCliente(ctx context.Context, c ClienteNovo) (string, error) {
	var r struct {
		ID string `json:"id"`
	}
	return r.ID, a.chamar(ctx, http.MethodPost, "/customers", corpoDoCliente(c), &r)
}

// AtualizarCliente regrava os dados do cliente.
func (a *Asaas) AtualizarCliente(ctx context.Context, id string, c ClienteNovo) error {
	return a.chamar(ctx, http.MethodPost, "/customers/"+url.PathEscape(id), corpoDoCliente(c), nil)
}

// corpoDoCliente é o cliente do Asaas: celular (11 dígitos) em mobilePhone, fixo em phone.
func corpoDoCliente(c ClienteNovo) map[string]any {
	corpo := map[string]any{"name": c.Nome, "cpfCnpj": c.CpfCnpj}
	if c.Referencia != "" {
		corpo["externalReference"] = c.Referencia
	}
	if c.Email != "" {
		corpo["email"] = c.Email
	}
	if len(c.Telefone) == 11 {
		corpo["mobilePhone"] = c.Telefone
	} else if c.Telefone != "" {
		corpo["phone"] = c.Telefone
	}
	enderecoNoAsaas(corpo, c.Endereco)
	return corpo
}

// enderecoNoAsaas põe o endereço nos campos do Asaas (a cidade o Asaas tira do CEP).
func enderecoNoAsaas(corpo map[string]any, e *EnderecoDoPagador) {
	if e == nil {
		return
	}
	corpo["postalCode"], corpo["address"], corpo["addressNumber"] = e.Cep, e.Logradouro, e.Numero
	corpo["province"] = e.Bairro
	if e.Complemento != "" {
		corpo["complement"] = e.Complemento
	}
}

// CriarAssinatura cria a assinatura de Pix ou boleto e devolve o id (sub_...). Pede o Pix Automático (opcional para
// o pagador); se o Asaas recusar (conta sem o recurso liberado: "Você não possui permissão para utilizar este
// recurso"), cria sem ele, com Pix comum e boleto a cada fatura, e não pede mais até a API reiniciar.
func (a *Asaas) CriarAssinatura(ctx context.Context, n AssinaturaNova) (string, error) {
	corpo := map[string]any{"customer": n.Cliente, "billingType": "UNDEFINED", "value": reais(n.Valor),
		"nextDueDate": n.Vencimento, "cycle": n.Ciclo, "description": n.Descricao, "externalReference": n.Referencia}
	var r struct {
		ID string `json:"id"`
	}
	if !a.semPixAutomatico.Load() {
		corpo["pixAutomaticAuthorizationMode"] = "OPTIONAL"
		err := a.chamar(ctx, http.MethodPost, "/subscriptions", corpo, &r)
		if e, ok := erros.Como(err); !ok || e.Codigo != codigoRecusou || !strings.Contains(e.Mensagem, "permissão") {
			return r.ID, err
		}
		slog.WarnContext(ctx, "asaas recusou a assinatura com Pix Automático: crio sem ele")
		a.semPixAutomatico.Store(true)
		delete(corpo, "pixAutomaticAuthorizationMode")
	}
	return r.ID, a.chamar(ctx, http.MethodPost, "/subscriptions", corpo, &r)
}

// PrimeiraCobranca é a cobrança de vencimento mais cedo da assinatura.
func (a *Asaas) PrimeiraCobranca(ctx context.Context, assinatura string) (FaturaDoAsaas, error) {
	var r struct {
		Data []cobrancaJSON `json:"data"`
	}
	if err := a.chamar(ctx, http.MethodGet, "/subscriptions/"+url.PathEscape(assinatura)+"/payments", nil, &r); err != nil {
		return FaturaDoAsaas{}, err
	}
	if len(r.Data) == 0 {
		return FaturaDoAsaas{}, erroDoAsaas("A assinatura foi criada, mas o Asaas ainda não gerou a cobrança. " +
			"Tente de novo em alguns minutos.")
	}
	primeira := r.Data[0]
	for _, c := range r.Data[1:] {
		if c.DueDate < primeira.DueDate {
			primeira = c
		}
	}
	return primeira.cobranca(), nil
}

// CriarCheckout cria o checkout recorrente de cartão (vale por 60 minutos). Não usa o cliente cadastrado (o Asaas
// exige dele telefone e endereço completo, que não temos): manda os dados que temos em customerData, que só preenchem
// a tela, e o pagador completa o resto lá. Se o Asaas recusar o customerData, cria sem ele (tela em branco). A
// assinatura que o checkout cria é ligada à empresa pelo id do checkout (o vínculo).
func (a *Asaas) CriarCheckout(ctx context.Context, n CheckoutNovo) (CheckoutCriado, error) {
	nome := []rune(n.Nome)
	if len(nome) > 30 {
		nome = nome[:30]
	}
	corpo := map[string]any{
		"billingTypes": []string{"CREDIT_CARD"}, "chargeTypes": []string{"RECURRENT"},
		"minutesToExpire": 60, "externalReference": n.Referencia,
		"callback": map[string]any{"successUrl": n.URLDeSucesso, "cancelUrl": n.URLDeCancelamento,
			"expiredUrl": n.URLDeCancelamento},
		"items": []map[string]any{{"name": string(nome), "description": n.Descricao, "quantity": 1,
			"value": reais(n.Valor), "imageBase64": imagemDoItem}},
		"subscription": map[string]any{"cycle": n.Ciclo, "nextDueDate": n.Vencimento},
	}
	var r struct {
		ID   string `json:"id"`
		Link string `json:"link"`
	}
	if dados := dadosDoPagador(n.Pagador); len(dados) > 0 {
		corpo["customerData"] = dados
		err := a.chamar(ctx, http.MethodPost, "/checkouts", corpo, &r)
		if e, ok := erros.Como(err); !ok || e.Codigo != codigoRecusou {
			return CheckoutCriado{ID: r.ID, Link: r.Link}, err
		}
		slog.WarnContext(ctx, "asaas recusou o checkout com os dados do pagador: crio sem eles")
		delete(corpo, "customerData")
	}
	err := a.chamar(ctx, http.MethodPost, "/checkouts", corpo, &r)
	return CheckoutCriado{ID: r.ID, Link: r.Link}, err
}

// dadosDoPagador é o customerData do checkout, só com o que está preenchido. O Asaas só o aceita completo (celular e
// endereço com CEP, número e bairro); a documentação chama o telefone de phone, e a validação, de phoneNumber: vão os dois.
func dadosDoPagador(p ClienteNovo) map[string]any {
	dados := map[string]any{}
	for campo, valor := range map[string]string{"name": p.Nome, "cpfCnpj": p.CpfCnpj, "email": p.Email,
		"phone": p.Telefone, "phoneNumber": p.Telefone} {
		if valor != "" {
			dados[campo] = valor
		}
	}
	enderecoNoAsaas(dados, p.Endereco)
	return dados
}

// BuscarAssinatura lê a assinatura (com o checkout que a criou).
func (a *Asaas) BuscarAssinatura(ctx context.Context, id string) (AssinaturaDoAsaas, error) {
	var r struct {
		ID              string `json:"id"`
		Customer        string `json:"customer"`
		CheckoutSession string `json:"checkoutSession"`
	}
	err := a.chamar(ctx, http.MethodGet, "/subscriptions/"+url.PathEscape(id), nil, &r)
	return AssinaturaDoAsaas{ID: r.ID, Cliente: r.Customer, Checkout: r.CheckoutSession}, err
}

// CancelarAssinatura remove a assinatura; a que não existe mais conta como removida.
func (a *Asaas) CancelarAssinatura(ctx context.Context, id string) error {
	err := a.chamar(ctx, http.MethodDelete, "/subscriptions/"+url.PathEscape(id), nil, nil)
	if errors.Is(err, errNaoEncontrado) {
		return nil
	}
	return err
}

var errNaoEncontrado = errors.New("asaas: não encontrado")

// codigoRecusou é o erro de um 400 do Asaas (pedido recusado, com a descrição dele).
const codigoRecusou = "COBRANCA.ASAAS_RECUSOU"

// chamar faz a chamada e lê a resposta em r (nil = ignora). 400 do Asaas vira 422 COBRANCA.ASAAS_RECUSOU com a
// descrição dele; o resto (rede, 401, 5xx) vira 503 COBRANCA.ASAAS_INDISPONIVEL.
func (a *Asaas) chamar(ctx context.Context, metodo, caminho string, corpo, r any) error {
	var leitor io.Reader
	if corpo != nil {
		b, err := json.Marshal(corpo)
		if err != nil {
			return err
		}
		leitor = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, metodo, a.url+caminho, leitor)
	if err != nil {
		return err
	}
	req.Header.Set("access_token", a.chave)
	req.Header.Set("User-Agent", "ModulAI")
	req.Header.Set("Accept", "application/json")
	if corpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "asaas fora do alcance", "metodo", metodo, "caminho", caminho, "erro", err)
		return erroDoAsaas("")
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return erroDoAsaas("")
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return errNaoEncontrado
	case resp.StatusCode == http.StatusBadRequest:
		var problema struct {
			Errors []struct {
				Code        string `json:"code"`
				Description string `json:"description"`
			} `json:"errors"`
		}
		_ = json.Unmarshal(b, &problema)
		descricoes := []string{}
		for _, e := range problema.Errors {
			descricoes = append(descricoes, e.Description)
		}
		slog.WarnContext(ctx, "asaas recusou", "metodo", metodo, "caminho", caminho, "erros", descricoes)
		return erros.Novo(erros.RegraDeNegocio, codigoRecusou,
			strings.TrimSpace("O serviço de pagamentos recusou o pedido. "+strings.Join(descricoes, " ")))
	case resp.StatusCode >= 300:
		slog.WarnContext(ctx, "asaas falhou", "metodo", metodo, "caminho", caminho, "status", resp.StatusCode)
		return erroDoAsaas("")
	}
	if r == nil {
		return nil
	}
	if err := json.Unmarshal(b, r); err != nil {
		slog.WarnContext(ctx, "asaas respondeu fora do formato", "caminho", caminho, "erro", err)
		return erroDoAsaas("")
	}
	return nil
}

func erroDoAsaas(detalhe string) error {
	if detalhe == "" {
		detalhe = "O serviço de pagamentos está fora do ar. Tente de novo em alguns minutos."
	}
	return erros.Novo(erros.Indisponivel, "COBRANCA.ASAAS_INDISPONIVEL", detalhe)
}

// cobrancaJSON é a cobrança como o Asaas manda (na API e no webhook).
type cobrancaJSON struct {
	ID                string      `json:"id"`
	Customer          string      `json:"customer"`
	Subscription      string      `json:"subscription"`
	DueDate           string      `json:"dueDate"`
	Value             json.Number `json:"value"`
	BillingType       string      `json:"billingType"`
	Status            string      `json:"status"`
	InvoiceURL        string      `json:"invoiceUrl"`
	ExternalReference string      `json:"externalReference"`
}

func (c cobrancaJSON) cobranca() FaturaDoAsaas {
	return FaturaDoAsaas{ID: c.ID, Assinatura: c.Subscription, Cliente: c.Customer, Vencimento: c.DueDate,
		Forma: c.BillingType, Situacao: c.Status, Link: c.InvoiceURL, Referencia: c.ExternalReference,
		Valor: centavos(c.Value)}
}

// reais escreve centavos como o número que o Asaas espera (49.90).
func reais(v int64) json.Number {
	return json.Number(fmt.Sprintf("%d.%02d", v/100, v%100))
}

// centavos lê o valor do Asaas (49.9); inválido = 0.
func centavos(n json.Number) int64 {
	inteiro, fracao, _ := strings.Cut(n.String(), ".")
	fracao = (fracao + "00")[:2]
	i, err1 := strconv.ParseInt(inteiro, 10, 64)
	f, err2 := strconv.ParseInt(fracao, 10, 64)
	if err1 != nil || err2 != nil || i < 0 {
		return 0
	}
	return i*100 + f
}
