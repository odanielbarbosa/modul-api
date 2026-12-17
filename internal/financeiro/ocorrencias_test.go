package financeiro

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

func dia(t *testing.T, texto string) Data {
	t.Helper()
	d, ok := lerData(texto)
	if !ok {
		t.Fatalf("data inválida no teste: %q", texto)
	}
	return d
}

func vencimentos(contas []Conta) string {
	datas := make([]string, 0, len(contas))
	for _, c := range contas {
		datas = append(datas, c.DataVencimento)
	}
	return strings.Join(datas, ",")
}

// aluguelDeTeste vence todo dia 10, criada às 12h (UTC) do dia.
func aluguelDeTeste(t *testing.T, criada, vigencia string) Recorrente {
	t.Helper()
	return Recorrente{ID: "r", Tipo: Despesa, Valor: 200000, Descricao: "Aluguel", Categoria: "Aluguel", Periodicidade: Mensal,
		DataBase: "2026-01-10", VigenciaInicio: vigencia, Ativo: true, CriadoEm: dia(t, criada).t.Add(12 * time.Hour).UnixMilli()}
}

func TestInicioDaProjecao(t *testing.T) {
	hoje := dia(t, "2026-12-07")
	casos := []struct{ nome, criada, vigencia, quer string }{
		{"vigência antiga não inventa meses atrasados", "2026-12-07", "2026-01-01", "2026-12-01"},
		{"criada em novembro: novembro conta", "2026-11-20", "2026-01-01", "2026-11-01"},
		{"vigência depois da criação", "2026-11-20", "2026-12-10", "2026-12-10"},
		{"vigência no mês da criação", "2026-11-20", "2026-11-10", "2026-11-10"},
	}
	for _, c := range casos {
		if got := inicioDaProjecao(aluguelDeTeste(t, c.criada, c.vigencia), hoje); got.String() != c.quer {
			t.Errorf("%s: %s, queria %s", c.nome, got, c.quer)
		}
	}
	// o mês da criação é o de São Paulo: 01/12 à 1h UTC ainda é 30/11 aqui
	r := aluguelDeTeste(t, "2026-12-01", "2026-01-01")
	r.CriadoEm = time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC).UnixMilli()
	if got := inicioDaProjecao(r, hoje); got.String() != "2026-11-01" {
		t.Errorf("fuso: %s", got)
	}
	// sem a data de criação, o mês corrente (como era)
	r.CriadoEm = 0
	if got := inicioDaProjecao(r, hoje); got.String() != "2026-12-01" {
		t.Errorf("sem criadoEm: %s", got)
	}
}

func TestOcorrenciasDasRegrasNaViradaDoMes(t *testing.T) {
	r := aluguelDeTeste(t, "2026-10-15", "2026-10-15") // a de 10/10 é antes da vigência
	regras := []Recorrente{r}
	if got := vencimentos(ocorrenciasDasRegras(regras, filtro{fim: dia(t, "2026-11-30")}, dia(t, "2026-12-01"))); got != "2026-11-10" {
		t.Errorf("novembro em 1º de dezembro: %q", got)
	}
	if got := vencimentos(ocorrenciasDasRegras(regras, filtro{fim: dia(t, "2027-01-31")}, dia(t, "2027-01-05"))); got != "2026-11-10,2026-12-10,2027-01-10" {
		t.Errorf("acumuladas: %q", got)
	}
	// o período pedido corta dos dois lados
	f := filtro{inicio: dia(t, "2026-12-01"), fim: dia(t, "2026-12-31")}
	if got := vencimentos(ocorrenciasDasRegras(regras, f, dia(t, "2027-01-05"))); got != "2026-12-10" {
		t.Errorf("só dezembro: %q", got)
	}
	// por competência (a DRE), o mês passado também vem
	f = filtro{competenciaInicio: "2026-11", competenciaFim: "2026-11"}
	if got := vencimentos(ocorrenciasDasRegras(regras, f, dia(t, "2026-12-20"))); got != "2026-11-10" {
		t.Errorf("competência: %q", got)
	}
	// vigência encerrada: o que venceu dentro dela continua
	comFim := r
	comFim.VigenciaFim = "2026-11-30"
	if got := vencimentos(ocorrenciasDasRegras([]Recorrente{comFim}, filtro{}, dia(t, "2027-01-05"))); got != "2026-11-10" {
		t.Errorf("vigência encerrada: %q", got)
	}
	inativa := r
	inativa.Ativo = false
	if got := ocorrenciasDasRegras([]Recorrente{inativa}, filtro{}, dia(t, "2026-12-01")); len(got) != 0 {
		t.Errorf("inativa: %+v", got)
	}
	for nome, f := range map[string]filtro{"tipo": {tipo: Receita}, "centro": {centroDeCusto: "c"}, "fornecedor": {fornecedorOuCliente: "f"},
		"categoria": {categoria: "Outra"}, "contrato": {contrato: "c"}, "forma": {formaDePagamento: "PIX"}, "etiqueta": {etiqueta: "x"}} {
		if got := ocorrenciasDasRegras(regras, f, dia(t, "2026-12-01")); len(got) != 0 {
			t.Errorf("filtro %s: %+v", nome, got)
		}
	}
}

