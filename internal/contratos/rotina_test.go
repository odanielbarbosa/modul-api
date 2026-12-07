package contratos

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/email"
)

func TestRotinaDiaria(t *testing.T) {
	a := montar(t, nil)
	ctx := context.Background()
	a.usuarios.emails[a.empresaA.String()] = []string{"ana@a.com", "bia@a.com"}
	renova := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"Locação","parte":{"nome":"P"},"dataInicio":"2025-12-02",`+
		`"dataFim":"2026-12-01","renovacaoAutomatica":true,"mesesDeRenovacao":12}`)
	vence := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"Obra <A> & cia","parte":{"nome":"Zé"},"dataInicio":"2026-01-01",`+
		`"dataFim":"2026-12-20","emailDeAviso":"ANA@a.com"}`)
	a.criar(a.a, `{"tipo":"FORNECEDOR","titulo":"Vigilância","parte":{"nome":"Guarda S/A"},"valor":2000,`+
		`"indiceDeReajuste":"IPCA","dataInicio":"2025-12-20","emailDeAviso":"extra@a.com"}`)
	encerrado := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"dataInicio":"2026-01-01","dataFim":"2026-12-10"}`)
	a.ok(200, a.a, "POST", "/"+encerrado.ID+"/encerrar", `{"data":"2026-12-01"}`, nil)
	semAviso := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"dataInicio":"2026-01-01","dataFim":"2026-12-10","diasDeAviso":0}`)
	// vence em 3 dias, sem e-mail de aviso: vai para quem tem acesso
	a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"dataInicio":"2026-01-01","dataFim":"2026-12-10"}`)
	// empresa B sem a licença do módulo: nada sai
	a.usuarios.emails[a.empresaB.String()] = []string{"b@b.com"}
	bContrato := a.criar(a.b, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"dataInicio":"2026-01-01","dataFim":"2026-12-10"}`)
	a.licencas.semContrato[a.empresaB.String()] = true

	n, err := a.m.ProcessarVencimentos(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 { // renovado, vence, reajusta e o nº 6 (vence em 3 dias)
		t.Fatalf("alterados: %d", n)
	}
	a.processarFila()
	link := `<p><a href="https://app.modul.com.br/gestao-contratos">Abrir a Gestão de Contratos</a></p>`
	vencimento := email.Mensagem{Assunto: "Contrato nº 2 vence em 13 dias",
		CorpoHTML: "<p>O contrato nº 2 — <b>Obra &lt;A&gt; &amp; cia</b>, com Zé — vence em 13 dias (20/12/2026).</p>" +
			"<p>Ele <b>não</b> tem renovação automática: renove ou encerre no Modul.</p>" + link}
	reajuste := email.Mensagem{Assunto: "Reajuste do contrato nº 3 em 13 dias",
		CorpoHTML: "<p>O contrato nº 3 — <b>Vigilância</b>, com Guarda S/A — tem reajuste anual em 13 dias " +
			"(data-base 20/12/2026, índice IPCA).</p><p>IPCA acumulado em 12 meses (12/2025 a 11/2026): <b>4,91%</b>. " +
			"Valor atual R$ 2.000,00 → valor sugerido <b>R$ 2.098,20</b>.</p>" +
			"<p>O Modul não aplica o reajuste sozinho: use \"Aplicar reajuste\" no contrato.</p>" + link}
	var esperados []email.Mensagem
	for _, para := range []string{"ana@a.com", "bia@a.com"} {
		v := vencimento
		v.Para = para
		esperados = append(esperados, v)
	}
	enviados := a.carteiro.todos()
	var doVence, doReajuste, doDaB []email.Mensagem
	for _, m := range enviados {
		switch {
		case strings.HasPrefix(m.Assunto, "Contrato nº 2 "):
			doVence = append(doVence, m)
		case strings.HasPrefix(m.Assunto, "Reajuste do contrato nº 3 "):
			doReajuste = append(doReajuste, m)
		case strings.HasPrefix(m.Assunto, "Contrato nº 6 "):
			doDaB = append(doDaB, m)
		default:
			t.Errorf("e-mail inesperado: %+v", m)
		}
	}
	if len(doVence) != 2 || doVence[0] != esperados[0] || doVence[1] != esperados[1] {
		t.Fatalf("aviso de vencimento:\n%+v\nesperava\n%+v", doVence, esperados)
	}
	if len(doReajuste) != 3 || doReajuste[2].Para != "extra@a.com" {
		t.Fatalf("aviso de reajuste: %+v", doReajuste)
	}
	for _, m := range doReajuste {
		if m.Assunto != reajuste.Assunto || m.CorpoHTML != reajuste.CorpoHTML {
			t.Fatalf("aviso de reajuste:\n%+v\nesperava\n%+v", m, reajuste)
		}
	}
	if len(doDaB) != 2 || doDaB[0].Assunto != "Contrato nº 6 vence em 3 dias" {
		t.Fatalf("aviso de 3 dias: %+v", doDaB)
	}

	// a renovação automática fica no histórico, feita pelo sistema
	var r contratoJSON
	a.ok(200, a.a, "GET", "/"+renova.ID, "", &r)
	if *r.DataFim != "2027-12-01" || r.Versao != 1 || r.Situacao != Vigente {
		t.Fatalf("renovado: %+v", r)
	}
	rec := a.ok(200, a.a, "GET", "/"+renova.ID+"/alteracoes", "", nil)
	id := uuidNoTexto.FindString(corpo(rec))
	if corpo(rec) != `[{"id":"`+id+`","tipo":"RENOVACAO","data":"2026-12-07","descricao":"Renovação automática por 12 meses, `+
		`até 01/12/2027","valorAnterior":null,"valorNovo":null,"fimAnterior":"2026-12-01","fimNovo":"2027-12-01",`+
		`"percentual":null,"usuarioId":null,"usuarioNome":null,"criadoEm":"2026-12-07T12:00:00Z"}]` {
		t.Fatalf("histórico da renovação: %s", corpo(rec))
	}
	for _, id := range []string{encerrado.ID, semAviso.ID} {
		a.ok(200, a.a, "GET", "/"+id, "", &r)
		if r.Versao > 1 {
			t.Fatalf("contrato %s mudou: %+v", id, r)
		}
	}
	a.licencas.semContrato[a.empresaB.String()] = false
	a.ok(200, a.b, "GET", "/"+bContrato.ID, "", &r)
	if r.Versao != 0 {
		t.Fatalf("contrato de B mudou: %+v", r)
	}
	a.licencas.semContrato[a.empresaB.String()] = true

	// de novo no mesmo dia: nada (os avisos já saíram para este fim e esta data-base)
	if n, err := a.m.ProcessarVencimentos(ctx); err != nil || n != 0 {
		t.Fatalf("segunda vez: %d %v", n, err)
	}
	a.processarFila()
	if len(a.carteiro.todos()) != len(enviados) {
		t.Fatalf("e-mail repetido: %d", len(a.carteiro.todos()))
	}

	// mudou o fim: avisa de novo
	a.ok(200, a.a, "POST", "/"+vence.ID+"/aditivos", `{"descricao":"prorroga","novaDataFim":"2026-12-25"}`, nil)
	if n, err := a.m.ProcessarVencimentos(ctx); err != nil || n != 1 {
		t.Fatalf("depois do aditivo: %d %v", n, err)
	}
	a.processarFila()
	if todos := a.carteiro.todos(); len(todos) != len(enviados)+2 {
		t.Fatalf("aviso do novo fim: %d", len(todos))
	}
}

