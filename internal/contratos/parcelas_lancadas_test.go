package contratos

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

var _ financeiroapi.VencimentosDosContratos = (*financeiroFalso)(nil)

func (f *financeiroFalso) ContasVivasDoContrato(_ context.Context, e tenant.EmpresaID, contrato string) ([]financeiroapi.ContaViva, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var vivas []financeiroapi.ContaViva
	for _, c := range f.contas[e.String()+"|"+contrato] { // já na ordem do vencimento
		if c.situacao != "CANCELADO" {
			vivas = append(vivas, financeiroapi.ContaViva{Vencimento: c.vencimento, Centavos: c.centavos, Paga: c.situacao == "PAGO"})
		}
	}
	return vivas, nil
}

// pagarContas marca como pagas as n primeiras contas pendentes do contrato.
func (f *financeiroFalso) pagarContas(e uuid.UUID, contrato string, quantas int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.contas[e.String()+"|"+contrato] {
		if quantas > 0 && c.situacao == "PENDENTE" {
			c.situacao = "PAGO"
			quantas--
		}
	}
}

func contasDe(centavos int64, paga bool, vencimentos ...string) lancadas {
	var l lancadas
	for _, v := range vencimentos {
		l = append(l, financeiroapi.ContaViva{Vencimento: v, Centavos: centavos, Paga: paga})
	}
	return l
}

func codigoDe(err error) string {
	var e *erros.Erro
	if errors.As(err, &e) {
		return e.Codigo
	}
	return ""
}

func TestProximoVencimento(t *testing.T) {
	inicio := novaData(2026, 1, 10)
	casos := map[string]struct {
		l     lancadas
		passo int
		quer  string
	}{
		"nenhuma":                         {nil, 1, "2026-01-10"},
		"mensal":                          {contasDe(1, true, "2026-01-10", "2026-02-10", "2026-03-10"), 1, "2026-04-10"},
		"uma só":                          {contasDe(1, true, "2026-01-10"), 3, "2026-04-10"},
		"o dia 31 volta":                  {contasDe(1, true, "2026-01-31", "2026-02-28"), 1, "2026-03-31"},
		"última adiada uns dias":          {contasDe(1, true, "2026-01-10", "2026-02-10", "2026-03-13"), 1, "2026-04-10"},
		"última adiantada uns dias":       {contasDe(1, true, "2026-01-10", "2026-02-10", "2026-03-07"), 1, "2026-04-10"},
		"uma cancelada no meio não volta": {contasDe(1, true, "2026-01-10", "2026-03-10"), 1, "2026-04-10"},
	}
	for nome, c := range casos {
		if v := c.l.proximoVencimento(inicio, c.passo).String(); v != c.quer {
			t.Errorf("%s: %s, esperava %s", nome, v, c.quer)
		}
	}
}