func TestOcorrenciaReconhecidaPelaDataOriginal(t *testing.T) {
	r := aluguelDeTeste(t, "2026-10-01", "2026-10-01")
	ocorrencias := ocorrenciasDasRegras([]Recorrente{r}, filtro{fim: dia(t, "2027-01-31")}, dia(t, "2027-01-05"))
	lancadas := jaLancadas(
		// a de novembro mudou de vencimento para fora do período: só a marca a acha
		[]marcaDaOcorrencia{{RegraID: "r", Data: "2026-11-10"}},
		[]Conta{
			{RecorrenteID: "r", DataVencimento: "2026-10-10"},                                 // antiga, sem o campo
			{RecorrenteID: "r", DataVencimento: "2027-01-10", Ocorrencia: "2026-12-10"},       // adiada para o dia da de janeiro
			{DataVencimento: "2027-01-10"}, {RecorrenteID: "x", DataVencimento: "2027-01-10"}, // não são dela
		})
	if got := vencimentos(semAsLancadas(ocorrencias, lancadas)); got != "2027-01-10" {
		t.Fatalf("em aberto: %q", got)
	}

	// editar a conta antiga guarda a data original; editar de novo não a troca
	antiga := Conta{RecorrenteID: "r", DataVencimento: "2026-11-10"}
	nova := antiga
	nova.DataVencimento = "2026-12-02"
	lembrarOcorrencia(antiga, &nova)
	outra := nova
	outra.DataVencimento = "2026-12-20"
	lembrarOcorrencia(nova, &outra)
	if outra.ocorrencia() != "2026-11-10" {
		t.Fatalf("original perdida: %+v", outra)
	}
	avulsa := Conta{DataVencimento: "2026-11-10"}
	lembrarOcorrencia(avulsa, &avulsa)
	if avulsa.Ocorrencia != "" {
		t.Fatalf("avulsa não tem ocorrência: %+v", avulsa)
	}
}

func TestVenceEm(t *testing.T) {
	r := aluguelDeTeste(t, "2026-12-01", "2026-12-01")
	r.DataBase, r.VigenciaFim = "2026-01-31", "2027-03-15"
	for data, quer := range map[string]bool{"2026-12-31": true, "2027-02-28": true, "2027-02-27": false, "2026-11-30": false, "2027-03-31": false} {
		if got := r.venceEm(dia(t, data)); got != quer {
			t.Errorf("%s: %v", data, got)
		}
	}
}

func TestJuntarPorVencimento(t *testing.T) {
	gravadas := []Conta{{DataVencimento: "2026-11-05"}, {DataVencimento: "2026-12-01"}}
	projetadas := []Conta{{DataVencimento: "2026-11-10"}, {DataVencimento: "2026-10-10"}}
	if got := vencimentos(juntarPorVencimento(gravadas, projetadas, 3)); got != "2026-10-10,2026-11-05,2026-11-10" {
		t.Fatalf("ordem e limite: %q", got)
	}
}

