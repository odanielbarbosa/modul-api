// Package cobranca é a assinatura da empresa pelo Asaas: a tela Assinatura do gestor (escolher plano, ciclo e forma
// de pagamento), o webhook do Asaas que libera e renova o plano pago e a visão do operador.
//
// Regras:
//   - cartão: checkout recorrente do Asaas (o cartão fica guardado e as próximas cobranças saem sozinhas);
//   - Pix ou boleto: assinatura com billingType UNDEFINED e Pix Automático opcional; o gestor paga cada fatura;
//   - pagamento confirmado (PAYMENT_CONFIRMED, PAYMENT_RECEIVED): o plano vale até o fim do período pago mais 7
//     dias de tolerância (sem pagar, vence sozinho no 8º dia, sem rotina);
//   - estorno ou chargeback: o plano vence na hora;
//   - a assinatura nova só substitui a vigente no primeiro pagamento dela (aí a antiga é cancelada no Asaas).
package cobranca

import (
	"context"
	"net/http"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// Tabela do módulo.
var Tabela = dynamo.DefinicaoDeTabela{Nome: "cobranca"}

// diasDeTolerancia: o plano vale até o fim do período pago mais estes dias.
const diasDeTolerancia = 7

var fuso = time.FixedZone("America/Sao_Paulo", -3*60*60)

// Pagador é quem paga a assinatura: a empresa (razão social, CNPJ, telefone e endereço do cadastro) e o e-mail de
// quem assinou.
type Pagador struct {
	RazaoSocial, Cnpj, Email, Telefone string
	Endereco                           *EnderecoDoPagador
}

// cliente é o pagador nos campos do cliente do Asaas.
func (p Pagador) cliente(referencia string) ClienteNovo {
	return ClienteNovo{Nome: p.RazaoSocial, CpfCnpj: p.Cnpj, Email: p.Email, Telefone: p.Telefone,
		Endereco: p.Endereco, Referencia: referencia}
}

// Empresas é o que a cobrança pergunta à plataforma.
type Empresas interface {
	// Pagador da empresa; usuario é quem está assinando (o e-mail dele vai para o Asaas mandar as faturas).
	Pagador(ctx context.Context, empresa tenant.EmpresaID, usuario string) (Pagador, bool, error)
	// Titular é a titular da conta da empresa (ela mesma, se é a titular): só a titular assina; a secundária vê a
	// assinatura da titular.
	Titular(ctx context.Context, empresa tenant.EmpresaID) (tenant.EmpresaID, error)
}

// Deps são as dependências do módulo.
type Deps struct {
	Dynamo   *dynamo.Cliente
	Relogio  relogio.Relogio
	Licencas licencasapi.Assinaturas
	Empresas Empresas
	// Asaas nil = cobrança desligada (sem MODUL_ASAAS_API_KEY): a tela mostra os planos e não deixa assinar.
	Asaas Gateway
}

// Config do módulo.
type Config struct {
	// URLDoApp é para onde o checkout volta (URLDoApp + /assinatura).
	URLDoApp string
	// TokenDoWebhook é o que o Asaas manda no cabeçalho asaas-access-token; vazio = webhook recusa tudo.
	TokenDoWebhook string
}

// Modulo é o módulo de cobrança.
type Modulo struct {
	s        store
	relogio  relogio.Relogio
	licencas licencasapi.Assinaturas
	empresas Empresas
	asaas    Gateway
	cfg      Config
}

// Novo cria o módulo.
func Novo(d Deps, cfg Config) *Modulo {
	return &Modulo{s: store{c: d.Dynamo, tabela: d.Dynamo.Tabela(Tabela.Nome)}, relogio: d.Relogio,
		licencas: d.Licencas, empresas: d.Empresas, asaas: d.Asaas, cfg: cfg}
}

// Tabelas do módulo.
func (m *Modulo) Tabelas() []dynamo.DefinicaoDeTabela { return []dynamo.DefinicaoDeTabela{Tabela} }

const (
	acessoVer        = "MINHA_EMPRESA_VISUALIZAR"
	acessoAssinar    = "MINHA_EMPRESA_EDITAR"
	acessoOperador   = "LICENCAS_VISUALIZAR"
	caminhoDaTela    = "/assinatura"
	caminhoWebhook   = "POST /cobranca/webhook/asaas"
	cabecalhoDoToken = "asaas-access-token"
)

// Rotas registra as da empresa do token (MINHA_EMPRESA_*), a do operador (LICENCAS_VISUALIZAR) e o webhook (público, com o
// token do Asaas).
func (m *Modulo) Rotas(rt *web.Roteador) {
	rt.Handle("GET /cobranca/assinatura", daEmpresa(acessoVer, m.verAssinatura))
	rt.Handle("POST /cobranca/assinatura", daEmpresa(acessoAssinar, m.assinar))
	rt.Handle("DELETE /cobranca/assinatura", daEmpresa(acessoAssinar, m.cancelar))
	rt.Handle("GET /cobranca/cobrancas", daEmpresa(acessoVer, m.listarCobrancas))
	rt.Handle("GET /cobranca/empresas/{empresaId}", doOperador(m.verDoOperador))
	rt.Handle(caminhoWebhook, web.Handler(m.webhook))
}

func daEmpresa(acesso string, h web.Handler) http.Handler {
	return auth.ExigirAcesso(acesso)(auth.ExigirEmpresa(h))
}

var errSoNaTitular = erros.Novo(erros.RegraDeNegocio, "COBRANCA.SO_NA_TITULAR",
	"A assinatura é da empresa titular da conta. Troque para ela no seletor de empresas para mudar a assinatura.")

// daConta é a empresa cuja assinatura vale para a do token: a titular da conta.
func (m *Modulo) daConta(ctx context.Context, e tenant.EmpresaID) (tenant.EmpresaID, error) {
	if m.empresas == nil {
		return e, nil
	}
	return m.empresas.Titular(ctx, e)
}

// exigirTitular: assinar e cancelar só na titular (422 COBRANCA.SO_NA_TITULAR na secundária).
func (m *Modulo) exigirTitular(ctx context.Context, e tenant.EmpresaID) error {
	titular, err := m.daConta(ctx, e)
	if err != nil {
		return err
	}
	if titular != e {
		return errSoNaTitular
	}
	return nil
}

var errSoOperador = erros.Novo(erros.AcessoNegado, "COMUM.ACESSO_NEGADO", "Só o operador da plataforma.")

func doOperador(h web.Handler) http.Handler {
	return auth.ExigirAcesso(acessoOperador)(web.Handler(func(w http.ResponseWriter, r *http.Request) error {
		if u, _ := auth.UsuarioDoContexto(r.Context()); !u.Operador() {
			return errSoOperador
		}
		return h(w, r)
	}))
}

// LimparEmpresa apaga um lote dos itens da empresa (exclusão definitiva); 0 = acabou.
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	return m.s.limparEmpresa(ctx, e, lote)
}

func (m *Modulo) hoje() time.Time {
	a := m.relogio.Agora().In(fuso)
	return time.Date(a.Year(), a.Month(), a.Day(), 0, 0, 0, 0, fuso)
}

func data(t time.Time) string { return t.Format(time.DateOnly) }

// fimDoPeriodo é até quando vale o plano pago pela cobrança que vence em vencimento: o próximo vencimento mais a
// tolerância. Ex.: mensal vencendo 10/01 → próxima em 10/02 → vale até 17/02 e vence no dia 18.
func fimDoPeriodo(vencimento, ciclo string) (string, bool) {
	v, err := time.Parse(time.DateOnly, vencimento)
	if err != nil {
		return "", false
	}
	if ciclo == CicloAnual {
		v = v.AddDate(1, 0, 0)
	} else {
		v = v.AddDate(0, 1, 0)
	}
	return data(v.AddDate(0, 0, diasDeTolerancia)), true
}

func cicloDoAsaas(ciclo string) string {
	if ciclo == CicloAnual {
		return cicloAnualDoAsaas
	}
	return cicloMensalDoAsaas
}
