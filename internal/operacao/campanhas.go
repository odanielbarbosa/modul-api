package operacao

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Campanhas (GET /operacao/campanhas?dias=7|30|90, 0 = desde o começo): as visitas do site por link, cada empresa que se
// cadastrou no período (de que anúncio veio e até onde andou) e os gastos lançados. O front agrupa por campanha.

type cadastroDaCampanha struct {
	EmpresaID   string `json:"empresaId"`
	RazaoSocial string `json:"razaoSocial"`
	// Telefone (só dígitos, DDD + número): para o operador chamar quem se cadastrou; "" = não informado.
	Telefone string   `json:"telefone"`
	CriadaEm Instante `json:"criadaEm"`
	// Fonte, Midia, Campanha e Anuncio são o utm_source, utm_medium, utm_campaign e utm_content do PRIMEIRO link que
	// trouxe a pessoa; "" = sem.
	Fonte    string `json:"fonte"`
	Midia    string `json:"midia"`
	Campanha string `json:"campanha"`
	Anuncio  string `json:"anuncio"`
	// Entrou: alguém da empresa fez login. Voltou: alguém usou depois do dia do cadastro.
	Entrou bool `json:"entrou"`
	Voltou bool `json:"voltou"`
	// Recebido: o que a empresa já pagou de assinatura, em reais, sem o que foi estornado.
	Recebido decimal `json:"recebido"`
	// Ultimo*: o link da última chegada antes do cadastro (igual ao primeiro para quem se cadastrou na mesma visita).
	UltimaFonte    string `json:"ultimaFonte"`
	UltimaMidia    string `json:"ultimaMidia"`
	UltimaCampanha string `json:"ultimaCampanha"`
	UltimoAnuncio  string `json:"ultimoAnuncio"`
	// ObraEm, MensagemEm e LancamentoEm: a 1ª obra, a 1ª mensagem à LIA e o 1º lançamento feito por ela.
	ObraEm       *Instante `json:"obraEm"`
	MensagemEm   *Instante `json:"mensagemEm"`
	LancamentoEm *Instante `json:"lancamentoEm"`
	// AtivadaEm: quando passou a ter obra e lançamento da LIA.
	AtivadaEm *Instante `json:"ativadaEm"`
	DiasDeUso int       `json:"diasDeUso"`
	qualificacao
	// Teste: o operador marcou como empresa de teste (o front a deixa fora das contas).
	Teste bool `json:"teste"`
}

// fonteDaOrigem: sem utm_source, o fbclid e o gclid ainda dizem de que rede veio.
func fonteDaOrigem(o Origem) string {
	switch {
	case o.Fonte != "":
		return strings.ToLower(o.Fonte)
	case o.DaMeta:
		return "meta"
	case o.DoGoogle:
		return "google"
	}
	return ""
}

func diaEmSaoPaulo(t time.Time) string { return t.In(fuso).Format(formatoDeDia) }

