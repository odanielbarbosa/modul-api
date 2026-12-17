package financeiro

import (
	"testing"
)

func TestSugerirPagas(t *testing.T) {
	l := LinhaDoExtrato{ID: "l", ContaBancariaID: "banco", Data: "2026-12-10", Valor: -35000, Situacao: LinhaPendente}
	base := Conta{Tipo: Despesa, Valor: 36000, Desconto: 1000, Situacao: Pago, DataVencimento: "2026-10-01", DataPagamento: "2026-12-09"}
	com := func(id string, mudar func(*Conta)) Conta {
		c := base
		c.ID = id
		mudar(&c)
		return c
	}
	pagas := []Conta{
		com("longe", func(c *Conta) { c.DataPagamento = "2026-11-20" }),
		com("do banco", func(c *Conta) { c.ContaBancariaID, c.DataPagamento = "banco", "2026-12-07" }),
		com("sem banco", func(*Conta) {}),
		com("outro banco", func(c *Conta) { c.ContaBancariaID = "outro" }),
		com("receita", func(c *Conta) { c.Tipo = Receita }),
		com("outro valor", func(c *Conta) { c.Desconto = 0 }),
		com("no cartão", func(c *Conta) { c.CartaoID = "x" }),
		com("pendente", func(c *Conta) { c.Situacao = Pendente }),
		com("ligada", func(c *Conta) { c.ContaBancariaID = "banco" }),
	}
	linhas := []LinhaDoExtrato{l, {ID: "m", Situacao: LinhaConciliada, ContaID: "ligada"}}
	got := sugerirPagas(l, pagas, contasLigadas(linhas))
	if len(got) != 2 || got[0].ID != "sem banco" || got[1].ID != "do banco" {
		t.Fatalf("sugestões: %+v", got)
	}
	for id, codigo := range map[string]string{"outro banco": "CONTA_PAGA_EM_OUTRO_BANCO", "receita": "CONCILIACAO_DIFERENTE",
		"outro valor": "CONCILIACAO_DIFERENTE", "no cartão": "CONTA_DO_CARTAO", "pendente": "CONTA_NAO_PAGA", "ligada": "CONTA_JA_CONCILIADA"} {
		for _, c := range pagas {
			if c.ID == id && codigoDe(podeLigar(l, c, contasLigadas(linhas))) != "FINANCEIRO."+codigo {
				t.Errorf("%s: %v", id, podeLigar(l, c, contasLigadas(linhas)))
			}
		}
	}
}

func TestLigarSomaNoSaldoUmaVez(t *testing.T) {
	sem := Conta{ID: "c", Tipo: Despesa, Valor: 100, Situacao: Pago, DataPagamento: "2026-12-09"}
	com := sem
	com.ContaBancariaID = "banco"
	chave := skResumoDaContaBancaria("banco") + " " + campoSaidas
	if x := somas(sem, com); x[chave] != 100 || len(x) != 2 { // a saída e a quantidade
		t.Fatalf("a que estava sem banco entra no saldo: %v", x)
	}
	if x := somas(com, com); len(x) != 0 {
		t.Fatalf("a que já era do banco não soma de novo: %v", x)
	}
}

func TestDiasPendentes(t *testing.T) {
	linhas := []LinhaDoExtrato{{Data: "2026-12-05", Situacao: LinhaPendente}, {Data: "2026-01-01", Situacao: LinhaConciliada},
		{Data: "2026-11-20", Situacao: LinhaPendente}}
	if de, ate, ok := diasPendentes(linhas); !ok || de.String() != "2026-11-20" || ate.String() != "2026-12-05" {
		t.Fatalf("dias: %s %s %v", de, ate, ok)
	}
	if _, _, ok := diasPendentes(linhas[1:2]); ok {
		t.Fatal("sem pendente não há o que buscar")
	}
}

