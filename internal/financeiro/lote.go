package financeiro

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// ---------------------------------------------------------------------------------------------------------------
// Ações em lote (quitar e cancelar as contas selecionadas na lista)
//
// Cada conta é uma transação própria (a mesma de pagar ou cancelar uma só, com os resumos e a auditoria dela):
// uma conta que não pode (já paga, cancelada, sumiu) não impede as outras e volta em "falhas" com o código do
// erro. Até maximoDoLote contas por chamada.

const maximoDoLote = 100

type pedidoDeLote struct {
	IDs []string `json:"ids"`
}

func (p pedidoDeLote) idsValidos() ([]string, error) {
	if len(p.IDs) == 0 {
		return nil, dadosInvalidos("Escolha ao menos uma conta.")
	}
	vistos := map[string]bool{}
	var ids []string
	for _, bruto := range p.IDs {
		id, err := uuid.Parse(bruto)
		if err != nil || len(bruto) != 36 {
			return nil, requisicaoInvalida("Id de conta inválido: " + bruto)
		}
		if !vistos[id.String()] {
			vistos[id.String()] = true
			ids = append(ids, id.String())
		}
	}
	if len(ids) > maximoDoLote {
		return nil, dadosInvalidos("Escolha até " + strconv.Itoa(maximoDoLote) + " contas de cada vez.")
	}
	return ids, nil
}

type falhaDoLote struct {
	ID       string `json:"id"`
	Codigo   string `json:"codigo"`
	Mensagem string `json:"mensagem"`
}

type respostaDoLote struct {
	Contas []respostaDaConta `json:"contas"`
	Falhas []falhaDoLote     `json:"falhas"`
}

// emLote aplica a mudança em cada conta; erro de negócio vira falha da conta, erro de infraestrutura para tudo
// (repetir é seguro: o que já foi feito volta como falha, ex. CONTA_JA_PAGA).
func (m *Modulo) emLote(ctx context.Context, e tenant.EmpresaID, ids []string,
	mudar func(atual Conta) (Conta, bool, error)) (respostaDoLote, error) {
	resposta := respostaDoLote{Contas: []respostaDaConta{}, Falhas: []falhaDoLote{}}
	for _, id := range ids {
		l, err := m.alterarConta(ctx, e, id, mudar)
		if err != nil {
			problema, ok := erros.Como(err)
			if !ok {
				return resposta, err
			}
			resposta.Falhas = append(resposta.Falhas, falhaDoLote{ID: id, Codigo: problema.Codigo, Mensagem: problema.Mensagem})
			continue
		}
		resposta.Contas = append(resposta.Contas, deConta(e, l))
	}
	return resposta, nil
}

type pedidoDePagamentoEmLote struct {
	pedidoDeLote
	DataPagamento    Data    `json:"dataPagamento"`
	ContaBancariaID  *idJSON `json:"contaBancariaId"`
	FormaDePagamento *string `json:"formaDePagamento"`
}

