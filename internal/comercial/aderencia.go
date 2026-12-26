package comercial

import "slices"

// Aderência: quanto a empresa parece com o cliente do ModuLIA (construtora pequena, que toca obra e atende o celular),
// de 0 a 100, só com o que a Receita publica. É uma ordem de abordagem, não uma previsão: serve para o dono começar
// pelas que fazem mais sentido. É calculada na leitura (nada fica gravado): mudar os pesos aqui vale para o funil todo.
//
//	ramo     até 35   construtora e administração de obras valem mais; fora do ramo, a empresa é sempre FRIA
//	porte    até 25   pequeno porte > microempresa > demais (médias, grandes e quem não informou); MEI é sempre FRIA
//	contato  até 20   celular (dá para chamar no WhatsApp) > fixo; sem telefone, no máximo MORNA
//	tempo    até 15   de 1 a 10 anos é a faixa de quem já tem obra e ainda não tem sistema
//	capital  até 5    de R$ 20 mil a R$ 2 milhões
const (
	NivelQuente = "QUENTE"
	NivelMorna  = "MORNA"
	NivelFria   = "FRIA"

	pontosParaQuente = 75
	pontosParaMorna  = 50
)

type aderencia struct {
	Pontos  int      `json:"pontos"`
	Nivel   string   `json:"nivel"`
	Motivos []string `json:"motivos"`
}

// pontosDoRamo por CNAE; o que falta aqui e é da construção (divisões 41 a 43) vale pontosDaConstrucao.
var pontosDoRamo = map[string]int{
	"4120400": 35, // construção de edifícios
	"4399101": 35, // administração de obras
	"4110700": 28, // incorporação
	"4399103": 25, // obras de alvenaria
	"7112000": 20, // serviços de engenharia
	"7111100": 15, // arquitetura
}

const pontosDaConstrucao = 15

func pontosDoCnae(cnae string) int {
	if p, ok := pontosDoRamo[cnae]; ok {
		return p
	}
	if len(cnae) == 7 && slices.Contains([]string{"41", "42", "43"}, cnae[:2]) {
		return pontosDaConstrucao
	}
	return 0
}

func calcularAderencia(e Empresa, hoje Data) aderencia {
	a := aderencia{Motivos: []string{}}
	somar := func(pontos int, motivo string) {
		a.Pontos += pontos
		a.Motivos = append(a.Motivos, motivo)
	}
	ramo := pontosDoCnae(e.CnaeCodigo)
	switch {
	case ramo >= 25:
		somar(ramo, "Toca obra")
	case ramo > 0:
		somar(ramo, "Ramo próximo de obra")
	default:
		somar(0, "Fora do ramo de obras")
	}
	switch {
	case e.MEI:
		somar(0, "MEI: trabalha sozinho")
	case e.Porte == "EMPRESA DE PEQUENO PORTE":
		somar(25, "Pequeno porte")
	case e.Porte == "MICRO EMPRESA":
		somar(20, "Microempresa")
	default:
		somar(10, "Porte médio, grande ou não informado")
	}
	switch {
	case celularDe(e.Telefone) != "":
		somar(20, "Tem celular")
	case e.Telefone != "":
		somar(8, "Só telefone fixo")
	default:
		somar(0, "Sem telefone na Receita")
	}
	if abertura := dataGravada(e.DataAbertura); !abertura.Zero() {
		switch {
		case abertura.Depois(hoje.MenosAnos(1)):
			somar(8, "Aberta há menos de 1 ano")
		case abertura.Antes(hoje.MenosAnos(10)):
			somar(10, "Mais de 10 anos de mercado")
		default:
			somar(15, "De 1 a 10 anos de mercado")
		}
	}
	if e.CapitalSocial >= 20_000 && e.CapitalSocial <= 2_000_000 {
		a.Pontos += 5
	}
	switch {
	case ramo == 0 || e.MEI || a.Pontos < pontosParaMorna:
		a.Nivel = NivelFria
	case a.Pontos >= pontosParaQuente && e.Telefone != "":
		a.Nivel = NivelQuente
	default:
		a.Nivel = NivelMorna
	}
	return a
}

// celularDe devolve o número para o WhatsApp (55 + DDD + 9 dígitos) quando o telefone da Receita é celular; "" se é fixo
// ou não é um número. Muitos ainda estão no formato antigo, de 8 dígitos, sem o 9 na frente.
func celularDe(telefone string) string {
	d := somenteDigitos(telefone)
	switch {
	case len(d) == 11 && d[2] == '9':
		return "55" + d
	case len(d) == 10 && d[2] >= '6':
		return "55" + d[:2] + "9" + d[2:]
	}
	return ""
}