func TestParcelasALancarDepoisDasJaLancadas(t *testing.T) {
	v := Dinheiro(100_000)
	mensal := Contrato{Numero: 7, Valor: &v, Periodicidade: Mensal, DataInicio: "2026-01-10", DataFim: "2026-12-31",
		IndiceDeReajuste: Nenhum}
	ano := []string{"2026-01-10", "2026-02-10", "2026-03-10", "2026-04-10", "2026-05-10", "2026-06-10", "2026-07-10",
		"2026-08-10", "2026-09-10", "2026-10-10", "2026-11-10", "2026-12-10"}
	renovado := mensal
	renovado.DataFim = "2027-06-30"
	semFim := mensal
	semFim.DataFim = ""
	unico := Contrato{Numero: 8, Valor: &v, Periodicidade: Unico, DataInicio: "2026-01-10", IndiceDeReajuste: Nenhum}
	doze, duas := 12, 2

	casos := map[string]struct {
		c          Contrato
		l          lancadas
		primeiro   Data
		quantidade *int
		codigo     string
		primeira   string
		ultima     string
		parcelas   int
		centavos   int64
	}{
		"renovado, ano pago: continua":      {c: renovado, l: contasDe(1, true, ano...), primeira: "2027-01-10", ultima: "2027-06-10", parcelas: 6, centavos: 100_000},
		"renovado, com pendentes: continua": {c: renovado, l: contasDe(1, false, ano...), primeira: "2027-01-10", ultima: "2027-06-10", parcelas: 6, centavos: 100_000},
		"sem renovar, tudo pago":            {c: mensal, l: contasDe(1, true, ano...), codigo: "CONTRATOS.PARCELAS_JA_LANCADAS"},
		"sem renovar, tudo pendente":        {c: mensal, l: contasDe(1, false, ano...), codigo: "CONTRATOS.CONTAS_JA_LANCADAS"},
		"desde o início repete":             {c: renovado, l: contasDe(1, true, ano...), primeiro: novaData(2026, 1, 10), codigo: "CONTRATOS.PARCELA_JA_LANCADA"},
		"começa antes e cai numa lançada":   {c: renovado, l: contasDe(1, true, "2026-03-10"), primeiro: novaData(2026, 2, 10), quantidade: &duas, codigo: "CONTRATOS.PARCELA_JA_LANCADA"},
		"sem fim, pago: mais um ano":        {c: semFim, l: contasDe(1, true, ano...), primeira: "2027-01-10", ultima: "2027-12-10", parcelas: 12, centavos: 100_000},
		"sem fim, com pendentes":            {c: semFim, l: contasDe(1, false, ano...), codigo: "CONTRATOS.CONTAS_JA_LANCADAS"},
		"passa do fim, com pendentes":       {c: renovado, l: contasDe(1, false, ano...), quantidade: &doze, codigo: "CONTRATOS.CONTAS_JA_LANCADAS"},
		"único já lançado":                  {c: unico, l: contasDe(100_000, true, "2026-01-10"), codigo: "CONTRATOS.PARCELAS_JA_LANCADAS"},
		"único já lançado, com quantidade":  {c: unico, l: contasDe(100_000, true, "2026-01-10"), quantidade: &duas, codigo: "CONTRATOS.PARCELAS_JA_LANCADAS"},
		"único com aditivo: só a diferença": {c: unico, l: contasDe(60_000, true, "2026-01-10"), quantidade: &duas, primeira: "2026-02-10", ultima: "2026-03-10", parcelas: 2, centavos: 20_000},
	}
	for nome, c := range casos {
		parcelas, err := parcelasALancar(c.c, nil, c.l, c.primeiro, c.quantidade)
		if codigo := codigoDe(err); codigo != c.codigo {
			t.Errorf("%s: %v", nome, err)
			continue
		}
		if c.codigo != "" {
			continue
		}
		if len(parcelas) != c.parcelas || parcelas[0].Vencimento != c.primeira ||
			parcelas[len(parcelas)-1].Vencimento != c.ultima || parcelas[0].Centavos != c.centavos {
			t.Errorf("%s: %+v", nome, parcelas)
		}
	}
	_, err := parcelasALancar(renovado, nil, contasDe(1, true, ano...), novaData(2026, 1, 10), nil)
	if err == nil || !strings.Contains(err.Error(), "vencimento em 10/01/2026. A próxima parcela a lançar vence em 10/01/2027.") {
		t.Errorf("mensagem: %v", err)
	}
}

func TestLancarDepoisDeRenovar(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, `{"tipo":"FORNECEDOR","titulo":"Locação","parte":{"nome":"Andaimes Silva"},"valor":1000,`+
		`"periodicidade":"MENSAL","dataInicio":"2026-10-10","dataFim":"2026-12-31"}`)
	caminho := "/" + c.ID + "/contas"
	rec := a.ok(200, a.leitor, "GET", caminho+"/sugestao", "", nil)
	if corpo(rec) != `{"lancadas":0,"pagas":0,"pendentes":0,"ultimoVencimento":null,"primeiroVencimento":"2026-10-10",`+
		`"quantidade":3,"valorQueFalta":null}` {
		t.Fatalf("antes de lançar: %s", corpo(rec))
	}
	a.ok(201, a.a, "POST", caminho, "", nil)
	a.financeiro.pagarContas(a.empresaA, c.ID, 2)
	a.ok(200, a.a, "POST", "/"+c.ID+"/renovar", `{"novaDataFim":"2027-03-31"}`, nil)

	rec = a.ok(200, a.leitor, "GET", caminho+"/sugestao", "", nil)
	if corpo(rec) != `{"lancadas":3,"pagas":2,"pendentes":1,"ultimoVencimento":"2026-12-10",`+
		`"primeiroVencimento":"2027-01-10","quantidade":3,"valorQueFalta":null}` {
		t.Fatalf("depois de renovar: %s", corpo(rec))
	}
	a.regra("CONTRATOS.PARCELA_JA_LANCADA", "Já existe conta deste contrato com vencimento em 10/10/2026. A próxima "+
		"parcela a lançar vence em 10/01/2027.", a.a, "POST", caminho, `{"primeiroVencimento":"2026-10-10"}`)
	a.ok(201, a.a, "POST", caminho, "", nil)
	p := a.financeiro.lancados[len(a.financeiro.lancados)-1].Parcelas
	if len(p) != 3 || p[0].Vencimento != "2027-01-10" || p[2].Vencimento != "2027-03-10" {
		t.Fatalf("parcelas novas: %+v", p)
	}
	a.erro(404, "CONTRATOS.CONTRATO_NAO_ENCONTRADO", a.b, "GET", caminho+"/sugestao", "")
}

