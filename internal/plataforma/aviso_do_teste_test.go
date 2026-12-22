package plataforma

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/visita"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

func TestPassoDoAvisoDoTeste(t *testing.T) {
	const hoje = "2026-12-20"
	casos := []struct {
		nome, plano, validoAte, testeAte, passo string
		dias                                    int
	}{
		{nome: "longe do fim", testeAte: "2026-12-28", dias: 8},
		{nome: "uma semana", testeAte: "2026-12-27", passo: "7", dias: 7},
		{nome: "rotina parada no dia 7", testeAte: "2026-12-25", passo: "7", dias: 5},
		{nome: "três dias", testeAte: "2026-12-23", passo: "3", dias: 3},
		{nome: "amanhã", testeAte: "2026-12-21", passo: "3", dias: 1},
		{nome: "último dia", testeAte: "2026-12-20", passo: "0"},
		{nome: "acabou ontem", testeAte: "2026-12-19", passo: "fim", dias: -1},
		{nome: "acabou faz tempo", testeAte: "2026-12-16", dias: -4},
		{nome: "sem teste"},
		{nome: "plano pago", plano: "p", validoAte: "2027-01-20", testeAte: "2026-12-23"},
		{nome: "plano sem prazo", plano: "p", testeAte: "2026-12-23"},
		{nome: "plano vencido e teste no fim", plano: "p", validoAte: "2026-12-01", testeAte: "2026-12-23", passo: "3", dias: 3},
	}
	for _, c := range casos {
		passo, dias := passoDoAvisoDoTeste(licencasapi.SituacaoDoPlano{PlanoID: c.plano, ValidoAte: c.validoAte, TesteAte: c.testeAte}, hoje)
		if passo != c.passo || dias != c.dias {
			t.Errorf("%s: %q %d, queria %q %d", c.nome, passo, dias, c.passo, c.dias)
		}
	}
}

func TestEmailDoFimDoTeste(t *testing.T) {
	for dias, quer := range map[int]string{7: "Faltam 7 dias", 2: "Faltam 2 dias", 1: "acaba amanhã", 0: "último dia", -1: "acabou"} {
		assunto, html := emailDoFimDoTeste("Ana <b>", "Reformas & Cia 100%", "2026-12-27", dias, urlDoApp)
		if !strings.Contains(assunto, quer) {
			t.Errorf("%d dias: %s", dias, assunto)
		}
		for _, trecho := range []string{"Ana &lt;b&gt;", "Reformas &amp; Cia 100%", "27/12/2026", `href="` + urlDoApp + `/assinatura"`} {
			if !strings.Contains(html, trecho) {
				t.Errorf("%d dias: sem %q", dias, trecho)
			}
		}
		if strings.Contains(html, "%!") {
			t.Errorf("%d dias: formatação quebrada", dias)
		}
	}
}

func TestOrigemDoCadastroLimpa(t *testing.T) {
	var nada *OrigemDoCadastro
	if nada.limpa() != nil || (&OrigemDoCadastro{Fonte: "  "}).limpa() != nil {
		t.Fatal("vazia deveria sumir")
	}
	o := (&OrigemDoCadastro{Fonte: " google\n", Gclid: strings.Repeat("ã", 400)}).limpa()
	if o.Fonte != "google" || len([]rune(o.Gclid)) != maximoDaOrigem {
		t.Fatalf("%+v", o)
	}
}

// planosFixos responde a mesma situação para toda empresa.
type planosFixos struct{ s licencasapi.SituacaoDoPlano }

func (p *planosFixos) SituacaoDoPlano(context.Context, tenant.EmpresaID) (licencasapi.SituacaoDoPlano, error) {
	return p.s, nil
}

// O teste grátis perto do fim: um e-mail por passo, nunca repetido, e nada para quem assinou. A origem do anúncio fica
// na empresa.
func TestAvisarFimDoTeste(t *testing.T) {
	a := montar(t)
	corpo := strings.Replace(corpoDoTesteGratis, `"empresa"`, `"origem":{"fonte":"google","campanha":"obras","gclid":"abc"},"empresa"`, 1)
	if rec := a.chamar(pedido{metodo: "POST", caminho: "/cadastro/teste-gratis", corpo: corpo}); rec.Code != http.StatusCreated {
		t.Fatalf("cadastro: %d %s", rec.Code, rec.Body.String())
	}
	a.emails()
	u, _, err := a.m.usuarios.buscarPorEmail(t.Context(), "carla@gmail.com")
	if err != nil {
		t.Fatal(err)
	}
	e, _, _ := a.m.empresas.buscar(t.Context(), u.EmpresaID)
	if e.Origem == nil || *e.Origem != (OrigemDoCadastro{Fonte: "google", Campanha: "obras", Gclid: "abc"}) {
		t.Fatalf("origem: %+v", e.Origem)
	}
	if daEmpresa(e).Origem != nil || doOperador(e).Origem == nil {
		t.Fatal("a origem é só do operador")
	}

	planos := &planosFixos{}
	a.m.planos = planos
	avisar := func(dias, quer int, assunto string) {
		t.Helper()
		planos.s.TesteAte = a.relogio.Agora().In(fuso).AddDate(0, 0, dias).Format(time.DateOnly)
		n, err := a.m.AvisarFimDoTeste(t.Context())
		emails := a.emails()
		if err != nil || n != quer || len(emails) != quer {
			t.Fatalf("faltando %d dias: %d avisadas, %d e-mails, %v", dias, n, len(emails), err)
		}
		if quer == 1 && (emails[0].Para != "carla@gmail.com" || !strings.Contains(emails[0].Assunto, assunto)) {
			t.Fatalf("e-mail: %s %s", emails[0].Para, emails[0].Assunto)
		}
	}
	avisar(20, 0, "")
	avisar(7, 1, "Faltam 7 dias")
	avisar(7, 0, "")
	avisar(3, 1, "Faltam 3 dias")
	avisar(0, 1, "último dia")
	avisar(-1, 1, "acabou")
	avisar(-1, 0, "")
	planos.s.PlanoID, planos.s.ValidoAte = "p", "2027-12-31"
	avisar(3, 0, "")
}

// O cadastro feito dias depois guarda o link que trouxe a pessoa (cookies da visita) e o que ela usou por último.
func TestCadastroGuardaOPrimeiroEOUltimoToque(t *testing.T) {
	rec := httptest.NewRecorder()
	v := visita.Registrar(rec, visita.Visitante{}, &visita.Toque{Fonte: "instagram", Campanha: "reel1_lucro", Em: 10}, true)
	v = visita.Registrar(rec, v, &visita.Toque{Fonte: "whatsapp", Em: 20}, true)
	deHoje := Empresa{Origem: &OrigemDoCadastro{Fonte: "google"}}
	deHoje.comAVisita(v, 30)
	if deHoje.Origem.Fonte != "google" || deHoje.UltimoToque != 30 || deHoje.PrimeiraOrigem.Campanha != "reel1_lucro" ||
		deHoje.PrimeiroToque != 10 || deHoje.VisitanteID != v.ID {
		t.Fatalf("%+v", deHoje)
	}
	var direta Empresa
	direta.comAVisita(v, 30)
	if direta.Origem.Fonte != "whatsapp" || direta.UltimoToque != 20 {
		t.Fatalf("%+v", direta)
	}
	var semCookies Empresa
	semCookies.comAVisita(visita.Visitante{}, 30)
	if semCookies.Origem != nil || semCookies.PrimeiraOrigem != nil || semCookies.UltimoToque != 0 {
		t.Fatalf("%+v", semCookies)
	}
}