// avancarPara põe o relógio na data (9h em São Paulo) e renova o token, que vale uma hora.
func (a *ambiente) avancarPara(data string) {
	a.t.Helper()
	a.relogio.Avancar(dia(a.t, data).t.Add(12 * time.Hour).Sub(a.m.agora()))
	a.a = a.token(a.usuarioA, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
}

func (a *ambiente) criarRecorrente(corpo string) string {
	a.t.Helper()
	var regra comID
	a.ok(201, a.a, "POST", "/contas-recorrentes", corpo, &regra)
	return regra.ID
}

func (a *ambiente) listarIDs(consulta string) []string {
	a.t.Helper()
	var pagina Pagina[lanc]
	a.ok(200, a.a, "GET", "/contas?ordenar=dataVencimento,asc"+consulta, "", &pagina)
	ids := []string{}
	for _, l := range pagina.Itens {
		ids = append(ids, l.ID)
	}
	return ids
}

const aluguelDoDia10 = `{"tipo":"DESPESA","valor":2000,"descricao":"Aluguel","categoria":"Aluguel",` +
	`"periodicidade":"MENSAL","dataBase":"2026-12-10","vigenciaInicio":"2026-12-10"}`

func TestRecorrenteVencidaContinuaAtrasada(t *testing.T) {
	a := montar(t, nil) // 2026-12-07
	var cliente comID
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Cliente","tipo":"CLIENTE"}`, &cliente)
	aluguel := a.criarRecorrente(aluguelDoDia10)
	a.criarRecorrente(`{"tipo":"RECEITA","valor":300,"descricao":"Mensalidade","categoria":"Serviços","periodicidade":"MENSAL",` +
		`"dataBase":"2026-12-15","vigenciaInicio":"2026-12-15","fornecedorOuClienteId":"` + cliente.ID + `"}`)
	a.ok(200, a.a, "PUT", "/avisos/meu", `{"receberPorEmail":true,"diasDeAntecedencia":0}`, nil)
	a.usuarios[a.usuarioA.String()] = Destinatario{Email: "dono@empresa.com", Ativo: true, EmpresaID: a.empresaA.String(),
		Acessos: []string{AcessoVisualizar}}

	a.avancarPara("2027-01-02")
	// as atrasadas, como o contador do Início pede
	if ids := a.listarIDs("&situacao=PENDENTE&tipo=DESPESA&fim=2027-01-01"); len(ids) != 1 || ids[0] != aluguel+"@2026-12-10" {
		t.Fatalf("atrasadas: %v", ids)
	}
	rec := a.ok(200, a.a, "GET", "/contas/fluxo-de-caixa?inicio=2026-12-01&fim=2026-12-31", "", nil)
	if corpo(rec) != `{"totalReceitas":300.00,"totalDespesas":2000.00,"saldo":-1700.00}` {
		t.Fatalf("resumo de dezembro: %s", rec.Body.String())
	}
	rec = a.ok(200, a.a, "GET", "/contas/dre?inicio=2026-12&fim=2026-12", "", nil)
	if !strings.Contains(rec.Body.String(), `"totalDespesas":[2000.00]`) {
		t.Fatalf("dre de dezembro: %s", rec.Body.String())
	}
	rec = a.ok(200, a.a, "GET", "/contas/quem-me-deve", "", nil)
	if !strings.Contains(rec.Body.String(), `"nome":"Cliente"`) || !strings.Contains(rec.Body.String(), `"total":300.00,"quantidade":1,"maiorAtrasoEmDias":18`) {
		t.Fatalf("quem me deve: %s", rec.Body.String())
	}
	if n, err := a.m.EnviarAvisos(context.Background()); err != nil || n != 1 {
		t.Fatalf("aviso: %d %v", n, err)
	}
	if e := a.correio.enviados[0]; e.assunto != "Contas: 2 a vencer ou atrasadas (2 atrasadas)" || !strings.Contains(e.html, "Aluguel") {
		t.Fatalf("e-mail: %+v", e)
	}

	// paga: sai das atrasadas
	paga := a.lancar(a.a, `{"tipo":"DESPESA","valor":2000,"descricao":"Aluguel","categoria":"Aluguel",`+
		`"dataVencimento":"2026-12-10","recorrenteId":"`+aluguel+`"}`)
	a.ok(200, a.a, "POST", "/contas/"+paga.ID+"/pagar", "", nil)
	if ids := a.listarIDs("&situacao=PENDENTE&tipo=DESPESA&fim=2027-01-01"); len(ids) != 0 {
		t.Fatalf("depois de pagar: %v", ids)
	}
	// lançar de novo a mesma ocorrência não duplica
	a.erro(409, "FINANCEIRO.OCORRENCIA_JA_LANCADA", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":2000,"descricao":"Aluguel",`+
		`"categoria":"Aluguel","dataVencimento":"2026-12-10","recorrenteId":"`+aluguel+`"}`)
}

func TestDispensarOcorrencia(t *testing.T) {
	a := montar(t, nil)
	aluguel := a.criarRecorrente(aluguelDoDia10)
	a.avancarPara("2027-01-02")
	caminho := "/contas-recorrentes/" + aluguel + "/dispensar"
	a.erro(403, "COMUM.ACESSO_NEGADO", a.token(a.usuarioA, a.empresaA, []string{AcessoVisualizar}), "POST", caminho, `{"data":"2026-12-10"}`)
	if p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho, `{}`); !temCampo(p, "data", "data da ocorrência é obrigatória") {
		t.Fatalf("validação: %+v", p)
	}
	for _, data := range []string{"2026-12-11", "2026-11-10", "2030-01-10"} {
		a.erro(422, "FINANCEIRO.OCORRENCIA_INVALIDA", a.a, "POST", caminho, `{"data":"`+data+`"}`)
	}
	var dispensada lanc
	a.ok(200, a.a, "POST", caminho, `{"data":"2026-12-10"}`, &dispensada)
	if dispensada.Situacao != Cancelado || dispensada.DataVencimento != "2026-12-10" || dispensada.Recorrente {
		t.Fatalf("dispensada: %+v", dispensada)
	}
	a.erro(409, "FINANCEIRO.OCORRENCIA_JA_LANCADA", a.a, "POST", caminho, `{"data":"2026-12-10"}`)
	// só ela sai; a de janeiro continua
	if ids := a.listarIDs("&situacao=PENDENTE&fim=2027-01-31"); len(ids) != 1 || ids[0] != aluguel+"@2027-01-10" {
		t.Fatalf("em aberto: %v", ids)
	}
	rec := a.ok(200, a.a, "GET", "/contas/fluxo-de-caixa?inicio=2026-12-01&fim=2026-12-31", "", nil)
	if !strings.Contains(rec.Body.String(), `"totalDespesas":0.00`) {
		t.Fatalf("dispensada somou: %s", rec.Body.String())
	}
	a.ok(200, a.a, "POST", "/contas-recorrentes/"+aluguel+"/cancelar", "", nil)
	a.erro(422, "FINANCEIRO.RECORRENTE_DESATIVADO", a.a, "POST", caminho, `{"data":"2027-01-10"}`)
}

