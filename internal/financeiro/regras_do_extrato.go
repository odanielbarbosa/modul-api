package financeiro

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Regras do extrato (conciliação por palavra): "o que tem <texto> na descrição do extrato é <categoria>", com o
// tipo (entrada ou saída) e, se quiser, o fornecedor ou cliente e o centro de custo. Na leitura do extrato, a linha
// pendente sem conta parecida que bate numa regra vem com ela (`regra`), e o front oferece "Lançar como <categoria>"
// num clique (o lançar de sempre, com o que a regra diz).
//
//	SK = REGRAEXTRATO#<id>   a regra (copia o nome do centro de custo e do fornecedor ou cliente; a categoria é
//	                         relida pelo id, então renomear a categoria vale para a regra)
//
// O texto bate sem diferenciar maiúsculas nem acentos, como parte da descrição; com mais de uma regra, vale a do
// texto mais longo (a mais específica). Até maximoDeRegras por empresa.

const (
	maximoDeRegras        = 200
	tamanhoMinimoDaRegra  = 2
	tamanhoMaximoDaRegra  = 60
	prefixoDaRegraExtrato = "REGRAEXTRATO#"
)

func skRegraDoExtrato(id string) string { return prefixoDaRegraExtrato + id }

// RegraDoExtrato é uma regra de conciliação por palavra.
type RegraDoExtrato struct {
	ID                      string `dynamodbav:"id"`
	Texto                   string `dynamodbav:"texto"`
	Tipo                    string `dynamodbav:"tipo"`
	CategoriaID             string `dynamodbav:"categoriaId"`
	Categoria               string `dynamodbav:"categoria"`
	CentroDeCustoID         string `dynamodbav:"centroDeCustoId,omitempty"`
	CentroDeCustoNome       string `dynamodbav:"centroDeCustoNome,omitempty"`
	FornecedorOuClienteID   string `dynamodbav:"fornecedorOuClienteId,omitempty"`
	FornecedorOuClienteNome string `dynamodbav:"fornecedorOuClienteNome,omitempty"`
	CriadoEm                int64  `dynamodbav:"criadoEm"`
	Versao                  int64  `dynamodbav:"versao"`
}

func erroRegraNaoEncontrada(id string) error {
	return naoEncontrado("REGRA_DO_EXTRATO_NAO_ENCONTRADA", "Regra do extrato não encontrada: "+id)
}

// textoComparavel é o texto sem acentos, minúsculo e com um espaço só.
func textoComparavel(s string) string {
	return espacosUnicos(strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(s))))
}

// regras lê as regras da empresa com o nome atual da categoria.
func (m *Modulo) regrasDoExtrato(ctx context.Context, e tenant.EmpresaID) ([]RegraDoExtrato, error) {
	itens, err := m.doTipo(ctx, e, prefixoDaRegraExtrato)
	if err != nil {
		return nil, err
	}
	var regras []RegraDoExtrato
	if err := attributevalue.UnmarshalListOfMaps(itens, &regras); err != nil {
		return nil, err
	}
	if len(regras) > 0 {
		categorias, err := m.categorias(ctx, e)
		if err != nil {
			return nil, err
		}
		nomes := map[string]string{}
		for _, c := range categorias {
			nomes[c.ID] = c.Nome
		}
		for i := range regras {
			if nome, ok := nomes[regras[i].CategoriaID]; ok {
				regras[i].Categoria = nome
			}
		}
	}
	sort.SliceStable(regras, func(i, j int) bool { return compararTexto(regras[i].Texto, regras[j].Texto) < 0 })
	return regras, nil
}

// regraDaLinha é a regra que vale para a linha do extrato (do mesmo tipo, texto mais longo), ou nil.
func regraDaLinha(l LinhaDoExtrato, regras []RegraDoExtrato) *RegraDoExtrato {
	descricao := textoComparavel(l.Descricao)
	tipo := tipoDaLinha(l)
	var melhor *RegraDoExtrato
	for i := range regras {
		r := &regras[i]
		if r.Tipo != tipo || !strings.Contains(descricao, textoComparavel(r.Texto)) {
			continue
		}
		if melhor == nil || len(textoComparavel(r.Texto)) > len(textoComparavel(melhor.Texto)) {
			melhor = r
		}
	}
	return melhor
}

type respostaDaRegra struct {
	ID                      string  `json:"id"`
	Texto                   string  `json:"texto"`
	Tipo                    string  `json:"tipo"`
	Categoria               string  `json:"categoria"`
	CentroDeCustoID         *string `json:"centroDeCustoId"`
	CentroDeCustoNome       *string `json:"centroDeCustoNome"`
	FornecedorOuClienteID   *string `json:"fornecedorOuClienteId"`
	FornecedorOuClienteNome *string `json:"fornecedorOuClienteNome"`
	Versao                  int64   `json:"versao"`
}

func deRegra(r RegraDoExtrato) respostaDaRegra {
	return respostaDaRegra{ID: r.ID, Texto: r.Texto, Tipo: r.Tipo, Categoria: r.Categoria,
		CentroDeCustoID: nulo(r.CentroDeCustoID), CentroDeCustoNome: nulo(r.CentroDeCustoNome),
		FornecedorOuClienteID: nulo(r.FornecedorOuClienteID), FornecedorOuClienteNome: nulo(r.FornecedorOuClienteNome),
		Versao: r.Versao}
}

