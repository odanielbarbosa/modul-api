package cobranca

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// Situações da tela Assinatura.
const (
	SituacaoEmTeste       = "EM_TESTE"
	SituacaoAtiva         = "ATIVA"
	SituacaoEmAtraso      = "EM_ATRASO"
	SituacaoCancelada     = "CANCELADA"
	SituacaoVencida       = "VENCIDA"
	SituacaoCortesia      = "CORTESIA"
	SituacaoSemAssinatura = "SEM_ASSINATURA"
)

// Dinheiro é um valor em centavos; no JSON, número com 2 casas (49.90).
type Dinheiro int64

// MarshalJSON escreve 49.90.
func (d Dinheiro) MarshalJSON() ([]byte, error) {
	v := int64(d)
	centavos := strconv.FormatInt(v%100, 10)
	if len(centavos) == 1 {
		centavos = "0" + centavos
	}
	return []byte(strconv.FormatInt(v/100, 10) + "." + centavos), nil
}

func dinheiro(v *int64) *Dinheiro {
	if v == nil {
		return nil
	}
	d := Dinheiro(*v)
	return &d
}

func opcional(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func instante(ms int64) *time.Time {
	if ms == 0 {
		return nil
	}
	t := time.UnixMilli(ms).UTC()
	return &t
}

type planoAVendaResposta struct {
	ID               string    `json:"id"`
	Codigo           string    `json:"codigo"`
	Nome             string    `json:"nome"`
	Descricao        *string   `json:"descricao"`
	Modulos          []string  `json:"modulos"`
	LimiteDeUsuarios *int      `json:"limiteDeUsuarios"`
	PrecoMensal      *Dinheiro `json:"precoMensal"`
	PrecoAnual       *Dinheiro `json:"precoAnual"`
}

type assinadoResposta struct {
	PlanoID   string    `json:"planoId"`
	PlanoNome string    `json:"planoNome"`
	Ciclo     string    `json:"ciclo"`
	Forma     string    `json:"forma"`
	Valor     Dinheiro  `json:"valor"`
	Situacao  *string   `json:"situacao"`
	Link      *string   `json:"link"`
	CriadaEm  time.Time `json:"criadaEm"`
}

func doAssinado(a *assinado) *assinadoResposta {
	if a == nil {
		return nil
	}
	return &assinadoResposta{PlanoID: a.PlanoID, PlanoNome: a.PlanoNome, Ciclo: a.Ciclo, Forma: a.Forma,
		Valor: Dinheiro(a.Valor), Situacao: opcional(a.Situacao), Link: opcional(a.Link),
		CriadaEm: time.UnixMilli(a.CriadaEm).UTC()}
}

type assinaturaResposta struct {
	// Situacao: EM_TESTE, ATIVA, EM_ATRASO, CANCELADA (vale até validoAte), VENCIDA, CORTESIA (plano do operador,
	// sem prazo) ou SEM_ASSINATURA.
	Situacao  string  `json:"situacao"`
	PlanoID   *string `json:"planoId"`
	PlanoNome *string `json:"planoNome"`
	// ValidoAte: até quando o plano pago vale (AAAA-MM-DD, inclusive).
	ValidoAte *string `json:"validoAte"`
	// TesteAte: até quando vai o teste do cadastro.
	TesteAte *string           `json:"testeAte"`
	Vigente  *assinadoResposta `json:"vigente"`
	// Pendente: a assinatura pedida que espera o primeiro pagamento (link = onde pagar).
	Pendente *assinadoResposta `json:"pendente"`
	EmAtraso bool              `json:"emAtraso"`
	// CobrancaLigada: falso = o ambiente não tem o Asaas configurado (não dá para assinar).
	CobrancaLigada bool                  `json:"cobrancaLigada"`
	Planos         []planoAVendaResposta `json:"planos"`
}

type cobrancaResposta struct {
	ID         string     `json:"id"`
	Vencimento string     `json:"vencimento"`
	Valor      Dinheiro   `json:"valor"`
	Forma      string     `json:"forma"`
	Situacao   string     `json:"situacao"`
	Link       *string    `json:"link"`
	PlanoNome  *string    `json:"planoNome"`
	PagaEm     *time.Time `json:"pagaEm"`
}

func daCobranca(c cobranca) cobrancaResposta {
	return cobrancaResposta{ID: c.ID, Vencimento: c.Vencimento, Valor: Dinheiro(c.Valor), Forma: c.Forma,
		Situacao: c.Situacao, Link: opcional(c.Link), PlanoNome: opcional(c.PlanoNome), PagaEm: instante(c.PagaEm)}
}

// retrato monta a situação da assinatura da empresa.
func (m *Modulo) retrato(ctx context.Context, e tenant.EmpresaID, comPlanos bool) (assinaturaResposta, []cobranca, error) {
	r := assinaturaResposta{CobrancaLigada: m.asaas != nil, Planos: []planoAVendaResposta{}}
	sit, err := m.licencas.SituacaoDoPlano(ctx, e)
	if err != nil {
		return r, nil, err
	}
	a, _, err := m.s.lerAssinatura(ctx, e)
	if err != nil {
		return r, nil, err
	}
	lista, err := m.s.cobrancas(ctx, e)
	if err != nil {
		return r, nil, err
	}
	planos, err := m.licencas.PlanosAVenda(ctx)
	if err != nil {
		return r, nil, err
	}
	if comPlanos {
		for _, p := range planos {
			r.Planos = append(r.Planos, planoAVendaResposta{ID: p.ID, Codigo: p.Codigo, Nome: p.Nome,
				Descricao: opcional(p.Descricao), Modulos: append([]string{}, p.Modulos...),
				LimiteDeUsuarios: p.LimiteDeUsuarios, PrecoMensal: dinheiro(p.PrecoMensal), PrecoAnual: dinheiro(p.PrecoAnual)})
		}
	}
	for _, c := range lista {
		if c.Situacao == "OVERDUE" {
			r.EmAtraso = true
		}
	}
	r.PlanoID, r.ValidoAte, r.TesteAte = opcional(sit.PlanoID), opcional(sit.ValidoAte), opcional(sit.TesteAte)
	r.Vigente, r.Pendente = doAssinado(a.Vigente), doAssinado(a.Pendente)
	r.PlanoNome = nomeDoPlano(sit.PlanoID, a, planos)
	hoje := data(m.hoje())
	switch {
	case sit.PlanoID != "" && sit.ValidoAte == "":
		r.Situacao = SituacaoCortesia
	case sit.ValidoAte >= hoje && r.EmAtraso:
		r.Situacao = SituacaoEmAtraso
	case sit.ValidoAte >= hoje && a.Vigente != nil && a.Vigente.Situacao == AssinaturaCancelada:
		r.Situacao = SituacaoCancelada
	case sit.ValidoAte >= hoje:
		r.Situacao = SituacaoAtiva
	case sit.TesteAte >= hoje:
		r.Situacao = SituacaoEmTeste
	case sit.ValidoAte != "":
		r.Situacao = SituacaoVencida
	default:
		r.Situacao = SituacaoSemAssinatura
	}
	return r, lista, nil
}

func nomeDoPlano(id string, a assinaturaDaEmpresa, planos []licencasapi.PlanoAVenda) *string {
	if id == "" {
		return nil
	}
	if a.Vigente != nil && a.Vigente.PlanoID == id {
		return &a.Vigente.PlanoNome
	}
	for _, p := range planos {
		if p.ID == id {
			return &p.Nome
		}
	}
	return nil
}

func (m *Modulo) verAssinatura(w http.ResponseWriter, r *http.Request) error {
	e, _ := tenant.DoContexto(r.Context())
	e, err := m.daConta(r.Context(), e)
	if err != nil {
		return err
	}
	resposta, _, err := m.retrato(r.Context(), e, true)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func (m *Modulo) listarCobrancas(w http.ResponseWriter, r *http.Request) error {
	e, _ := tenant.DoContexto(r.Context())
	e, err := m.daConta(r.Context(), e)
	if err != nil {
		return err
	}
	lista, err := m.s.cobrancas(r.Context(), e)
	if err != nil {
		return err
	}
	resposta := make([]cobrancaResposta, 0, len(lista))
	for _, c := range lista {
		resposta = append(resposta, daCobranca(c))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type assinaturaDoOperadorResposta struct {
	EmpresaID  string             `json:"empresaId"`
	Assinatura assinaturaResposta `json:"assinatura"`
	Cobrancas  []cobrancaResposta `json:"cobrancas"`
}

// verDoOperador é a assinatura e as cobranças de uma empresa (Console de Operação).
func (m *Modulo) verDoOperador(w http.ResponseWriter, r *http.Request) error {
	id, err := uuid.Parse(r.PathValue("empresaId"))
	if err != nil {
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
			"Parâmetro 'empresaId' inválido: "+r.PathValue("empresaId"))
	}
	e := tenant.ParaOperador(id)
	resposta, lista, err := m.retrato(r.Context(), e, false)
	if err != nil {
		return err
	}
	cobrancas := make([]cobrancaResposta, 0, len(lista))
	for _, c := range lista {
		cobrancas = append(cobrancas, daCobranca(c))
	}
	return web.JSON(w, http.StatusOK, assinaturaDoOperadorResposta{EmpresaID: e.String(), Assinatura: resposta,
		Cobrancas: cobrancas})
}

type pedidoDeAssinatura struct {
	PlanoID string `json:"planoId" validate:"naovazio" msg:"naovazio:planoId é obrigatório"`
	Ciclo   string `json:"ciclo" validate:"oneof=MENSAL ANUAL" msg:"oneof:ciclo deve ser MENSAL ou ANUAL"`
	Forma   string `json:"forma" validate:"oneof=CARTAO PIX_BOLETO" msg:"oneof:forma deve ser CARTAO ou PIX_BOLETO"`
}

var (
	errCobrancaDesligada = erros.Novo(erros.Indisponivel, "COBRANCA.DESLIGADA",
		"A assinatura on-line ainda não está disponível. Fale com o suporte.")
	errPlanoIndisponivel = erros.Novo(erros.RegraDeNegocio, "COBRANCA.PLANO_INDISPONIVEL",
		"Este plano não está à venda nesse ciclo.")
	errJaAssinado = erros.Novo(erros.Conflito, "COBRANCA.JA_ASSINADO",
		"A empresa já tem esta assinatura ativa.")
	errSemCnpj = erros.Novo(erros.RegraDeNegocio, "COBRANCA.CADASTRO_INCOMPLETO",
		"Complete a razão social e o CNPJ em Minha Empresa antes de assinar.")
)

// assinar cria a assinatura pedida no Asaas e devolve a situação, com o link de pagamento na pendente. A vigente só
// é trocada no primeiro pagamento da nova.
func (m *Modulo) assinar(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if m.asaas == nil {
		return errCobrancaDesligada
	}
	e, _ := tenant.DoContexto(ctx)
	if err := m.exigirTitular(ctx, e); err != nil {
		return err
	}
	u, _ := auth.UsuarioDoContexto(ctx)
	var pedido pedidoDeAssinatura
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	plano, valor, err := m.planoPedido(ctx, pedido)
	if err != nil {
		return err
	}
	atual, _, err := m.s.lerAssinatura(ctx, e)
	if err != nil {
		return err
	}
	if v := atual.Vigente; v != nil && v.Situacao != AssinaturaCancelada && v.PlanoID == plano.ID &&
		v.Ciclo == pedido.Ciclo && v.Forma == pedido.Forma {
		return errJaAssinado
	}
	pagador, ok, err := m.empresas.Pagador(ctx, e, u.ID.String())
	if err != nil {
		return err
	}
	if !ok || pagador.Cnpj == "" || pagador.RazaoSocial == "" {
		return errSemCnpj
	}
	cliente, err := m.garantirCliente(ctx, e, atual, pagador)
	if err != nil {
		return err
	}
	if p := atual.Pendente; p != nil && p.AssinaturaAsaas != "" {
		if err := m.asaas.CancelarAssinatura(ctx, p.AssinaturaAsaas); err != nil {
			return err
		}
	}
	novo := &assinado{PlanoID: plano.ID, PlanoNome: plano.Nome, Ciclo: pedido.Ciclo, Forma: pedido.Forma,
		Valor: valor, CriadaEm: m.relogio.Agora().UnixMilli()}
	if err := m.criarNoAsaas(ctx, e, cliente, pagador, novo); err != nil {
		return err
	}
	v := vinculo{EmpresaID: e.String(), PlanoID: novo.PlanoID, PlanoNome: novo.PlanoNome, Ciclo: novo.Ciclo,
		Forma: novo.Forma, Valor: novo.Valor, Checkout: novo.Checkout}
	tipo, id := tipoAssinatura, novo.AssinaturaAsaas
	if id == "" {
		tipo, id = tipoCheckout, novo.Checkout
	}
	item, err := m.s.putGlobal(tipo, id, v)
	if err != nil {
		return err
	}
	if _, err := m.s.alterarAssinatura(ctx, e, func(a *assinaturaDaEmpresa) ([]types.TransactWriteItem, error) {
		a.Pendente = novo
		return []types.TransactWriteItem{item}, nil
	}); err != nil {
		return err
	}
	resposta, _, err := m.retrato(ctx, e, true)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, resposta)
}

// planoPedido é o plano à venda e o preço dele no ciclo.
func (m *Modulo) planoPedido(ctx context.Context, pedido pedidoDeAssinatura) (licencasapi.PlanoAVenda, int64, error) {
	planos, err := m.licencas.PlanosAVenda(ctx)
	if err != nil {
		return licencasapi.PlanoAVenda{}, 0, err
	}
	for _, p := range planos {
		if p.ID != pedido.PlanoID {
			continue
		}
		preco := p.PrecoMensal
		if pedido.Ciclo == CicloAnual {
			preco = p.PrecoAnual
		}
		if preco == nil {
			break
		}
		return p, *preco, nil
	}
	return licencasapi.PlanoAVenda{}, 0, errPlanoIndisponivel
}

// garantirCliente devolve o cliente do Asaas da empresa, criando-o (com o vínculo) na primeira assinatura.
func (m *Modulo) garantirCliente(ctx context.Context, e tenant.EmpresaID, a assinaturaDaEmpresa, pagador Pagador) (string, error) {
	if a.ClienteAsaas != "" {
		if pagador.Telefone != "" || pagador.Endereco != nil {
			// o cliente pode ter sido criado antes do telefone e do endereço: falha aqui não impede a assinatura
			if err := m.asaas.AtualizarCliente(ctx, a.ClienteAsaas, pagador.cliente(e.String())); err != nil {
				slog.WarnContext(ctx, "não atualizei o cliente do asaas", "erro", err)
			}
		}
		return a.ClienteAsaas, nil
	}
	cliente, err := m.asaas.CriarCliente(ctx, pagador.cliente(e.String()))
	if err != nil {
		return "", err
	}
	item, err := m.s.putGlobal(tipoCliente, cliente, struct {
		EmpresaID string `dynamodbav:"empresaId"`
	}{e.String()})
	if err != nil {
		return "", err
	}
	_, err = m.s.alterarAssinatura(ctx, e, func(a *assinaturaDaEmpresa) ([]types.TransactWriteItem, error) {
		a.ClienteAsaas = cliente
		return []types.TransactWriteItem{item}, nil
	})
	return cliente, err
}

// criarNoAsaas cria o checkout (cartão) ou a assinatura (Pix ou boleto) e põe o link de pagamento em novo.
func (m *Modulo) criarNoAsaas(ctx context.Context, e tenant.EmpresaID, cliente string, pagador Pagador, novo *assinado) error {
	descricao := "ModulAI - plano " + novo.PlanoNome
	if novo.Ciclo == CicloAnual {
		descricao += " (anual)"
	} else {
		descricao += " (mensal)"
	}
	hoje := data(m.hoje())
	if novo.Forma == FormaCartao {
		tela := m.cfg.URLDoApp + caminhoDaTela
		c, err := m.asaas.CriarCheckout(ctx, CheckoutNovo{Pagador: pagador.cliente(""), Ciclo: cicloDoAsaas(novo.Ciclo),
			Vencimento: hoje, Nome: "Plano " + novo.PlanoNome, Descricao: descricao, Referencia: e.String(),
			Valor: novo.Valor, URLDeSucesso: tela + "?pagamento=concluido", URLDeCancelamento: tela})
		if err != nil {
			return err
		}
		novo.Checkout, novo.Link = c.ID, c.Link
		return nil
	}
	id, err := m.asaas.CriarAssinatura(ctx, AssinaturaNova{Cliente: cliente, Ciclo: cicloDoAsaas(novo.Ciclo),
		Vencimento: hoje, Descricao: descricao, Referencia: e.String(), Valor: novo.Valor})
	if err != nil {
		return err
	}
	novo.AssinaturaAsaas = id
	primeira, err := m.asaas.PrimeiraCobranca(ctx, id)
	if err != nil {
		return err
	}
	novo.Link = primeira.Link
	return nil
}

// cancelar cancela a renovação: a assinatura vigente sai do Asaas e o plano vale até o fim do que foi pago. A
// pendente também sai. Idempotente.
func (m *Modulo) cancelar(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	e, _ := tenant.DoContexto(ctx)
	if err := m.exigirTitular(ctx, e); err != nil {
		return err
	}
	a, _, err := m.s.lerAssinatura(ctx, e)
	if err != nil {
		return err
	}
	ativa := a.Vigente != nil && a.Vigente.Situacao != AssinaturaCancelada
	if !ativa && a.Pendente == nil {
		return web.JSON(w, http.StatusNoContent, nil)
	}
	if m.asaas == nil {
		return errCobrancaDesligada
	}
	for _, s := range []*assinado{a.Vigente, a.Pendente} {
		if s != nil && s.AssinaturaAsaas != "" && s.Situacao != AssinaturaCancelada {
			if err := m.asaas.CancelarAssinatura(ctx, s.AssinaturaAsaas); err != nil {
				return err
			}
		}
	}
	if _, err := m.s.alterarAssinatura(ctx, e, func(a *assinaturaDaEmpresa) ([]types.TransactWriteItem, error) {
		if a.Vigente != nil {
			a.Vigente.Situacao = AssinaturaCancelada
		}
		a.Pendente = nil
		return nil, nil
	}); err != nil {
		return err
	}
	return web.JSON(w, http.StatusNoContent, nil)
}
