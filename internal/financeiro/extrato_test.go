package financeiro

import (
	"strings"
	"testing"
)

// extratoOFX monta um OFX 1.x (SGML, sem fechar as tags dos campos, em Latin-1), como o dos bancos daqui.
func extratoOFX(transacoes ...string) []byte {
	var sb strings.Builder
	sb.WriteString("OFXHEADER:100\r\nDATA:OFXSGML\r\nVERSION:102\r\nENCODING:USASCII\r\nCHARSET:1252\r\n\r\n")
	sb.WriteString("<OFX>\r\n<BANKMSGSRSV1><STMTTRNRS><STMTRS><CURDEF>BRL\r\n<BANKTRANLIST>\r\n")
	for _, t := range transacoes {
		sb.WriteString(t)
	}
	sb.WriteString("</BANKTRANLIST></STMTRS></STMTTRNRS></BANKMSGSRSV1></OFX>\r\n")
	return []byte(sb.String())
}

func trn(fitid, data, valor, memo string) string {
	return "<STMTTRN>\r\n<TRNTYPE>OTHER\r\n<DTPOSTED>" + data + "120000[-3:BRT]\r\n<TRNAMT>" + valor +
		"\r\n<FITID>" + fitid + "\r\n<MEMO>" + memo + "\r\n</STMTTRN>\r\n"
}

type linhaDeTeste struct {
	ID        string  `json:"id"`
	Data      string  `json:"data"`
	Valor     float64 `json:"valor"`
	Descricao string  `json:"descricao"`
	Situacao  string  `json:"situacao"`
	ContaID   *string `json:"contaId"`
	Sugestoes []struct {
		ID     string  `json:"id"`
		Numero int64   `json:"numero"`
		Valor  float64 `json:"valor"`
	} `json:"sugestoes"`
	JaPagas []struct {
		ID            string `json:"id"`
		DataPagamento string `json:"dataPagamento"`
		SemBanco      bool   `json:"semBanco"`
	} `json:"jaPagas"`
	Regra *struct {
		Texto string `json:"texto"`
	} `json:"regra"`
}

func (a *ambiente) extrato(token, conta, situacao string) []linhaDeTeste {
	a.t.Helper()
	var linhas []linhaDeTeste
	a.ok(200, token, "GET", "/contas-bancarias/"+conta+"/extrato?situacao="+situacao, "", &linhas)
	return linhas
}

func porDescricao(linhas []linhaDeTeste, texto string) linhaDeTeste {
	for _, l := range linhas {
		if strings.Contains(l.Descricao, texto) {
			return l
		}
	}
	return linhaDeTeste{}
}

func TestLerOFX(t *testing.T) {
	// OFX 2 (XML), vírgula decimal, NAME + MEMO, entidade, sem FITID
	xml := `<?xml version="1.0"?><OFX><BANKTRANLIST><STMTTRN><DTPOSTED>20261201</DTPOSTED><TRNAMT>-1.234,5</TRNAMT>` +
		`<NAME>Posto &amp; Cia</NAME><MEMO>Diesel</MEMO></STMTTRN></BANKTRANLIST></OFX>`
	lista, err := lerOFX([]byte(xml))
	if err != nil || len(lista) != 1 {
		t.Fatalf("xml: %v %+v", err, lista)
	}
	if l := lista[0]; l.valor != -123450 || l.descricao != "Posto & Cia Diesel" || l.data.String() != "2026-12-01" || l.fitid == "" {
		t.Fatalf("xml: %+v", l)
	}
	// Latin-1 vira UTF-8
	latin := extratoOFX(trn("1", "20261202", "10.00", "TARIFA PACOTE SERVI\xc7OS"))
	if lista, err := lerOFX(latin); err != nil || lista[0].descricao != "TARIFA PACOTE SERVIÇOS" {
		t.Fatalf("latin-1: %v %+v", err, lista)
	}
	for _, ruim := range []string{"oi", "<OFX></OFX>", string(extratoOFX(trn("1", "2026", "1", "x"))),
		string(extratoOFX(trn("1", "20261202", "abc", "x")))} {
		if _, err := lerOFX([]byte(ruim)); err == nil {
			t.Fatalf("aceitou %q", ruim)
		}
	}
}

