package comercial

import (
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// De onde veio o lead: a base da Receita (a busca) ou, no cadastro à mão, onde o dono achou a empresa.
const origemReceita = "RECEITA"

var origensManuais = []string{"INSTAGRAM", "INDICACAO", "GOOGLE", "SITE", "OUTRO"}

type corpoDoLeadManual struct {
	Nome      string  `json:"nome" validate:"naovazio,max=200" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 200 caracteres"`
	Municipio string  `json:"municipio" validate:"max=120" msg:"max:cidade deve ter no máximo 120 caracteres"`
	UF        string  `json:"uf" validate:"max=2" msg:"max:uf deve ter 2 letras"`
	Whatsapp  *string `json:"whatsapp" validate:"omitempty,max=40" msg:"max:whatsapp deve ter no máximo 40 caracteres"`
	Instagram *string `json:"instagram" validate:"omitempty,max=200" msg:"max:instagram deve ter no máximo 200 caracteres"`
	Origem    string  `json:"origem"`
	Anotacoes *string `json:"anotacoes" validate:"omitempty,max=2000" msg:"max:anotações devem ter no máximo 2000 caracteres"`
}

// adicionarManual guarda uma empresa achada fora da busca (Instagram, indicação), sem CNPJ. Precisa de um jeito de
// falar com ela, e o mesmo WhatsApp ou Instagram não entra duas vezes (409 COMERCIAL.JA_E_LEAD).
func (m *Modulo) adicionarManual(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoLeadManual
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	origem := strings.ToUpper(strings.TrimSpace(corpo.Origem))
	if origem == "" {
		origem = "OUTRO"
	}
	if !slices.Contains(origensManuais, origem) {
		return dadosInvalidos("Origem inválida: use " + strings.Join(origensManuais, ", ") + ".")
	}
	l := Lead{ID: uuid.NewString(), Origem: origem, CriadoEm: m.agora().UnixMilli(),
		Empresa: Empresa{RazaoSocial: strings.TrimSpace(corpo.Nome), Municipio: corpo.Municipio, UF: corpo.UF, Ativa: true}.normalizada()}
	var err error
	if l.Whatsapp, err = whatsappDe(corpo.Whatsapp); err != nil {
		return err
	}
	if l.Instagram, err = instagramDe(corpo.Instagram); err != nil {
		return err
	}
	if l.Whatsapp == "" && l.Instagram == "" {
		return dadosInvalidos("Informe o WhatsApp ou o Instagram da empresa.")
	}
	if err := l.acompanhar(EtapaNovo, corpo.Anotacoes, Data{}); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	todos, err := m.todosOsLeads(ctx, e)
	if err != nil {
		return err
	}
	for _, x := range todos {
		if (l.Whatsapp != "" && x.Whatsapp == l.Whatsapp) || (l.Instagram != "" && x.Instagram == l.Instagram) {
			return erroJaELead()
		}
	}
	item, err := m.item(e, skLead(l.ID), l)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	if err := m.auditar(ctx, t, e, entidadeLead, l.ID, auditoriaapi.Criou,
		auditoriaapi.Criacao(l.naTrilha())); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		return err
	}
	w.Header().Set("Location", raizDa(r)+"/empresas/"+l.ID)
	return web.JSON(w, http.StatusCreated, m.deLead(l))
}

// ritmo (GET /ritmo): quantas conversas (toda interação, menos a nota interna) foram registradas hoje e nos últimos 7 dias.
func (m *Modulo) ritmo(w http.ResponseWriter, r *http.Request) error {
	datas, err := m.datasDasConversas(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	hoje := m.hoje()
	desde := hoje.MaisDias(-6)
	var resposta struct {
		Hoje     int `json:"hoje"`
		SeteDias int `json:"seteDias"`
	}
	for _, d := range datas {
		if d == hoje {
			resposta.Hoje++
		}
		if !d.Antes(desde) {
			resposta.SeteDias++
		}
	}
	return web.JSON(w, http.StatusOK, resposta)
}
