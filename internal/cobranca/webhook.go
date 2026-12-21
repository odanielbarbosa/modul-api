package cobranca

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// eventoDoAsaas é o corpo do webhook do Asaas.
type eventoDoAsaas struct {
	ID      string        `json:"id"`
	Evento  string        `json:"event"`
	Payment *cobrancaJSON `json:"payment"`
	// Subscription vem nos eventos SUBSCRIPTION_*.
	Subscription *struct {
		ID              string `json:"id"`
		Customer        string `json:"customer"`
		CheckoutSession string `json:"checkoutSession"`
	} `json:"subscription"`
}

// Eventos que mudam o plano.
var (
	eventosDePagamento = map[string]bool{"PAYMENT_CONFIRMED": true, "PAYMENT_RECEIVED": true}
	eventosDeEstorno   = map[string]bool{"PAYMENT_REFUNDED": true, "PAYMENT_CHARGEBACK_REQUESTED": true,
		"PAYMENT_CHARGEBACK_DISPUTE": true}
	eventosDeFim = map[string]bool{"SUBSCRIPTION_DELETED": true, "SUBSCRIPTION_INACTIVATED": true}
)

var errWebhookSemToken = erros.Novo(erros.NaoAutorizado, "COBRANCA.WEBHOOK_NAO_AUTORIZADO",
	"Token do webhook ausente ou inválido.")

// webhook recebe os eventos do Asaas. Confere o token, trata cada evento uma vez (o Asaas entrega ao menos uma vez) e
// responde 200; erro nosso responde 5xx e o Asaas manda de novo. Evento de quem não conhecemos é ignorado (200).
func (m *Modulo) webhook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	token := r.Header.Get(cabecalhoDoToken)
	if m.cfg.TokenDoWebhook == "" || subtle.ConstantTimeCompare([]byte(token), []byte(m.cfg.TokenDoWebhook)) != 1 {
		slog.WarnContext(ctx, "webhook do asaas recusado: token")
		return errWebhookSemToken
	}
	corpo, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		return err
	}
	var ev eventoDoAsaas
	if err := json.Unmarshal(corpo, &ev); err != nil || ev.ID == "" || ev.Evento == "" {
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "Evento do Asaas fora do formato.")
	}
	tratado, err := m.s.eventoTratado(ctx, ev.ID)
	if err != nil {
		return err
	}
	if !tratado {
		if err := m.tratar(ctx, ev); err != nil {
			slog.ErrorContext(ctx, "webhook do asaas falhou", "evento", ev.Evento, "id", ev.ID, "erro", err)
			return err
		}
		if err := m.s.marcarEvento(ctx, ev.ID, ev.Evento, m.relogio.Agora().UnixMilli()); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusOK)
	return nil
}

func (m *Modulo) tratar(ctx context.Context, ev eventoDoAsaas) error {
	switch {
	case ev.Payment != nil:
		return m.tratarCobranca(ctx, ev.Evento, ev.Payment.cobranca())
	case ev.Subscription != nil && eventosDeFim[ev.Evento]:
		return m.assinaturaEncerrada(ctx, ev.Subscription.ID)
	case ev.Subscription != nil && ev.Evento == "SUBSCRIPTION_CREATED":
		_, _, err := m.vinculoDaAssinatura(ctx, ev.Subscription.ID, ev.Subscription.CheckoutSession)
		return err
	}
	slog.InfoContext(ctx, "evento do asaas ignorado", "evento", ev.Evento)
	return nil
}

// vinculoDaAssinatura acha a empresa e o plano de uma assinatura do Asaas: pelo vínculo gravado quando a criamos ou,
// no cartão, pelo checkout que a criou (aí o vínculo da assinatura é gravado). checkout vazio = pergunta ao Asaas.
func (m *Modulo) vinculoDaAssinatura(ctx context.Context, assinatura, checkout string) (vinculo, bool, error) {
	if assinatura == "" {
		return vinculo{}, false, nil
	}
	v, ok, err := m.s.lerVinculo(ctx, tipoAssinatura, assinatura)
	if err != nil || ok {
		return v, ok, err
	}
	if checkout == "" && m.asaas != nil {
		a, err := m.asaas.BuscarAssinatura(ctx, assinatura)
		if err != nil {
			return vinculo{}, false, err
		}
		checkout = a.Checkout
	}
	v, ok, err = m.s.lerVinculo(ctx, tipoCheckout, checkout)
	if err != nil || !ok {
		return v, ok, err
	}
	return v, true, m.s.gravarGlobal(ctx, tipoAssinatura, assinatura, v)
}

