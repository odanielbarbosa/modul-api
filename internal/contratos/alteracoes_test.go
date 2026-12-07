package contratos

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestReajusteRenovacaoEAditivo(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, corpoCompleto)
	caminho := "/" + c.ID

	// sugestão: IPCA de exemplo (0,40% ao mês) de 12/2025 a 11/2026, data-base 10/01/2027
	rec := a.ok(200, a.leitor, "GET", caminho+"/reajuste", "", nil)
	esperado := `{"dataBase":"2027-01-10","indice":"IPCA","percentual":4.91,"periodoInicio":"2025-12-01",` +
		`"periodoFim":"2026-11-30","valorAtual":1500.00,"valorSugerido":1573.65}`
	if corpo(rec) != esperado {
		t.Fatalf("sugestão:\n%s", corpo(rec))
	}

	// validação do corpo
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho+"/reajustes", `{}`)
	if !temCampo(p, "percentual", "percentual do reajuste é obrigatório") {
		t.Fatalf("%+v", p.Campos)
	}
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho+"/reajustes", `{"percentual":4.12345}`)
	if !temCampo(p, "percentual", "percentual com até 4 casas decimais") {
		t.Fatalf("%+v", p.Campos)
	}
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho+"/reajustes", `{"percentual":10000}`)
	a.regra("CONTRATOS.PERCENTUAL_INVALIDO", "O percentual do reajuste deve ficar acima de -100% e até 1000%.", a.a, "POST",
		caminho+"/reajustes", `{"percentual":1000.0001}`)
	a.regra("CONTRATOS.PERCENTUAL_INVALIDO", "O percentual do reajuste deve ficar acima de -100% e até 1000%.", a.a, "POST",
		caminho+"/reajustes", `{"percentual":-100}`)
	a.regra("CONTRATOS.DATA_BASE_INVALIDA", "O reajuste é anual: a data-base precisa ser a partir de 10/01/2027 (um ano depois do início).",
		a.a, "POST", caminho+"/reajustes", `{"percentual":5,"dataBase":"2026-06-01"}`)
	a.regra("CONTRATOS.REAJUSTE_ANTECIPADO", "O reajuste com data-base 10/01/2028 só pode ser aplicado a partir de 11/11/2027. "+
		"Até lá, o valor atual continua valendo.", a.a, "POST", caminho+"/reajustes", `{"percentual":5,"dataBase":"2028-01-10"}`)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "POST", caminho+"/reajustes", `{"percentual":4.91,"versao":7}`)

	// aplica o sugerido
	var r contratoJSON
	rec = a.ok(200, a.a, "POST", caminho+"/reajustes", `{"percentual":4.91,"versao":0}`, &r)
	if valorDe(rec, "valor") != "1573.65" || r.Versao != 1 || *r.UltimoReajusteEm != "2027-01-10" ||
		*r.ProximoReajusteEm != "2028-01-10" || *r.ReajusteDisponivelEm != "2027-11-11" {
		t.Fatalf("reajustado: %s", corpo(rec))
	}
	a.regra("CONTRATOS.REAJUSTE_ANTECIPADO", "O reajuste com data-base 10/01/2028 só pode ser aplicado a partir de 11/11/2027. "+
		"Até lá, o valor atual continua valendo.", a.a, "POST", caminho+"/reajustes", `{"percentual":5}`)
	a.regra("CONTRATOS.DATA_BASE_INVALIDA", "O reajuste é anual: a data-base precisa ser a partir de 10/01/2028 (um ano depois do último reajuste).",
		a.a, "POST", caminho+"/reajustes", `{"percentual":5,"dataBase":"2027-06-01"}`)

	// renovação à mão
	a.relogio.Avancar(time.Second)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho+"/renovar", `{"novoValor":-1}`)
	a.regra("CONTRATOS.RENOVACAO_INVALIDA", "A nova data de fim deve ser depois da atual (2027-01-09).", a.a, "POST",
		caminho+"/renovar", `{"novaDataFim":"2027-01-09"}`)
	a.regra("COMUM.DINHEIRO_INVALIDO", "Valor monetário com mais de 2 casas decimais: 1600.001", a.a, "POST",
		caminho+"/renovar", `{"novaDataFim":"2028-01-09","novoValor":1600.001}`)
	rec = a.ok(200, a.a, "POST", caminho+"/renovar", `{"novaDataFim":"2028-01-09","novoValor":1600,"versao":1}`, &r)
	if *r.DataFim != "2028-01-09" || valorDe(rec, "valor") != "1600.00" || r.Versao != 2 || r.Situacao != Vigente {
		t.Fatalf("renovado: %s", corpo(rec))
	}

	// aditivo com valor e data de assinatura; depois um só de texto (não muda o contrato nem a versão)
	a.relogio.Avancar(time.Second)
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho+"/aditivos", `{"descricao":"  "}`)
	if !temCampo(p, "descricao", "descrição do aditivo é obrigatória") {
		t.Fatalf("%+v", p.Campos)
	}
	a.regra("CONTRATOS.VIGENCIA_INVALIDA", "A data de fim não pode ser antes do início.", a.a, "POST", caminho+"/aditivos",
		`{"descricao":"x","novaDataFim":"2025-01-01"}`)
	a.ok(200, a.a, "POST", caminho+"/aditivos", `{"descricao":"  Inclusão de escoramento ","novoValor":1700,`+
		`"dataAssinatura":"2027-03-01"}`, &r)
	if r.Versao != 3 {
		t.Fatalf("aditivo: %+v", r)
	}
	a.relogio.Avancar(time.Second)
	a.ok(200, a.a, "POST", caminho+"/aditivos", `{"descricao":"Troca do responsável","versao":3}`, &r)
	if r.Versao != 3 {
		t.Fatalf("aditivo só de texto subiu a versão: %d", r.Versao)
	}

	// histórico, do mais recente ao mais antigo
	rec = a.ok(200, a.leitor, "GET", caminho+"/alteracoes", "", nil)
	ids := uuidNoTexto.FindAllString(corpo(rec), -1)
	u := a.usuarioA.String()
	esperado = `[{"id":"` + ids[0] + `","tipo":"ADITIVO","data":"2026-12-07","descricao":"Troca do responsável",` +
		`"valorAnterior":1700.00,"valorNovo":1700.00,"fimAnterior":"2028-01-09","fimNovo":"2028-01-09","percentual":null,` +
		`"usuarioId":"` + u + `","usuarioNome":"Ana Souza","criadoEm":"2026-12-07T12:00:03Z"},` +
		`{"id":"` + ids[2] + `","tipo":"ADITIVO","data":"2027-03-01","descricao":"Inclusão de escoramento",` +
		`"valorAnterior":1600.00,"valorNovo":1700.00,"fimAnterior":"2028-01-09","fimNovo":"2028-01-09","percentual":null,` +
		`"usuarioId":"` + u + `","usuarioNome":"Ana Souza","criadoEm":"2026-12-07T12:00:02Z"},` +
		`{"id":"` + ids[4] + `","tipo":"RENOVACAO","data":"2026-12-07","descricao":"Renovação até 09/01/2028",` +
		`"valorAnterior":1573.65,"valorNovo":1600.00,"fimAnterior":"2027-01-09","fimNovo":"2028-01-09","percentual":null,` +
		`"usuarioId":"` + u + `","usuarioNome":"Ana Souza","criadoEm":"2026-12-07T12:00:01Z"},` +
		`{"id":"` + ids[6] + `","tipo":"REAJUSTE","data":"2027-01-10","descricao":"Reajuste de 4,91% (IPCA), data-base 10/01/2027",` +
		`"valorAnterior":1500.00,"valorNovo":1573.65,"fimAnterior":"2027-01-09","fimNovo":"2027-01-09","percentual":4.9100,` +
		`"usuarioId":"` + u + `","usuarioNome":"Ana Souza","criadoEm":"2026-12-07T12:00:00Z"}]`
	if corpo(rec) != esperado {
		t.Fatalf("histórico:\n%s\nesperava\n%s", corpo(rec), esperado)
	}
	if rec := a.ok(200, a.a, "GET", "/"+a.criar(a.a, corpoCompleto).ID+"/alteracoes", "", nil); corpo(rec) != "[]" {
		t.Fatalf("histórico vazio: %s", corpo(rec))
	}
}

