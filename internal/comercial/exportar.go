package comercial

import (
	"bytes"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// limiteDaExportacao é o máximo de linhas da planilha (o total vai no X-Total-Itens, para o front avisar que cortou).
const limiteDaExportacao = 10_000

var (
	cabecalhoDaPlanilha = []string{"Razão social", "Nome fantasia", "CNPJ", "Município/UF", "Telefone", "E-mail",
		"WhatsApp", "Instagram", "Etapa", "Próximo contato", "Última interação", "Criado em"}
	nomesDasEtapas = map[string]string{EtapaNovo: "Novo", EtapaContatado: "Contatado", EtapaInteressado: "Interessado",
		EtapaCliente: "Cliente", EtapaDescartado: "Descartado"}
)

// exportar é a lista em CSV para o Excel brasileiro (UTF-8 com BOM, separador ";", toda célula entre aspas, datas em
// dd/MM/aaaa e a hora no fuso do negócio), com os filtros da lista e até 10.000 linhas: por razão social, ou pelo
// próximo contato quando o filtro é "para contatar".
func (m *Modulo) exportar(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	f, err := lerFiltro(q)
	if err != nil {
		return err
	}
	p := Paginacao{Campo: "razaoSocial"}
	if !f.proximoContatoAte.Zero() {
		p.Campo = "proximoContato"
	}
	ctx, e := r.Context(), empresa(r)
	leads, err := m.leadsFiltrados(ctx, e, f, p)
	if err != nil {
		return err
	}
	total := len(leads)
	leads = leads[:min(total, limiteDaExportacao)]
	ultimas, err := m.ultimaPorLead(ctx, e)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	b.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM: o Excel lê como UTF-8
	linha(&b, cabecalhoDaPlanilha)
	for _, l := range leads {
		local := l.Municipio
		switch {
		case l.Municipio == "":
			local = l.UF
		case l.UF != "":
			local = l.Municipio + "/" + l.UF
		}
		proximo, ultima := "", ""
		if l.temProximo() {
			proximo = l.proximo().br()
		}
		if u, ok := ultimas[l.ID]; ok {
			ultima = diaEHora(u)
		}
		linha(&b, []string{l.RazaoSocial, l.NomeFantasia, cnpjFormatado(l.CNPJ), local, l.Telefone, l.Email,
			l.Whatsapp, l.Instagram, nomesDasEtapas[l.Etapa], proximo, ultima, diaEHora(l.CriadoEm)})
	}
	h := w.Header()
	h.Set("Content-Type", "text/csv; charset=UTF-8")
	h.Set("Content-Disposition", `attachment; filename="leads-`+m.hoje().String()+`.csv"`)
	h.Set("X-Total-Itens", strconv.Itoa(total))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(b.Bytes())
	return err
}

func diaEHora(ms int64) string { return time.UnixMilli(ms).In(fuso).Format("02/01/2006 15:04") }

func linha(b *bytes.Buffer, celulas []string) {
	for i, c := range celulas {
		if i > 0 {
			b.WriteByte(';')
		}
		b.WriteString(celula(c))
	}
	b.WriteString("\r\n")
}

// celula vai entre aspas (aspas dobradas); a que começa com = + - @, tab ou CR ganha um ' na frente, para a planilha
// não executar como fórmula. Vazia = célula vazia.
func celula(valor string) string {
	if valor == "" {
		return ""
	}
	if strings.ContainsRune("=+-@\t\r", rune(valor[0])) {
		valor = "'" + valor
	}
	return `"` + strings.ReplaceAll(valor, `"`, `""`) + `"`
}

// daFonte traduz a falha temporária da base pública para o 503 COMERCIAL.FONTE_INDISPONIVEL.
func daFonte(err error) error {
	var fonte *FonteIndisponivel
	if errors.As(err, &fonte) {
		return fonte.problema()
	}
	return err
}