func TestBancoCentral(t *testing.T) {
	var chamadas atomic.Int32
	falhar := atomic.Bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chamadas.Add(1)
		if falhar.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		q := r.URL.Query()
		if r.URL.Path != "/dados/serie/bcdata.sgs.433/dados" || q.Get("formato") != "json" ||
			q.Get("dataInicial") != "01/01/2025" || q.Get("dataFinal") != "30/11/2026" {
			t.Errorf("consulta: %s", r.URL.String())
		}
		var b strings.Builder
		b.WriteString(`[{"data":"01/12/2024","valor":"9.99"}`) // fora do período
		for mes := novaData(2025, 1, 1); !mes.Depois(novaData(2026, 11, 1)); mes = mes.MaisMeses(1) {
			b.WriteString(`,{"data":"` + mes.br() + `","valor":" 0.40 "}`)
		}
		b.WriteString(`]`)
		_, _ = w.Write([]byte(b.String()))
	}))
	defer srv.Close()
	r := relogioDeTeste()
	s := NovaSerieDoBancoCentral(srv.URL+"/dados/serie/", r)
	ctx := context.Background()
	meses, ok := s.VariacoesMensais(ctx, IPCA, novaData(2025, 1, 1), novaData(2026, 11, 1))
	if !ok || len(meses) != 23 || meses[0].Mes.String() != "2025-01-01" || meses[0].Percentual != "0.40" {
		t.Fatalf("série: %v %+v", ok, meses)
	}
	if v := compor(IPCA, meses); v == nil || v.centesimos != 491 || v.de.String() != "2025-12-01" || v.ate.String() != "2026-11-01" {
		t.Fatalf("acumulado: %+v", v)
	}
	s.VariacoesMensais(ctx, IPCA, novaData(2025, 1, 1), novaData(2026, 11, 1))
	if chamadas.Load() != 1 {
		t.Fatalf("sem cache: %d", chamadas.Load())
	}
	if _, ok := s.VariacoesMensais(ctx, OUTRO_SEM_SERIE, novaData(2025, 1, 1), novaData(2026, 11, 1)); ok {
		t.Fatal("OUTRO tem série?")
	}

	falhar.Store(true)
	if _, ok := s.VariacoesMensais(ctx, IGPM, novaData(2025, 1, 1), novaData(2026, 11, 1)); ok {
		t.Fatal("falha virou série")
	}
	s.VariacoesMensais(ctx, IGPM, novaData(2025, 1, 1), novaData(2026, 11, 1))
	if chamadas.Load() != 2 {
		t.Fatalf("a falha não ficou no cache: %d", chamadas.Load())
	}
	r.Avancar(11 * time.Minute)
	s.VariacoesMensais(ctx, IGPM, novaData(2025, 1, 1), novaData(2026, 11, 1))
	if chamadas.Load() != 3 {
		t.Fatalf("a falha não venceu: %d", chamadas.Load())
	}
}