func TestReajusteSemIndiceESemValor(t *testing.T) {
	a := montar(t, nil)
	semValor := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"dataInicio":"2025-01-01"}`)
	a.regra("CONTRATOS.SEM_VALOR", "O contrato 1 não tem valor: informe o valor antes de reajustar.", a.a, "GET",
		"/"+semValor.ID+"/reajuste", "")
	a.regra("CONTRATOS.SEM_VALOR", "O contrato 1 não tem valor: informe o valor antes de reajustar.", a.a, "POST",
		"/"+semValor.ID+"/reajustes", `{"percentual":1}`)

	// índice OUTRO (sem série) e sem fim: sugestão sem percentual; percentual informado à mão, negativo
	c := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"valor":1000,"indiceDeReajuste":"OUTRO",`+
		`"dataInicio":"2025-12-20"}`)
	rec := a.ok(200, a.a, "GET", "/"+c.ID+"/reajuste", "", nil)
	if corpo(rec) != `{"dataBase":"2026-12-20","indice":"OUTRO","percentual":null,"periodoInicio":null,"periodoFim":null,`+
		`"valorAtual":1000.00,"valorSugerido":null}` {
		t.Fatalf("sugestão OUTRO: %s", corpo(rec))
	}
	rec = a.ok(200, a.a, "POST", "/"+c.ID+"/reajustes", `{"percentual":"-2.5"}`, nil)
	if valorDe(rec, "valor") != "975.00" {
		t.Fatalf("reajuste negativo: %s", corpo(rec))
	}
	rec = a.ok(200, a.a, "GET", "/"+c.ID+"/alteracoes", "", nil)
	if !strings.Contains(corpo(rec), `"descricao":"Reajuste de -2,50% (OUTRO), data-base 20/12/2026"`) ||
		!strings.Contains(corpo(rec), `"percentual":-2.5000`) {
		t.Fatalf("histórico: %s", corpo(rec))
	}

	// sem índice (NENHUM): sem próximo reajuste, mas com data em que dá para aplicar; descrição sem o índice
	n := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"valor":100,"dataInicio":"2025-12-20"}`)
	if n.ProximoReajusteEm != nil || *n.ReajusteDisponivelEm != "2026-10-21" {
		t.Fatalf("sem índice: %+v", n)
	}
	a.ok(200, a.a, "POST", "/"+n.ID+"/reajustes", `{"percentual":1.2345}`, nil)
	rec = a.ok(200, a.a, "GET", "/"+n.ID+"/alteracoes", "", nil)
	if !strings.Contains(corpo(rec), `"descricao":"Reajuste de 1,2345%, data-base 20/12/2026"`) ||
		!strings.Contains(corpo(rec), `"valorNovo":101.23`) {
		t.Fatalf("sem índice: %s", corpo(rec))
	}
	a.erro(404, "CONTRATOS.CONTRATO_NAO_ENCONTRADO", a.a, "GET", "/"+uuid.NewString()+"/reajuste", "")
}

func TestPrazoIndeterminado(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"dataInicio":"2025-01-01"}`)
	a.regra("CONTRATOS.PRAZO_INDETERMINADO", "Contrato por prazo indeterminado não tem renovação.", a.a, "POST",
		"/"+c.ID+"/renovar", `{"novaDataFim":"2030-01-01"}`)
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/"+c.ID+"/renovar", `{}`)
	if !temCampo(p, "novaDataFim", "nova data de fim é obrigatória") {
		t.Fatalf("%+v", p.Campos)
	}
	a.regra("COMUM.DATA_FORA_DO_INTERVALO", "A data 01/01/2200 está fora do intervalo aceito (de 01/01/1900 a 31/12/2199). Confira o ano.",
		a.a, "POST", "/"+c.ID+"/renovar", `{"novaDataFim":"2200-01-01"}`)
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/"+c.ID+"/encerrar", `{}`)
	if !temCampo(p, "data", "data do encerramento é obrigatória") {
		t.Fatalf("%+v", p.Campos)
	}
}

func TestPercentualEDecimal(t *testing.T) {
	for texto, esperado := range map[string]string{"10.555": "10.555", "1E+2": "100", "1.5E-3": "0.0015", "-0.10": "-0.10", "0.00": "0.00"} {
		d, ok := lerDecimal(texto)
		if !ok || d.plano() != esperado {
			t.Errorf("%s: %q", texto, d.plano())
		}
	}
	for p, esperado := range map[Percentual]string{49_000: "4,90%", 12_345: "1,2345%", 10_000_000: "1.000,00%", -25_000: "-2,50%"} {
		if p.texto() != esperado {
			t.Errorf("%d: %q", p, p.texto())
		}
	}
	if Dinheiro(123456789).reais() != "R$ 1.234.567,89" {
		t.Error(Dinheiro(123456789).reais())
	}
}
