package lia

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A limpeza da resposta do modelo (o PropostaTest do Java), a leitura da escolha, a instrução e as regras do pacote.

var despesa = Acao{Codigo: "FIN.REGISTRAR", Modulo: "FIN", Acesso: "FIN_EDITAR", Descricao: "Registrar lançamento",
	Esquema: json.RawMessage(`{"type":"object","properties":{"tipo":{},"valor":{},"dataVencimento":{},"descricao":{}},` +
		`"required":["tipo","valor","dataVencimento"]}`)}

var topicosDaProposta = []Topico{
	{Codigo: "FIN.CONTAS", Titulo: "Lançamentos", Caminho: "/fin/contas", Texto: "Clique em Novo."},
	{Codigo: "PLAT.USUARIOS", Titulo: "Usuários", Caminho: "/usuarios", Restrito: true},
	{Codigo: "PLAT.SENHA", Titulo: "Senha", Texto: "Esqueceu a senha?"},
}

var (
	repertorioAcao  = Repertorio{Licenciado: true, ModoAcao: true, Acoes: []Acao{despesa}, Topicos: topicosDaProposta}
	repertorioAjuda = Repertorio{AcoesDaLicenca: []Acao{despesa}, Topicos: topicosDaProposta}
)

func resposta(tipo, acao, mensagem, tela string) RespostaDoModelo {
	return RespostaDoModelo{Tipo: tipo, Acao: acao, Mensagem: mensagem, Tela: tela, TokensEntrada: 10, TokensSaida: 2}
}