type pedidoDeRegra struct {
	Texto                 string  `json:"texto"`
	Tipo                  string  `json:"tipo"`
	Categoria             string  `json:"categoria" validate:"naovazio" msg:"naovazio:categoria é obrigatória"`
	CentroDeCustoID       *idJSON `json:"centroDeCustoId"`
	FornecedorOuClienteID *idJSON `json:"fornecedorOuClienteId"`
	Versao                *int64  `json:"versao"`
}

// montar confere o pedido e preenche a regra (a categoria nova é cadastrada, como no lançamento).
func (m *Modulo) montarRegra(ctx context.Context, e tenant.EmpresaID, p pedidoDeRegra, r *RegraDoExtrato) error {
	texto := espacosUnicos(p.Texto)
	if n := len([]rune(texto)); n < tamanhoMinimoDaRegra || n > tamanhoMaximoDaRegra {
		return dadosInvalidos("O texto da regra deve ter de " + strconv.Itoa(tamanhoMinimoDaRegra) + " a " +
			strconv.Itoa(tamanhoMaximoDaRegra) + " caracteres.")
	}
	tipo, err := tipoDeConta(p.Tipo)
	if err != nil {
		return err
	}
	if tipo == "" {
		return dadosInvalidos("Escolha se a regra é de entrada ou de saída.")
	}
	c, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, tipo)
	if err != nil {
		return err
	}
	var vinculos Conta
	if err := m.vincular(ctx, e, &vinculos, p.CentroDeCustoID.texto(), p.FornecedorOuClienteID.texto()); err != nil {
		return err
	}
	r.Texto, r.Tipo, r.CategoriaID, r.Categoria = texto, tipo, c.ID, c.Nome
	r.CentroDeCustoID, r.CentroDeCustoNome = vinculos.CentroDeCustoID, vinculos.CentroDeCustoNome
	r.FornecedorOuClienteID, r.FornecedorOuClienteNome = vinculos.FornecedorOuClienteID, vinculos.FornecedorOuClienteNome
	return nil
}

func (m *Modulo) listarRegrasDoExtrato(w http.ResponseWriter, r *http.Request) error {
	regras, err := m.regrasDoExtrato(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	resposta := make([]respostaDaRegra, 0, len(regras))
	for _, regra := range regras {
		resposta = append(resposta, deRegra(regra))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func (m *Modulo) criarRegraDoExtrato(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeRegra
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	e, ctx := empresa(r), r.Context()
	existentes, err := m.regrasDoExtrato(ctx, e)
	if err != nil {
		return err
	}
	if len(existentes) >= maximoDeRegras {
		return dadosInvalidos("São no máximo " + strconv.Itoa(maximoDeRegras) + " regras. Tire uma antes.")
	}
	nova := RegraDoExtrato{ID: uuid.NewString(), CriadoEm: m.agora().UnixMilli()}
	if err := m.montarRegra(ctx, e, p, &nova); err != nil {
		return err
	}
	for _, x := range existentes {
		if x.Tipo == nova.Tipo && textoComparavel(x.Texto) == textoComparavel(nova.Texto) {
			return conflito("REGRA_DO_EXTRATO_JA_EXISTE", "Já existe uma regra para \""+nova.Texto+"\".")
		}
	}
	item, err := m.item(e, skRegraDoExtrato(nova.ID), nova, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	if err := m.executar(ctx, t); err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, deRegra(nova))
}

func (m *Modulo) editarRegraDoExtrato(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "regraId")
	if err != nil {
		return err
	}
	var p pedidoDeRegra
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	e, ctx := empresa(r), r.Context()
	var atual RegraDoExtrato
	ok, err := m.obter(ctx, e, skRegraDoExtrato(id), &atual)
	if err != nil {
		return err
	}
	if !ok {
		return erroRegraNaoEncontrada(id)
	}
	if err := exigirVersao(p.Versao, atual.Versao); err != nil {
		return err
	}
	nova := atual
	if err := m.montarRegra(ctx, e, p, &nova); err != nil {
		return err
	}
	existentes, err := m.regrasDoExtrato(ctx, e)
	if err != nil {
		return err
	}
	for _, x := range existentes {
		if x.ID != id && x.Tipo == nova.Tipo && textoComparavel(x.Texto) == textoComparavel(nova.Texto) {
			return conflito("REGRA_DO_EXTRATO_JA_EXISTE", "Já existe uma regra para \""+nova.Texto+"\".")
		}
	}
	nova.Versao = atual.Versao + 1
	item, err := m.item(e, skRegraDoExtrato(id), nova, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	cond, valores := versaoIgual(atual.Versao)
	t.gravar(item, cond, valores)
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	return web.JSON(w, http.StatusOK, deRegra(nova))
}

func (m *Modulo) excluirRegraDoExtrato(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "regraId")
	if err != nil {
		return err
	}
	e, ctx := empresa(r), r.Context()
	var atual RegraDoExtrato
	ok, err := m.obter(ctx, e, skRegraDoExtrato(id), &atual)
	if err != nil {
		return err
	}
	if !ok {
		return erroRegraNaoEncontrada(id)
	}
	t := m.novaTransacao()
	t.excluir(m.chave(e, skRegraDoExtrato(id)), "")
	if err := m.executar(ctx, t); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