// pagarEmLote quita as contas na mesma data, caixa ou banco e forma (o desconto e o acréscimo de cada uma ficam).
func (m *Modulo) pagarEmLote(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDePagamentoEmLote
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	ids, err := p.idsValidos()
	if err != nil {
		return err
	}
	forma, err := formaDePagamento(p.FormaDePagamento)
	if err != nil {
		return err
	}
	data := p.DataPagamento
	if data.Zero() {
		data = m.hoje()
	}
	e := empresa(r)
	banco := p.ContaBancariaID.texto()
	if banco != "" {
		if _, err := m.contaParaMovimento(r.Context(), e, banco); err != nil {
			return err
		}
	}
	resposta, err := m.emLote(r.Context(), e, ids, func(atual Conta) (Conta, bool, error) {
		switch atual.Situacao {
		case Cancelado:
			return atual, false, regra("CONTA_CANCELADA", "Não é possível pagar um lançamento cancelado.")
		case Pago:
			return atual, false, regra("CONTA_JA_PAGA", "Lançamento já está pago.")
		}
		novo := atual
		novo.Situacao, novo.DataPagamento, novo.ContaBancariaID = Pago, data.String(), banco
		if forma != "" {
			novo.FormaDePagamento = forma
		}
		return novo, true, nil
	})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// cancelarEmLote cancela as contas pendentes escolhidas.
func (m *Modulo) cancelarEmLote(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeLote
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	ids, err := p.idsValidos()
	if err != nil {
		return err
	}
	resposta, err := m.emLote(r.Context(), empresa(r), ids, cancelar)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// contasPelosIds lê as contas da empresa pelos ids (as que não existem ficam de fora): a exportação dos selecionados.
func (m *Modulo) contasPelosIds(ctx context.Context, e tenant.EmpresaID, texto string) ([]Conta, error) {
	ids, err := pedidoDeLote{IDs: strings.Split(texto, ",")}.idsValidos()
	if err != nil {
		return nil, err
	}
	var lista []Conta
	for _, id := range ids {
		l, ok, err := m.conta(ctx, e, id)
		if err != nil {
			return nil, err
		}
		if ok {
			lista = append(lista, l)
		}
	}
	return lista, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Filtros salvos ("Meus filtros" da tela Contas)
//
// Um item por pessoa (SK = FILTROS#<usuário>), pequeno e limitado: até maximoDeFiltrosSalvos combinações, cada uma
// com o nome e os valores dos filtros como a tela os guarda na URL (o servidor não interpreta). Vale em qualquer
// aparelho. É escolha de cada pessoa sobre ela mesma: _VISUALIZAR basta, como o aviso por e-mail.

const (
	maximoDeFiltrosSalvos   = 20
	tamanhoDoNomeDoFiltro   = 40
	maximoDeValoresDoFiltro = 20
	tamanhoDoValorDoFiltro  = 200
)

func skFiltros(usuario string) string { return "FILTROS#" + usuario }

// FiltroSalvo é uma combinação de filtros com nome.
type FiltroSalvo struct {
	Nome    string            `json:"nome" dynamodbav:"nome"`
	Valores map[string]string `json:"valores" dynamodbav:"valores"`
}

// FiltrosSalvos é o item da pessoa.
type FiltrosSalvos struct {
	UsuarioID string        `dynamodbav:"usuarioId"`
	Filtros   []FiltroSalvo `dynamodbav:"filtros"`
}

type pedidoDeFiltrosSalvos struct {
	Filtros []FiltroSalvo `json:"filtros"`
}

func (p pedidoDeFiltrosSalvos) normalizados() ([]FiltroSalvo, error) {
	if len(p.Filtros) > maximoDeFiltrosSalvos {
		return nil, dadosInvalidos("Guarde até " + strconv.Itoa(maximoDeFiltrosSalvos) + " filtros.")
	}
	vistos := map[string]bool{}
	lista := make([]FiltroSalvo, 0, len(p.Filtros))
	for _, f := range p.Filtros {
		nome := espacosUnicos(f.Nome)
		if nome == "" || utf8.RuneCountInString(nome) > tamanhoDoNomeDoFiltro {
			return nil, dadosInvalidos("O nome do filtro deve ter de 1 a " + strconv.Itoa(tamanhoDoNomeDoFiltro) + " caracteres.")
		}
		chave := strings.ToLower(nome)
		if vistos[chave] {
			return nil, dadosInvalidos("Já existe um filtro com o nome \"" + nome + "\".")
		}
		vistos[chave] = true
		if len(f.Valores) > maximoDeValoresDoFiltro {
			return nil, dadosInvalidos("Filtro com valores demais.")
		}
		valores := map[string]string{}
		for k, v := range f.Valores {
			if k == "" || len(k) > tamanhoDoNomeDoFiltro || utf8.RuneCountInString(v) > tamanhoDoValorDoFiltro {
				return nil, dadosInvalidos("Valor de filtro inválido.")
			}
			if v != "" {
				valores[k] = v
			}
		}
		lista = append(lista, FiltroSalvo{Nome: nome, Valores: valores})
	}
	return lista, nil
}

func (m *Modulo) filtrosSalvos(ctx context.Context, e tenant.EmpresaID, usuario string) ([]FiltroSalvo, error) {
	var f FiltrosSalvos
	if _, err := m.obter(ctx, e, skFiltros(usuario), &f); err != nil {
		return nil, err
	}
	if f.Filtros == nil {
		return []FiltroSalvo{}, nil
	}
	for i := range f.Filtros {
		if f.Filtros[i].Valores == nil {
			f.Filtros[i].Valores = map[string]string{}
		}
	}
	return f.Filtros, nil
}

func (m *Modulo) listarFiltrosSalvos(w http.ResponseWriter, r *http.Request) error {
	lista, err := m.filtrosSalvos(r.Context(), empresa(r), usuarioDaRequisicao(r))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, lista)
}

// definirFiltrosSalvos troca a lista inteira (o front manda a lista com o filtro novo ou sem o excluído).
func (m *Modulo) definirFiltrosSalvos(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeFiltrosSalvos
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	lista, err := p.normalizados()
	if err != nil {
		return err
	}
	e, usuario := empresa(r), usuarioDaRequisicao(r)
	item, err := m.item(e, skFiltros(usuario), FiltrosSalvos{UsuarioID: usuario, Filtros: lista}, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, "", nil)
	if err := m.executar(r.Context(), t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	return web.JSON(w, http.StatusOK, lista)
}