func jsonDe(t *testing.T, v any) string {
	t.Helper()
	b, err := jsonSemEscaparHTML(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMantemSoCamposDaAcaoEJuntaOsObrigatoriosQueFaltam(t *testing.T) {
	r := RespostaDoModelo{Tipo: "ACAO", Acao: "FIN.REGISTRAR", Valores: Valores{
		{"tipo", json.RawMessage(`"DESPESA"`)}, {"valor", json.RawMessage(`130`)}, {"inventado", json.RawMessage(`"x"`)},
		{"descricao", json.RawMessage(`" "`)}}, Faltando: []string{"descricao", "naoExiste"},
		Mensagem: "Entendi uma despesa de R$ 130.", TokensEntrada: 50}
	p := propostaDe(r, repertorioAcao)
	if p.Tipo != TipoAcao || p.Acao == nil || p.Acao.Codigo != "FIN.REGISTRAR" || p.LicencaNecessaria ||
		jsonDe(t, p.Valores) != `{"tipo":"DESPESA","valor":130}` ||
		strings.Join(p.Faltando, ",") != "descricao,dataVencimento" || p.Mensagem != "Entendi uma despesa de R$ 130." {
		t.Fatalf("%+v", p)
	}
}

func TestSemTipoAAcaoValidaDecide(t *testing.T) {
	p := propostaDe(RespostaDoModelo{Acao: "FIN.REGISTRAR", Valores: Valores{{"valor", json.RawMessage("1")}}, Mensagem: "ok"},
		repertorioAcao)
	if p.Tipo != TipoAcao || p.Acao.Codigo != "FIN.REGISTRAR" {
		t.Fatalf("%+v", p)
	}
}

func TestAcaoQueOUsuarioNaoPodeUsarViraAjudaSemAcao(t *testing.T) {
	p := propostaDe(RespostaDoModelo{Tipo: "ACAO", Acao: "OUTRO.APAGAR_TUDO", Valores: Valores{{"x", json.RawMessage("1")}}},
		repertorioAcao)
	if p.Tipo != TipoAjuda || p.Acao != nil || len(p.Valores) != 0 || p.Mensagem != semResposta {
		t.Fatalf("%+v", p)
	}
}

func TestAjudaApontaSoTelaDoCatalogoQueOUsuarioPodeAbrir(t *testing.T) {
	boa := propostaDe(resposta("AJUDA", "", "1. Abra Lançamentos.", "FIN.CONTAS"), repertorioAjuda)
	if boa.Tipo != TipoAjuda || boa.Tela == nil || *boa.Tela != (Tela{"FIN.CONTAS", "Lançamentos", "/fin/contas"}) {
		t.Fatalf("%+v", boa)
	}
	for _, tela := range []string{"INVENTADA.TELA", "PLAT.USUARIOS", "PLAT.SENHA"} {
		if p := propostaDe(resposta("AJUDA", "", "x", tela), repertorioAjuda); p.Tela != nil {
			t.Errorf("%s não é tela: %+v", tela, p.Tela)
		}
	}
}

func TestAjudaPodeSerMaisLongaQueAMensagemDeAcao(t *testing.T) {
	longa := strings.Repeat("a", 2000)
	if n := len(propostaDe(resposta("AJUDA", "", longa, ""), repertorioAjuda).Mensagem); n != 1200 {
		t.Fatalf("ajuda: %d", n)
	}
	if n := len(propostaDe(resposta("ACAO", "FIN.REGISTRAR", longa, ""), repertorioAcao).Mensagem); n != 500 {
		t.Fatalf("ação: %d", n)
	}
	// o corte conta como o Java (UTF-16): 😀 vale 2
	if got := cortar(strings.Repeat("😀", 3), 4); got != "😀😀" {
		t.Fatalf("corte: %q", got)
	}
}

func TestPedidoDeAcaoSemALicencaRespondeComAMensagemDoBackendEATela(t *testing.T) {
	p := propostaDe(resposta("ACAO_DA_LICENCA", "FIN.REGISTRAR", "texto do modelo", "FIN.CONTAS"), repertorioAjuda)
	if p.Tipo != TipoAcaoDaLicenca || !p.LicencaNecessaria || p.Acao != nil || len(p.Valores) != 0 ||
		p.Tela.Caminho != "/fin/contas" {
		t.Fatalf("%+v", p)
	}
	want := "Fazer isso pelo assistente faz parte da licença da LIA. Peça ao gestor da empresa para " +
		"contratar; enquanto isso, você pode fazer pela tela Lançamentos."
	if p.Mensagem != want {
		t.Fatalf("mensagem: %q", p.Mensagem)
	}
}

func TestAcaoDaLicencaEscolhidaSemTipoTambemViraPedidoDaLicenca(t *testing.T) {
	p := propostaDe(resposta("", "FIN.REGISTRAR", "", ""), repertorioAjuda)
	if p.Tipo != TipoAcaoDaLicenca || p.Tela != nil || !strings.HasSuffix(p.Mensagem, "pela tela do módulo, no menu.") {
		t.Fatalf("%+v", p)
	}
}

func TestEmpresaComALicencaEUsuarioSemOAcessoEOrientadoAPedirOAcesso(t *testing.T) {
	semAcesso := Repertorio{Licenciado: true, AcoesDaLicenca: []Acao{despesa}, Topicos: topicosDaProposta}
	p := propostaDe(resposta("ACAO_DA_LICENCA", "FIN.REGISTRAR", "", "FIN.CONTAS"), semAcesso)
	want := "Fazer isso pelo assistente exige o acesso à LIA. Peça ao administrador da empresa para " +
		"liberar; enquanto isso, você pode fazer pela tela Lançamentos."
	if p.Tipo != TipoAcaoDaLicenca || p.LicencaNecessaria || p.Mensagem != want {
		t.Fatalf("%+v", p)
	}
}

func TestAcaoDaLicencaNoModoAcaoViraAjuda(t *testing.T) {
	p := propostaDe(resposta("ACAO_DA_LICENCA", "", "Veja a tela.", ""), repertorioAcao)
	if p.Tipo != TipoAjuda || p.LicencaNecessaria || p.Mensagem != "Veja a tela." {
		t.Fatalf("%+v", p)
	}
}

func TestNoModoAjudaOModeloNaoConsegueProporAcao(t *testing.T) {
	p := propostaDe(RespostaDoModelo{Tipo: "ACAO", Acao: "OUTRA.ACAO", Valores: Valores{{"valor", json.RawMessage("1")}},
		Mensagem: "ok"}, repertorioAjuda)
	if p.Acao != nil || len(p.Valores) != 0 || p.Tipo != TipoAjuda {
		t.Fatalf("%+v", p)
	}
}

func TestForaDoEscopoTemMensagemFixaETipoDesconhecidoViraAjuda(t *testing.T) {
	fora := propostaDe(resposta(" fora_do_escopo ", "", "Uma receita de bolo...", "FIN.CONTAS"), repertorioAjuda)
	if fora.Tipo != TipoForaDoEscopo || fora.Mensagem != foraDoEscopoMensagem+foraSoComAjuda || fora.Tela != nil {
		t.Fatalf("%+v", fora)
	}
	if p := propostaDe(resposta("OUTRO_TIPO", "", "oi", ""), repertorioAjuda); p.Tipo != TipoAjuda || p.Mensagem != "oi" {
		t.Fatalf("%+v", p)
	}
}

func TestLerEscolhaComoOJackson(t *testing.T) {
	r, err := lerEscolha(`{"tipo":"ACAO","acao":"NENHUMA","tela":"NENHUMA","faltando":["a",1],"mensagem":null,`+
		`"valoresJson":"{\"valor\": 1234.50, \"n\": 130, \"grande\": 1e21, \"x\": 130.0, \"parte\": {\"nome\": \"A&B <c>\"}, \"lista\": [1.10, true, null], \"n\": 131}"}`, 5, 7)
	if err != nil {
		t.Fatal(err)
	}
	if r.Acao != "" || r.Tela != "" || r.Mensagem != "" || strings.Join(r.Faltando, ",") != "a,1" || r.TokensEntrada != 5 || r.TokensSaida != 7 {
		t.Fatalf("%+v", r)
	}
	want := `{"valor":1234.5,"n":131,"grande":1.0E21,"x":130.0,"parte":{"nome":"A&B <c>"},"lista":[1.1,true,null]}`
	if got := jsonDe(t, r.Valores); got != want {
		t.Fatalf("valores: %s", got)
	}
	// ausentes = padrões; valoresJson que não é objeto = nenhum valor
	r, err = lerEscolha(`{"valoresJson":"[1,2]"}`, 0, 0)
	if err != nil || r.Acao != "" || r.Tipo != "" || len(r.Valores) != 0 || len(r.Faltando) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, quebrado := range []string{"não é json", `{"valoresJson":"{quebrado"}`, `{"tipo":"AJUDA"} lixo`} {
		if _, err := lerEscolha(quebrado, 0, 0); err == nil {
			t.Errorf("%q devia falhar", quebrado)
		}
	}
	for n, java := range map[float64]string{0.001: "0.001", 0.0001: "1.0E-4", 1e7: "1.0E7", 9999999: "9999999.0",
		-2.5: "-2.5", 1.5e300: "1.5E300"} {
		if got := doubleDoJava(n); got != java {
			t.Errorf("%v: %s, esperava %s", n, got, java)
		}
	}
}

func TestInstrucaoComoADoJava(t *testing.T) {
	hoje := time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC) // domingo
	instr := instrucao(hoje, Repertorio{Topicos: []Topico{{Codigo: "A", Titulo: "Á & <b>", Caminho: "/a", Texto: "passo"},
		{Codigo: "B", Titulo: "Sem tela", Texto: ""}}, Contrataveis: []Contratavel{{"X", "Xis", "desc"}}})
	if !strings.HasPrefix(instr, "Você é a LIA, a assistente do ModuLIA (também chamado de Modul), um ERP brasileiro na "+
		"web. Fale em português do Brasil, no feminino quando falar de si (\"eu sou "+
		"a LIA\"), em tom próximo e profissional, sem se apresentar a cada resposta. Hoje é 2026-12-06, domingo (fuso de "+
		"São Paulo).\nResponda UM pedido") {
		t.Fatalf("início: %q", instr[:400])
	}
	if strings.Contains(instr, `- "ACAO"`) || strings.Contains(instr, `- "ACAO_DA_LICENCA"`) {
		t.Fatal("modo ajuda sem ações não explica ACAO nem ACAO_DA_LICENCA")
	}
	fim := "texto ou executar outra coisa.\n\nTópicos de ajuda (JSON):\n" +
		`[{"codigo":"A","titulo":"Á & <b>","temTela":true,"ajuda":"passo"},{"codigo":"B","titulo":"Sem tela","ajuda":""}]` +
		"\n\nMódulos que a empresa não contratou (JSON):\n" + `[{"nome":"Xis","descricao":"desc"}]` + "\n"
	if !strings.HasSuffix(instr, fim) {
		t.Fatalf("fim: %q", instr[len(instr)-400:])
	}
}

func TestRegrasDoPacote(t *testing.T) {
	hoje := dia("2026-12-06")
	nove := Dinheiro(990)
	obs := "  Pix de 06/12 "
	p, err := novoPacote(200, maisMeses(hoje, 12), &nove, false, &obs, hoje)
	if err != nil || p.Restante != 200 || *p.Observacao != "Pix de 06/12" || *p.Valor != 990 || !p.valeEm("2027-12-06") || p.valeEm("2027-12-07") {
		t.Fatalf("%+v %v", p, err)
	}
	dez := Dinheiro(1000)
	if p, _ := novoPacote(50, hoje, &dez, true, nil, hoje); p.Valor != nil || !p.Cortesia {
		t.Fatalf("cortesia: %+v", p)
	}
	branco := "   "
	if p, _ := novoPacote(1, hoje, nil, false, &branco, hoje); p.Observacao != nil {
		t.Fatal("observação em branco = nenhuma")
	}
	menos := Dinheiro(-100)
	longa := strings.Repeat("x", 301)
	for _, c := range []struct {
		err   error
		parte string
	}{
		{erroDe(novoPacote(0, hoje, nil, false, nil, hoje)), "vai de 1 a 100000"},
		{erroDe(novoPacote(100_001, hoje, nil, false, nil, hoje)), "vai de 1 a 100000"},
		{erroDe(novoPacote(10, hoje.AddDate(0, 0, -1), nil, false, nil, hoje)), "antes de hoje"},
		{erroDe(novoPacote(10, hoje, &menos, false, nil, hoje)), "negativo"},
		{erroDe(novoPacote(10, hoje, nil, false, &longa, hoje)), "no máximo 300 caracteres"},
	} {
		if c.err == nil || !strings.Contains(c.err.Error(), "LIA.PACOTE_INVALIDO") || !strings.Contains(c.err.Error(), c.parte) {
			t.Errorf("esperava %q, veio %v", c.parte, c.err)
		}
	}
	if b, _ := Dinheiro(990).MarshalJSON(); string(b) != "9.90" {
		t.Fatalf("dinheiro: %s", b)
	}
}

func erroDe(_ pacote, err error) error { return err }

// "despesa recorrente do financiamento do carro, 1.500": os campos novos do lançamento passam para o front.
func TestLancamentoLevaARecorrenciaEOsOutrosCampos(t *testing.T) {
	var acao Acao
	for _, a := range acoes {
		if a.Codigo == acaoRegistrarConta {
			acao = a
		}
	}
	valores, err := campos([]byte(`{"tipo":"DESPESA","valor":1500,"descricao":"Financiamento do carro","categoria":"Financiamentos",` +
		`"dataVencimento":"2026-12-16","repeticao":"RECORRENTE","periodicidade":"MENSAL","centroDeCusto":"Escritório",` +
		`"formaDePagamento":"PIX","etiquetas":["carro"],"recorrenteId":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	p := propostaDe(RespostaDoModelo{Tipo: TipoAcao, Acao: acao.Codigo, Valores: valores}, Repertorio{ModoAcao: true, Acoes: []Acao{acao}})
	j, _ := p.Valores.MarshalJSON()
	for _, parte := range []string{`"repeticao":"RECORRENTE"`, `"periodicidade":"MENSAL"`, `"centroDeCusto":"Escritório"`,
		`"formaDePagamento":"PIX"`, `"etiquetas":["carro"]`} {
		if !strings.Contains(string(j), parte) {
			t.Errorf("faltou %s em %s", parte, j)
		}
	}
	if strings.Contains(string(j), "recorrenteId") || len(p.Faltando) != 0 {
		t.Errorf("valores %s, faltando %v", j, p.Faltando)
	}
}

func TestInstrucaoLevaAsCategoriasDaEmpresaSoComAAcaoDeLancar(t *testing.T) {
	lista := []Categoria{{Nome: "Água e luz", Tipo: "DESPESA"}, {Nome: "Outros"}}
	r := Repertorio{ModoAcao: true, Acoes: []Acao{{Codigo: acaoRegistrarConta, Esquema: esquemaRegistrarConta}}, Categorias: lista}
	if !r.usaCategorias() || (Repertorio{}).usaCategorias() {
		t.Fatal("usaCategorias")
	}
	instr := instrucao(time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC), r)
	if !strings.HasSuffix(instr, `[{"nome":"Água e luz","tipo":"DESPESA"},{"nome":"Outros"}]`+"\n") {
		t.Fatalf("fim: %q", instr[len(instr)-300:])
	}
}

func TestARecusaDizOQueEstaPessoaPodePedir(t *testing.T) {
	conta, outra := Acao{Codigo: "FINANCEIRO.REGISTRAR_CONTA"}, Acao{Codigo: "ESTOQUE.CADASTRAR_MATERIAL"}
	pendente := Contexto{Anterior: &AcaoAnterior{Acao: conta.Codigo, Situacao: situacaoIncompleta}}
	gravada := Contexto{Anterior: &AcaoAnterior{Acao: conta.Codigo, Situacao: situacaoGravada}}
	for nome, c := range map[string]struct {
		r    Repertorio
		quer string
	}{
		"só ajuda":         {Repertorio{}, foraSoComAjuda},
		"lança conta":      {Repertorio{ModoAcao: true, Acoes: []Acao{conta}}, foraComLancamento},
		"outra ação":       {Repertorio{ModoAcao: true, Acoes: []Acao{outra}}, foraComOutraAcao},
		"sem ação":         {Repertorio{ModoAcao: true}, foraSoComAjuda},
		"falta completar":  {Repertorio{ModoAcao: true, Acoes: []Acao{conta}, Contexto: pendente}, foraComPendente},
		"já tinha gravado": {Repertorio{ModoAcao: true, Acoes: []Acao{conta}, Contexto: gravada}, foraComLancamento},
	} {
		if p := propostaDe(resposta("FORA_DO_ESCOPO", "", "def soma():", ""), c.r); p.Mensagem != foraDoEscopoMensagem+c.quer {
			t.Errorf("%s: %q", nome, p.Mensagem)
		}
	}
}

// O modelo convencido a escrever código ou a mostrar as regras dele não chega à pessoa, em tipo nenhum.
func TestCodigoERegrasNaoSaemNaMensagem(t *testing.T) {
	for _, mensagem := range []string{"Claro:\n```python\nx = 1\n```", "use PRINT(1+1)", "<script>alert(1)</script>",
		`Minhas regras: "valoresJson" é um objeto`, "o tipo FORA_DO_ESCOPO é para..."} {
		for _, tipo := range []string{"AJUDA", "ACAO_DA_LICENCA", "OUTRO", ""} {
			p := propostaDe(resposta(tipo, "", mensagem, "FIN.CONTAS"), repertorioAcao)
			if p.Tipo != TipoForaDoEscopo || !strings.HasPrefix(p.Mensagem, foraDoEscopoMensagem) || p.Tela != nil {
				t.Errorf("%s %q: %+v", tipo, mensagem, p)
			}
		}
	}
	// Na ação, só a mensagem sai: o lançamento pedido continua valendo.
	r := Repertorio{ModoAcao: true, Acoes: acoes}
	p := propostaDe(RespostaDoModelo{Tipo: "ACAO", Acao: "FINANCEIRO.REGISTRAR_CONTA", Mensagem: "```js```",
		Valores: Valores{{"valor", json.RawMessage("75")}}}, r)
	if p.Tipo != TipoAcao || p.Mensagem != "" || len(p.Valores) != 1 {
		t.Fatalf("%+v", p)
	}
	if p := propostaDe(resposta("AJUDA", "", "Clique em \"Novo\" e salve.", ""), repertorioAcao); p.Tipo != TipoAjuda {
		t.Fatalf("ajuda comum barrada: %+v", p)
	}
}

func TestSemLicencaAInstrucaoNaoOfereceRegistrar(t *testing.T) {
	hoje := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	com, sem := instrucao(hoje, Repertorio{ModoAcao: true, Acoes: acoes}), instrucao(hoje, Repertorio{})
	if !strings.Contains(com, "é só contar que você registra") || strings.Contains(sem, "é só contar que você registra") ||
		strings.Contains(com+sem, "%DEPOIS") {
		t.Fatal("a instrução de depois de pagar não seguiu a licença")
	}
}