func (m *Modulo) listarCampanhas(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	dias := 30
	if v := strings.TrimSpace(r.URL.Query().Get("dias")); v != "" {
		d, err := strconv.Atoi(v)
		if err != nil {
			return requisicaoInvalida("Valor inválido para o parâmetro 'dias': " + v)
		}
		dias = d
	}
	if !slices.Contains([]int{0, 7, 30, 90}, dias) {
		return dadosInvalidos("dias inválido: use 7, 30, 90 ou 0 (desde o começo)")
	}
	de := ""
	if dias > 0 {
		de = diaEmSaoPaulo(m.relogio.Agora().AddDate(0, 0, -(dias - 1)))
	}
	todas, err := m.plataforma.Empresas(ctx)
	if err != nil {
		return err
	}
	lista := []cadastroDaCampanha{}
	for _, e := range todas {
		// a secundária é da mesma conta: contá-la faria um cliente valer por dois
		if e.Secundaria || e.Situacao == situacaoExcluindo || diaEmSaoPaulo(e.CriadaEm) < de {
			continue
		}
		id, err := uuid.Parse(e.ID)
		if err != nil {
			return err
		}
		empresa := tenant.ParaOperador(id)
		usuarios, err := m.plataforma.Usuarios(ctx, empresa)
		if err != nil {
			return err
		}
		var ultimo time.Time
		for _, u := range usuarios {
			if u.UltimoAcessoEm.After(ultimo) {
				ultimo = u.UltimoAcessoEm
			}
		}
		centavos, err := m.cobranca.Recebido(ctx, empresa)
		if err != nil {
			return err
		}
		marcos, err := m.lerMarcos(ctx, empresa)
		if err != nil {
			return err
		}
		primeira := e.Primeira
		if primeira == (Origem{}) {
			primeira = e.Origem
		}
		lista = append(lista, cadastroDaCampanha{EmpresaID: e.ID, RazaoSocial: e.RazaoSocial, Telefone: e.Telefone, CriadaEm: Instante(e.CriadaEm),
			Fonte: fonteDaOrigem(primeira), Midia: primeira.Midia, Campanha: primeira.Campanha, Anuncio: primeira.Anuncio,
			UltimaFonte: fonteDaOrigem(e.Origem), UltimaMidia: e.Origem.Midia, UltimaCampanha: e.Origem.Campanha, UltimoAnuncio: e.Origem.Anuncio,
			Entrou: !ultimo.IsZero(), Voltou: diaEmSaoPaulo(ultimo) > diaEmSaoPaulo(e.CriadaEm),
			Recebido: reais(centavos), ObraEm: instante(marcos.obra), MensagemEm: instante(marcos.mensagem),
			LancamentoEm: instante(marcos.lancamento), AtivadaEm: instante(marcos.ativada()), DiasDeUso: marcos.diasDeUso,
			qualificacao: marcos.qualificacao, Teste: marcos.teste})
	}
	slices.SortStableFunc(lista, func(a, b cadastroDaCampanha) int {
		return time.Time(b.CriadaEm).Compare(time.Time(a.CriadaEm))
	})
	ate := diaEmSaoPaulo(m.relogio.Agora())
	visitas, err := m.visitasDoPeriodo(ctx, de, ate)
	if err != nil {
		return err
	}
	custos, err := m.custosDoPeriodo(ctx, de, ate)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, struct {
		De        *string              `json:"de"`
		Ate       string               `json:"ate"`
		Cadastros []cadastroDaCampanha `json:"cadastros"`
		Visitas   []*visitasDaCampanha `json:"visitas"`
		Custos    []custoDaCampanha    `json:"custos"`
	}{nuloSeVazio(de), ate, lista, visitas, custos})
}

// marcarEmpresaDeTeste (PUT /operacao/campanhas/empresas/{empresaId}/teste): tira das contas, ou devolve a elas, uma
// empresa criada por nós para testar.
func (m *Modulo) marcarEmpresaDeTeste(w http.ResponseWriter, r *http.Request) error {
	var p struct {
		Teste *bool `json:"teste" validate:"required" msg:"required:teste é obrigatório"`
	}
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	ctx, id := r.Context(), r.PathValue("empresaId")
	todas, err := m.plataforma.Empresas(ctx)
	if err != nil {
		return err
	}
	pk, ok := pkDaEmpresa(id)
	if !ok || !slices.ContainsFunc(todas, func(e Empresa) bool { return e.ID == id && e.Situacao != situacaoExcluindo }) {
		return naoEncontrado("EMPRESA_NAO_ENCONTRADA", "Empresa não encontrada.")
	}
	valor := int64(0)
	if *p.Teste {
		valor = 1
	}
	if _, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{TableName: aws.String(m.tabela), Key: chave(pk, skDosMarcos),
		UpdateExpression: aws.String("SET teste = :teste"), ExpressionAttributeValues: map[string]types.AttributeValue{":teste": n(valor)},
	}); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