// tratarCobranca guarda a cobrança e, no pagamento, renova o plano; no estorno, encerra.
func (m *Modulo) tratarCobranca(ctx context.Context, evento string, c FaturaDoAsaas) error {
	v, conhecida, err := m.vinculoDaAssinatura(ctx, c.Assinatura, "")
	if err != nil {
		return err
	}
	var e tenant.EmpresaID
	if conhecida {
		e, conhecida = empresaGravada(v.EmpresaID)
	}
	if !conhecida {
		// cobrança avulsa (criada no painel do Asaas): só registra, se o cliente é nosso
		var ok bool
		if e, ok, err = m.s.empresaDoCliente(ctx, c.Cliente); err != nil || !ok {
			slog.WarnContext(ctx, "cobrança do asaas sem empresa", "evento", evento, "cobranca", c.ID)
			return err
		}
	}
	agora := m.relogio.Agora().UnixMilli()
	registro, _, err := m.s.lerCobranca(ctx, e, c.ID)
	if err != nil {
		return err
	}
	registro.ID, registro.Assinatura, registro.Vencimento, registro.Valor = c.ID, c.Assinatura, c.Vencimento, c.Valor
	registro.Forma, registro.Situacao, registro.AtualizadaEm = c.Forma, c.Situacao, agora
	if c.Link != "" {
		registro.Link = c.Link
	}
	if conhecida {
		registro.PlanoNome = v.PlanoNome
	}
	if eventosDePagamento[evento] && registro.PagaEm == 0 {
		registro.PagaEm = agora
	}
	if evento == "PAYMENT_DELETED" {
		registro.Situacao = "DELETED"
	}
	if err := m.s.gravarCobranca(ctx, e, registro); err != nil {
		return err
	}
	switch {
	case eventosDePagamento[evento] && conhecida:
		return m.pago(ctx, e, v, c)
	case eventosDeEstorno[evento] && conhecida:
		slog.InfoContext(ctx, "plano encerrado por estorno", "evento", evento, "cobranca", c.ID)
		return m.licencas.EncerrarPlanoPago(ctx, e)
	}
	return nil
}

// pago renova o plano até o fim do período pago mais a tolerância e, no primeiro pagamento de uma assinatura nova,
// faz dela a vigente (cancelando a anterior no Asaas).
func (m *Modulo) pago(ctx context.Context, e tenant.EmpresaID, v vinculo, c FaturaDoAsaas) error {
	ate, ok := fimDoPeriodo(c.Vencimento, v.Ciclo)
	if !ok {
		slog.WarnContext(ctx, "cobrança do asaas sem vencimento", "cobranca", c.ID)
		return nil
	}
	var aCancelar []string
	if _, err := m.s.alterarAssinatura(ctx, e, func(a *assinaturaDaEmpresa) ([]types.TransactWriteItem, error) {
		defer func() { aCancelar = slices.Clone(a.ACancelar) }()
		if a.Vigente.mesma(c.Assinatura, v.Checkout) {
			if a.Vigente.AssinaturaAsaas == "" {
				a.Vigente.AssinaturaAsaas = c.Assinatura
			}
			return nil, nil
		}
		novo := &assinado{AssinaturaAsaas: c.Assinatura, Checkout: v.Checkout, PlanoID: v.PlanoID,
			PlanoNome: v.PlanoNome, Ciclo: v.Ciclo, Forma: v.Forma, Valor: v.Valor,
			CriadaEm: m.relogio.Agora().UnixMilli()}
		if a.Pendente.mesma(c.Assinatura, v.Checkout) {
			novo.CriadaEm = a.Pendente.CriadaEm
			a.Pendente = nil
		}
		if a.Vigente != nil && a.Vigente.Situacao != AssinaturaCancelada {
			if ant := a.Vigente.AssinaturaAsaas; ant != "" && ant != c.Assinatura && !slices.Contains(a.ACancelar, ant) {
				a.ACancelar = append(a.ACancelar, ant)
			}
		}
		novo.Situacao = AssinaturaAtiva
		a.Vigente = novo
		return nil, nil
	}); err != nil {
		return err
	}
	if err := m.licencas.RenovarPlanoPago(ctx, e, v.PlanoID, ate); err != nil {
		return err
	}
	if err := m.cancelarTrocadas(ctx, e, aCancelar, c.Assinatura); err != nil {
		return err
	}
	slog.InfoContext(ctx, "plano pago renovado", "plano", v.PlanoID, "ate", ate, "cobranca", c.ID)
	return nil
}

// cancelarTrocadas tira do Asaas as assinaturas trocadas e só então as risca da lista. Se o Asaas falhar, o erro
// volta para o webhook, o Asaas reenvia o evento e a próxima tentativa cancela o que ficou.
func (m *Modulo) cancelarTrocadas(ctx context.Context, e tenant.EmpresaID, ids []string, vigente string) error {
	if m.asaas == nil {
		return nil
	}
	for _, id := range ids {
		if id != vigente {
			if err := m.asaas.CancelarAssinatura(ctx, id); err != nil {
				return err
			}
			slog.InfoContext(ctx, "assinatura trocada cancelada no asaas", "assinatura", id)
		}
		if _, err := m.s.alterarAssinatura(ctx, e, func(a *assinaturaDaEmpresa) ([]types.TransactWriteItem, error) {
			a.ACancelar = slices.DeleteFunc(a.ACancelar, func(x string) bool { return x == id })
			return nil, nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// assinaturaEncerrada marca a vigente como cancelada (ou tira a pendente) quando a assinatura sai do Asaas.
func (m *Modulo) assinaturaEncerrada(ctx context.Context, assinatura string) error {
	v, ok, err := m.s.lerVinculo(ctx, tipoAssinatura, assinatura)
	if err != nil || !ok {
		return err
	}
	e, ok := empresaGravada(v.EmpresaID)
	if !ok {
		return nil
	}
	_, err = m.s.alterarAssinatura(ctx, e, func(a *assinaturaDaEmpresa) ([]types.TransactWriteItem, error) {
		if a.Vigente.mesma(assinatura, "") {
			a.Vigente.Situacao = AssinaturaCancelada
		}
		if a.Pendente.mesma(assinatura, "") {
			a.Pendente = nil
		}
		return nil, nil
	})
	return err
}