func TestRotinaSegueDepoisDoErroDeUmaEmpresa(t *testing.T) {
	ids := []string{uuid.NewString(), "não é uuid", uuid.NewString(), uuid.NewString()}
	falhou := errors.New("banco fora")
	var vistas []string
	n, err := porCadaEmpresa(context.Background(), ids, func(e tenant.EmpresaID) (int, error) {
		vistas = append(vistas, e.String())
		if e.String() == ids[0] || e.String() == ids[2] {
			return 1, falhou
		}
		return 2, nil
	})
	if n != 4 || len(vistas) != 3 || !errors.Is(err, falhou) || strings.Count(err.Error(), "banco fora") != 2 ||
		!strings.Contains(err.Error(), ids[0]) || !strings.Contains(err.Error(), ids[2]) {
		t.Fatalf("%d %v %v", n, vistas, err)
	}
	if n, err := porCadaEmpresa(context.Background(), ids[3:], func(tenant.EmpresaID) (int, error) { return 2, nil }); n != 2 || err != nil {
		t.Fatalf("sem erro: %d %v", n, err)
	}
	ctx, cancelar := context.WithCancel(context.Background())
	cancelar()
	if _, err := porCadaEmpresa(ctx, ids, func(tenant.EmpresaID) (int, error) {
		t.Error("rodou com o contexto encerrado")
		return 0, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("contexto: %v", err)
	}
}

func TestValorNaoFicaAbaixoDoMedido(t *testing.T) {
	contrato := func(valor int64, cobra string) Contrato {
		v := Dinheiro(valor)
		return Contrato{Valor: &v, ComoCobra: cobra}
	}
	casos := map[string]struct {
		antes, depois int64
		cobra         string
		recusa        bool
	}{
		"abaixo do medido":              {100_000, 49_999, CobraPorMedicao, true},
		"igual ao medido":               {100_000, 50_000, CobraPorMedicao, false},
		"aumento que ainda fica abaixo": {30_000, 40_000, CobraPorMedicao, true},
		"não mudou (dado antigo)":       {30_000, 30_000, CobraPorMedicao, false},
		"por parcelas":                  {100_000, 10, CobraEmParcelas, false},
	}
	for nome, c := range casos {
		err := exigirValorDoMedido(contrato(c.antes, c.cobra), contrato(c.depois, c.cobra), 50_000)
		if (codigoDe(err) == "CONTRATOS.VALOR_ABAIXO_DO_MEDIDO") != c.recusa {
			t.Errorf("%s: %v", nome, err)
		}
	}
}

func TestAditivoEEdicaoAbaixoDoMedido(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"Reforma","parte":{"nome":"Prefeitura"},"valor":1000,`+
		`"dataInicio":"2026-11-01","dataFim":"2027-11-01","comoCobra":"MEDICAO"}`)
	med := a.medir(c.ID, `{`+periodo+`,"valor":600}`)
	// rascunho não prende o valor
	a.ok(200, a.a, "POST", "/"+c.ID+"/aditivos", `{"descricao":"Reduz","novoValor":700}`, nil)
	a.ok(200, a.a, "POST", "/"+c.ID+"/medicoes/"+med.ID+"/aprovar", "", nil)
	const mensagem = "O contrato já tem R$ 600,00 medidos e aprovados: o valor não pode ficar em R$ 599,99. " +
		"Informe um valor a partir do medido ou cancele medições antes."
	const codigo = "CONTRATOS.VALOR_ABAIXO_DO_MEDIDO"
	a.regra(codigo, mensagem, a.a, "POST", "/"+c.ID+"/aditivos", `{"descricao":"Reduz","novoValor":599.99}`)
	a.regra(codigo, mensagem, a.a, "POST", "/"+c.ID+"/renovar", `{"novaDataFim":"2028-11-01","novoValor":599.99}`)
	editar := func(valor string) string {
		return `{"tipo":"CLIENTE","titulo":"Reforma","parte":{"nome":"Prefeitura"},"valor":` + valor +
			`,"dataInicio":"2026-11-01","dataFim":"2027-11-01","comoCobra":"MEDICAO"}`
	}
	a.regra(codigo, mensagem, a.a, "PUT", "/"+c.ID, editar("599.99"))
	a.ok(200, a.a, "PUT", "/"+c.ID, editar("600"), nil)
}