func TestLigarContaJaPaga(t *testing.T) {
	a := montar(t, nil)
	banco := a.criarConta(a.a, `{"nome":"Banco","saldoInicial":1000}`)
	outro := a.criarConta(a.a, `{"nome":"Outro","saldoInicial":0}`)
	pagar := func(descricao, valor, baixa string) lanc {
		l := a.lancar(a.a, `{"tipo":"DESPESA","valor":`+valor+`,"descricao":"`+descricao+`","categoria":"Material","dataVencimento":"2026-11-01"}`)
		a.ok(200, a.a, "POST", "/contas/"+l.ID+"/pagar", baixa, nil)
		return l
	}
	noBanco := pagar("Cimento", "350", `{"dataPagamento":"2026-12-03","contaBancariaId":"`+banco.ID+`"}`)
	semBanco := pagar("Areia", "80", `{"dataPagamento":"2026-12-04"}`)
	pagar("Em outro", "350", `{"dataPagamento":"2026-12-04","contaBancariaId":"`+outro.ID+`"}`)
	a.ok(201, a.a, "POST", "/extrato/regras", `{"texto":"CIMENTO","tipo":"DESPESA","categoria":"Material"}`, nil)

	caminho := "/contas-bancarias/" + banco.ID + "/extrato"
	a.enviar(a.a, caminho, "extrato.ofx", extratoOFX(trn("A1", "20261204", "-350.00", "PAG CIMENTO"),
		trn("A2", "20261204", "-80.00", "PIX AREIA"), trn("A3", "20261205", "-350.00", "PAG CIMENTO DE NOVO")))
	linhas := a.extrato(a.a, banco.ID, "")
	cimento, areia, repetida := porDescricao(linhas, "PAG CIMENTO"), porDescricao(linhas, "AREIA"), porDescricao(linhas, "DE NOVO")
	for _, l := range linhas {
		if l.Descricao == "PAG CIMENTO" {
			cimento = l
		}
	}
	if len(cimento.Sugestoes) != 0 || len(cimento.JaPagas) != 1 || cimento.JaPagas[0].ID != noBanco.ID ||
		cimento.JaPagas[0].DataPagamento != "2026-12-03" || cimento.JaPagas[0].SemBanco || cimento.Regra != nil {
		t.Fatalf("já pagas do cimento: %+v", cimento)
	}
	if len(areia.JaPagas) != 1 || areia.JaPagas[0].ID != semBanco.ID || !areia.JaPagas[0].SemBanco {
		t.Fatalf("já pagas da areia: %+v", areia)
	}

	// a que já era do banco: liga sem mexer no saldo nem na data
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", caminho+"/"+cimento.ID+"/ligar", `{"contaId":"`+noBanco.ID+`"}`)
	var ligada linhaDeTeste
	a.ok(200, a.a, "POST", caminho+"/"+cimento.ID+"/ligar", `{"contaId":"`+noBanco.ID+`"}`, &ligada)
	if ligada.Situacao != LinhaConciliada || ligada.ContaID == nil || *ligada.ContaID != noBanco.ID {
		t.Fatalf("ligada: %+v", ligada)
	}
	if c := a.conta(a.a, banco.ID); c.SaldoAtual != 650 || c.Movimentos != 1 {
		t.Fatalf("somou duas vezes: %+v", c)
	}
	a.erro(422, "FINANCEIRO.LINHA_DO_EXTRATO_JA_RESOLVIDA", a.a, "POST", caminho+"/"+cimento.ID+"/ligar", `{"contaId":"`+noBanco.ID+`"}`)
	// a outra linha do mesmo valor não pega a mesma conta
	a.erro(422, "FINANCEIRO.CONTA_JA_CONCILIADA", a.a, "POST", caminho+"/"+repetida.ID+"/ligar", `{"contaId":"`+noBanco.ID+`"}`)
	repetida = porDescricao(a.extrato(a.a, banco.ID, ""), "DE NOVO")
	if len(repetida.JaPagas) != 0 || repetida.Regra == nil {
		t.Fatalf("a repetida volta a oferecer a regra: %+v", repetida)
	}

	// a sem banco passa a ser deste, com o saldo certo e a data do pagamento de antes
	a.ok(200, a.a, "POST", caminho+"/"+areia.ID+"/ligar", `{"contaId":"`+semBanco.ID+`"}`, nil)
	if c := a.conta(a.a, banco.ID); c.SaldoAtual != 570 || c.Movimentos != 2 {
		t.Fatalf("saldo com a areia: %+v", c)
	}
	var pagina Pagina[lanc]
	a.ok(200, a.a, "GET", "/contas?contaBancariaId="+banco.ID+"&ordenar=numero,asc", "", &pagina)
	if pagina.TotalItens != 2 || *pagina.Itens[1].DataPagamento != "2026-12-04" {
		t.Fatalf("contas do banco: %+v", pagina)
	}

	// desfazer o pagamento solta a linha ligada
	a.ok(200, a.a, "POST", "/contas/"+semBanco.ID+"/estornar", "", nil)
	if l := porDescricao(a.extrato(a.a, banco.ID, ""), "AREIA"); l.ID != areia.ID {
		t.Fatalf("a linha não voltou: %+v", l)
	}
	if c := a.conta(a.a, banco.ID); c.SaldoAtual != 650 {
		t.Fatalf("saldo depois de desfazer: %+v", c)
	}
}