func TestExtratoImportarEConciliar(t *testing.T) {
	a := montar(t, nil)
	banco := a.criarConta(a.a, `{"nome":"Banco do Brasil","saldoInicial":1000}`)
	cimento := a.lancar(a.a, `{"tipo":"DESPESA","valor":350,"descricao":"Cimento","categoria":"Material","dataVencimento":"2026-12-05"}`)
	a.lancar(a.a, `{"tipo":"DESPESA","valor":350,"descricao":"Areia longe","categoria":"Material","dataVencimento":"2026-11-01"}`)
	medicao := a.lancar(a.a, `{"tipo":"RECEITA","valor":5000,"descricao":"Medição 3","categoria":"Obra","dataVencimento":"2026-12-03"}`)

	arquivo := extratoOFX(
		trn("A1", "20261204", "-350.00", "PAG BOLETO CIMENTO"),
		trn("A2", "20261203", "5000.00", "TED RECEBIDA CONSTRUTORA"),
		trn("A3", "20261206", "-42.90", "TARIFA PACOTE"),
		trn("A4", "20261206", "-200.00", "TRANSF PARA CAIXA"),
	)
	caminho := "/contas-bancarias/" + banco.ID + "/extrato"
	rec := a.enviar(a.a, caminho, "extrato.ofx", arquivo)
	if rec.Code != 200 || corpo(rec) != `{"novas":4,"repetidas":0,"de":"2026-12-03","ate":"2026-12-06"}` {
		t.Fatalf("importar: %d %s", rec.Code, rec.Body.String())
	}
	// o mesmo arquivo de novo não repete
	rec = a.enviar(a.a, caminho, "extrato.ofx", arquivo)
	if corpo(rec) != `{"novas":0,"repetidas":4,"de":"2026-12-03","ate":"2026-12-06"}` {
		t.Fatalf("reimportar: %s", rec.Body.String())
	}
	if rec := a.enviar(a.a, caminho, "foto.jpg", []byte("nada a ver")); rec.Code != 422 || !strings.Contains(rec.Body.String(), "EXTRATO_INVALIDO") {
		t.Fatalf("não OFX: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.enviar(a.leitor, caminho, "extrato.ofx", arquivo); rec.Code != 403 {
		t.Fatalf("leitor importou: %d", rec.Code)
	}
	if rec := a.enviar(a.b, caminho, "extrato.ofx", arquivo); rec.Code != 404 {
		t.Fatalf("outra empresa importou: %d", rec.Code)
	}
	a.erro(404, "FINANCEIRO.CONTA_BANCARIA_NAO_ENCONTRADA", a.b, "GET", caminho, "")
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", caminho+"?situacao=X", "")

	pendentes := a.extrato(a.leitor, banco.ID, "")
	if len(pendentes) != 4 || pendentes[0].Data != "2026-12-06" || pendentes[3].Data != "2026-12-03" {
		t.Fatalf("lista: %+v", pendentes)
	}
	pag := porDescricao(pendentes, "CIMENTO")
	if pag.Valor != -350 || len(pag.Sugestoes) != 1 || pag.Sugestoes[0].ID != cimento.ID {
		t.Fatalf("sugestão da despesa (a de novembro está longe demais): %+v", pag)
	}
	ted := porDescricao(pendentes, "TED")
	if len(ted.Sugestoes) != 1 || ted.Sugestoes[0].ID != medicao.ID {
		t.Fatalf("sugestão da receita: %+v", ted)
	}
	if tarifa := porDescricao(pendentes, "TARIFA"); len(tarifa.Sugestoes) != 0 {
		t.Fatalf("tarifa sem sugestão: %+v", tarifa)
	}

	// conciliar: a conta fica paga na data do extrato, no banco
	linha := caminho + "/" + pag.ID
	a.erro(422, "FINANCEIRO.CONCILIACAO_DIFERENTE", a.a, "POST", linha+"/conciliar", `{"contaId":"`+medicao.ID+`"}`)
	var conciliada linhaDeTeste
	a.ok(200, a.a, "POST", linha+"/conciliar", `{"contaId":"`+cimento.ID+`"}`, &conciliada)
	if conciliada.Situacao != LinhaConciliada || conciliada.ContaID == nil || *conciliada.ContaID != cimento.ID {
		t.Fatalf("conciliada: %+v", conciliada)
	}
	a.erro(422, "FINANCEIRO.LINHA_DO_EXTRATO_JA_RESOLVIDA", a.a, "POST", linha+"/conciliar", `{"contaId":"`+cimento.ID+`"}`)
	a.erro(422, "FINANCEIRO.LINHA_DO_EXTRATO_JA_RESOLVIDA", a.a, "POST", linha+"/ignorar", "")
	var paga lanc
	var pagina struct {
		Itens []lanc `json:"itens"`
	}
	a.ok(200, a.a, "GET", "/contas?situacao=PAGO", "", &pagina)
	for _, l := range pagina.Itens {
		if l.ID == cimento.ID {
			paga = l
		}
	}
	if paga.DataPagamento == nil || *paga.DataPagamento != "2026-12-04" {
		t.Fatalf("conta paga: %+v", pagina.Itens)
	}

	// lançar a tarifa: despesa nova, já paga
	tarifa := porDescricao(pendentes, "TARIFA")
	var lancada linhaDeTeste
	a.ok(201, a.a, "POST", caminho+"/"+tarifa.ID+"/lancar", `{"categoria":"Tarifas bancárias"}`, &lancada)
	if lancada.Situacao != LinhaConciliada || lancada.ContaID == nil {
		t.Fatalf("lançada: %+v", lancada)
	}
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho+"/"+ted.ID+"/lancar", `{}`)

	// ignorar e desfazer
	transf := porDescricao(pendentes, "TRANSF")
	a.ok(200, a.a, "POST", caminho+"/"+transf.ID+"/ignorar", "", nil)
	if ignoradas := a.extrato(a.a, banco.ID, "IGNORADA"); len(ignoradas) != 1 {
		t.Fatalf("ignoradas: %+v", ignoradas)
	}
	a.ok(200, a.a, "POST", caminho+"/"+transf.ID+"/desfazer", "", nil)
	a.erro(422, "FINANCEIRO.LINHA_DO_EXTRATO_NAO_IGNORADA", a.a, "POST", caminho+"/"+transf.ID+"/desfazer", "")

	// saldo do banco: 1000 - 350 - 42,90
	if c := a.conta(a.a, banco.ID); c.SaldoAtual != 607.10 || c.Movimentos != 2 {
		t.Fatalf("saldo: %+v", c)
	}
	if todas := a.extrato(a.a, banco.ID, "TODAS"); len(todas) != 4 {
		t.Fatalf("todas: %+v", todas)
	}
	if restantes := a.extrato(a.a, banco.ID, "PENDENTE"); len(restantes) != 2 {
		t.Fatalf("restantes: %+v", restantes)
	}
	a.erro(404, "FINANCEIRO.LINHA_DO_EXTRATO_NAO_ENCONTRADA", a.b, "POST", caminho+"/"+ted.ID+"/ignorar", "")
}