func TestMudarADataDaOcorrenciaNaoDuplica(t *testing.T) {
	a := montar(t, nil)
	aluguel := a.criarRecorrente(aluguelDoDia10)
	base := `"tipo":"DESPESA","valor":2000,"descricao":"Aluguel","categoria":"Aluguel"`
	l := a.lancar(a.a, `{`+base+`,"dataVencimento":"2026-12-10","recorrenteId":"`+aluguel+`"}`)
	a.ok(200, a.a, "PUT", "/contas/"+l.ID, `{`+base+`,"dataVencimento":"2027-02-03","versao":0}`, nil)
	// o filtro só de dezembro não vê a conta, e mesmo assim a ocorrência não volta
	if ids := a.listarIDs("&inicio=2026-12-01&fim=2026-12-31"); len(ids) != 0 {
		t.Fatalf("dezembro duplicou: %v", ids)
	}
	if ids := a.listarIDs("&fim=2027-02-28"); len(ids) != 3 || ids[1] != l.ID { // 10/01, 03/02 (a adiada), 10/02
		t.Fatalf("até fevereiro: %v", ids)
	}

	// já lançada com outra data (a projeção editada no formulário)
	a.erro(422, "FINANCEIRO.OCORRENCIA_INVALIDA", a.a, "POST", "/contas",
		`{`+base+`,"dataVencimento":"2027-01-12","dataDaOcorrencia":"2027-01-11","recorrenteId":"`+aluguel+`"}`)
	jan := a.lancar(a.a, `{`+base+`,"dataVencimento":"2027-01-12","dataDaOcorrencia":"2027-01-10","recorrenteId":"`+aluguel+`"}`)
	if ids := a.listarIDs("&inicio=2027-01-01&fim=2027-01-31"); len(ids) != 1 || ids[0] != jan.ID {
		t.Fatalf("janeiro: %v", ids)
	}

	// conta de antes do campo (sem ocorrencia nem marca): vale pelo vencimento e, ao editar, guarda a data
	fev := a.lancar(a.a, `{`+base+`,"dataVencimento":"2027-02-10","recorrenteId":"`+aluguel+`"}`)
	a.tornarAntiga(fev.ID, "2027-02-10", aluguel)
	if ids := a.listarIDs("&inicio=2027-02-05&fim=2027-02-28"); len(ids) != 1 || ids[0] != fev.ID {
		t.Fatalf("antiga pelo vencimento: %v", ids)
	}
	a.erro(409, "FINANCEIRO.OCORRENCIA_JA_LANCADA", a.a, "POST", "/contas", `{`+base+`,"dataVencimento":"2027-02-10","recorrenteId":"`+aluguel+`"}`)
	a.ok(200, a.a, "PUT", "/contas/"+fev.ID, `{`+base+`,"dataVencimento":"2027-03-20","versao":0}`, nil)
	if ids := a.listarIDs("&inicio=2027-02-05&fim=2027-02-28"); len(ids) != 0 {
		t.Fatalf("antiga editada duplicou: %v", ids)
	}
}

// tornarAntiga deixa a conta como as gravadas antes da data original: sem o campo e sem a marca.
func (a *ambiente) tornarAntiga(id, vencimento, regra string) {
	a.t.Helper()
	e := tenant.DaRotina(a.empresaA)
	ctx := context.Background()
	t := a.m.novaTransacao()
	t.excluir(a.m.chave(e, skOcorrencia(vencimento, regra)), "attribute_exists(PK)")
	if err := a.m.executar(ctx, t); err != nil {
		a.t.Fatal(err)
	}
	_, err := a.m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{TableName: aws.String(a.m.tabela),
		Key: a.m.chave(e, skConta(vencimento, id)), UpdateExpression: aws.String("REMOVE ocorrencia"),
		ConditionExpression: aws.String("attribute_exists(PK)")})
	if err != nil {
		a.t.Fatal(err)
	}
}
