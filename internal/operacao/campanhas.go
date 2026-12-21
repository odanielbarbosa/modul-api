package operacao

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Campanhas (GET /operacao/campanhas?dias=7|30|90, 0 = desde o começo): cada empresa que se cadastrou no período, de
// que anúncio veio e até onde andou. O front agrupa por campanha e anúncio.

type cadastroDaCampanha struct {
	EmpresaID   string   `json:"empresaId"`
	RazaoSocial string   `json:"razaoSocial"`
	CriadaEm    Instante `json:"criadaEm"`
	// Fonte, Midia, Campanha e Anuncio são o utm_source, utm_medium, utm_campaign e utm_content do link; "" = sem.
	Fonte    string `json:"fonte"`
	Midia    string `json:"midia"`
	Campanha string `json:"campanha"`
	Anuncio  string `json:"anuncio"`
	// Entrou: alguém da empresa fez login. Voltou: alguém usou depois do dia do cadastro.
	Entrou bool `json:"entrou"`
	Voltou bool `json:"voltou"`
	// Recebido: o que a empresa já pagou de assinatura, em reais, sem o que foi estornado.
	Recebido decimal `json:"recebido"`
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
		lista = append(lista, cadastroDaCampanha{EmpresaID: e.ID, RazaoSocial: e.RazaoSocial, CriadaEm: Instante(e.CriadaEm),
			Fonte: fonteDaOrigem(e.Origem), Midia: e.Origem.Midia, Campanha: e.Origem.Campanha, Anuncio: e.Origem.Anuncio,
			Entrou: !ultimo.IsZero(), Voltou: diaEmSaoPaulo(ultimo) > diaEmSaoPaulo(e.CriadaEm),
			Recebido: decimal(fmt.Sprintf("%d.%02d", centavos/100, centavos%100))})
	}
	slices.SortStableFunc(lista, func(a, b cadastroDaCampanha) int {
		return time.Time(b.CriadaEm).Compare(time.Time(a.CriadaEm))
	})
	return web.JSON(w, http.StatusOK, struct {
		De        *string              `json:"de"`
		Ate       string               `json:"ate"`
		Cadastros []cadastroDaCampanha `json:"cadastros"`
	}{nuloSeVazio(de), diaEmSaoPaulo(m.relogio.Agora()), lista})
}
