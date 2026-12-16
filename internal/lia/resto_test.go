package lia

import (
	"strings"
	"testing"
)

const primeiraAcao = `{"tipo":"ACAO","acao":"FINANCEIRO.REGISTRAR_CONTA","valoresJson":"{\"valor\":80}","faltando":[],"mensagem":"ok","tela":"NENHUMA"`

func TestDoisObjetosSoValemSeOPrimeiroTrazOResto(t *testing.T) {
	r, err := lerEscolha(primeiraAcao+`,"resto":"despesa de 120 do mercado"}`+"\n\n"+primeiraAcao+`}`, 1, 2)
	if err != nil || r.Resto != "despesa de 120 do mercado" || len(r.Valores) != 1 {
		t.Fatalf("queria a 1ª ação com o resto, veio %+v %v", r, err)
	}
	for nome, texto := range map[string]string{
		"a 2ª ação se perderia": primeiraAcao + `}` + primeiraAcao + `}`,
		"texto sobrando":        primeiraAcao + `,"resto":"x"} pronto`,
		"null sobrando":         primeiraAcao + `,"resto":"x"} null`,
	} {
		if _, err := lerEscolha(texto, 1, 2); err == nil {
			t.Errorf("%s: devia ser fora do formato", nome)
		}
	}
}

func TestRestoVaiSoComAcaoECortado(t *testing.T) {
	r := repertorioDaBateria()
	m := RespostaDoModelo{Tipo: TipoAcao, Acao: r.Acoes[0].Codigo, Valores: Valores{}, Resto: strings.Repeat("a", 1500)}
	if n := len([]rune(propostaDe(m, r).Resto)); n == 0 || n > tamanhoMaximoDoResto {
		t.Errorf("resto com %d letras", n)
	}
	m.Tipo = TipoAjuda
	if p := propostaDe(m, r); p.Resto != "" {
		t.Errorf("ajuda não tem resto: %q", p.Resto)
	}
}

func TestDesfazerPrecisaDeAcaoAnterior(t *testing.T) {
	r := repertorioDaBateria()
	if p := propostaDe(RespostaDoModelo{Tipo: TipoDesfazer}, r); p.Tipo != TipoAjuda {
		t.Errorf("sem anterior, veio %s", p.Tipo)
	}
	r.Contexto.Anterior = &AcaoAnterior{Acao: r.Acoes[0].Codigo, Situacao: situacaoGravada}
	if p := propostaDe(RespostaDoModelo{Tipo: TipoDesfazer}, r); p.Tipo != TipoDesfazer || p.Acao != nil || p.Mensagem == "" {
		t.Errorf("com anterior, veio %+v", p)
	}
}