const OUTRO_SEM_SERIE = Outro

func TestCompor(t *testing.T) {
	serie := func(valor string, de Data, n int) []VariacaoMensal {
		var lista []VariacaoMensal
		for i := range n {
			lista = append(lista, VariacaoMensal{Mes: de.MaisMeses(i), Percentual: valor})
		}
		return lista
	}
	inicio := novaData(2025, 1, 1)
	for valor, esperado := range map[string]int64{"0.50": 617, "0.30": 366, "-0.10": -119, "0": 0} {
		if v := compor(IGPM, serie(valor, inicio, 14)); v == nil || v.centesimos != esperado {
			t.Errorf("%s: %+v", valor, v)
		}
	}
	if compor(IPCA, serie("0.4", inicio, 11)) != nil {
		t.Error("11 meses")
	}
	buraco := append(serie("0.4", inicio, 6), serie("0.4", inicio.MaisMeses(7), 6)...)
	if compor(IPCA, buraco) != nil {
		t.Error("meses com buraco")
	}
	// a data-base de março pega de março a fevereiro; sem fevereiro publicado, de fevereiro a janeiro
	ex := SerieDeExemplo{Relogio: relogioDeTeste()} // hoje 07/12/2026: publicado até 11/2026
	if v := dozeMesesAntes(context.Background(), INPC, novaData(2027, 3, 10), ex); v == nil ||
		v.de.String() != "2025-12-01" || v.ate.String() != "2026-11-01" || v.centesimos != 366 {
		t.Fatalf("exemplo: %+v", v)
	}
	if v := dozeMesesAntes(context.Background(), INPC, novaData(2026, 3, 10), ex); v == nil || v.ate.String() != "2026-02-01" {
		t.Fatalf("data-base passada: %+v", v)
	}
}
