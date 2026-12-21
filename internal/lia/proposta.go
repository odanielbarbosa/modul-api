package lia

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf16"
)

// Tipos da resposta da Lia.
const (
	TipoAcao          = "ACAO"
	TipoAjuda         = "AJUDA"
	TipoAcaoDaLicenca = "ACAO_DA_LICENCA"
	TipoForaDoEscopo  = "FORA_DO_ESCOPO"
	// TipoDesfazer: "cancela essa", "esquece": desfaz (GRAVADA) ou larga (INCOMPLETA) a ação anterior; quem faz é o front.
	TipoDesfazer = "DESFAZER"
)

const (
	tamanhoMaximoDaMensagem = 500
	tamanhoMaximoDaAjuda    = 1200
	foraDoEscopoMensagem    = "Com isso eu não consigo ajudar: eu cuido só do ModuLIA. "
	foraSoComAjuda          = "Pergunte como usar o sistema. Exemplo: \"como cadastro um usuário?\""
	foraComLancamento       = "Posso lançar uma despesa ou explicar uma tela. Exemplo: \"despesa de 75 reais da padaria\""
	foraComOutraAcao        = "Posso fazer tarefas do sistema ou explicar uma tela. Exemplo: \"como cadastro um usuário?\""
	foraComPendente         = "Se quiser, continue o que estava fazendo: é só me dizer o que falta."
	desfazerMensagem        = "Para cancelar o que acabei de gravar, toque em \"Desfazer\" no comprovante."
	// O resto volta como pedido: o mesmo limite do texto.
	tamanhoMaximoDoResto = 1000
	semResposta          = "Não entendi o pedido. Pergunte como fazer algo no ModuLIA, por exemplo: " +
		"como convidar uma pessoa para a empresa?"
)

// Campo é um valor que o modelo entendeu, já em JSON (a ordem dos campos é a que o modelo mandou, como o
// LinkedHashMap do Java).
type Campo struct {
	Nome  string
	Valor json.RawMessage
}

// Valores são os campos, na ordem; no JSON, um objeto.
type Valores []Campo

// MarshalJSON escreve o objeto na ordem dos campos.
func (v Valores) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, c := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		nome, err := jsonSemEscaparHTML(c.Nome)
		if err != nil {
			return nil, err
		}
		b.Write(nome)
		b.WriteByte(':')
		b.Write(c.Valor)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// RespostaDoModelo é o que o modelo devolveu, antes da limpeza: o tipo (vazio ou desconhecido = deduzido da ação),
// a ação escolhida (ou vazia), os valores, os campos que ele percebeu faltando, a mensagem, a tela (código do tópico,
// ou vazia) e os tokens de entrada e de saída, que o provedor cobra com preços diferentes.
type RespostaDoModelo struct {
	Tipo          string
	Acao          string
	Valores       Valores
	Faltando      []string
	Mensagem      string
	Tela          string
	TokensEntrada int64
	TokensSaida   int64
	// Continua: o pedido completa ou corrige a ação anterior do Contexto (os valores são só os que mudam).
	Continua bool
	// Resto: as outras ações do mesmo pedido, como texto.
	Resto string
}

// Proposta é a resposta ao front (nunca gravada: quem grava é o formulário do módulo, depois da confirmação).
type Proposta struct {
	Tipo              string
	Acao              *Acao
	Valores           Valores
	Faltando          []string
	Mensagem          string
	Tela              *Tela
	LicencaNecessaria bool
	// Continua: completa ou corrige a ação anterior do chat; os Valores já são os dela juntos com os novos.
	Continua bool
	// Resto é o que o pedido ainda traz ("75 da padaria e 120 do mercado" → a do mercado): o front pede em seguida.
	Resto string
}

// propostaDe limpa a resposta do modelo contra o repertório: ação fora das permitidas vira nenhuma; valores só dos
// campos da ação; faltando = o que o modelo apontou (se for campo da ação) + os obrigatórios vazios; tela fora das
// telas permitidas sai; tipo fora dos quatro (ou impossível no modo) é deduzido.
func propostaDe(resposta RespostaDoModelo, r Repertorio) Proposta {
	tipo := strings.ToUpper(strings.TrimSpace(resposta.Tipo))
	tela := r.tela(resposta.Tela)
	if saiuDoLimite(resposta.Mensagem) {
		if tipo != TipoAcao {
			return foraDoEscopo(r)
		}
		resposta.Mensagem = "" // a ação vale: os valores dela são conferidos campo a campo
	}
	switch tipo {
	case TipoForaDoEscopo:
		return foraDoEscopo(r)
	case TipoDesfazer:
		if r.Contexto.Anterior == nil {
			return ajuda("", nil)
		}
		return Proposta{Tipo: TipoDesfazer, Valores: Valores{}, Faltando: []string{}, Mensagem: desfazerMensagem}
	case TipoAjuda:
		return ajuda(resposta.Mensagem, tela)
	case TipoAcaoDaLicenca:
		if r.ModoAcao {
			return ajuda(resposta.Mensagem, tela)
		}
		return daLicenca(r, tela)
	}
	for _, a := range r.Acoes {
		if a.Codigo == resposta.Acao {
			continua := resposta.Continua && r.Contexto.Anterior != nil && r.Contexto.Anterior.Acao == a.Codigo
			if continua {
				resposta.Valores = juntar(a, r.Contexto.Anterior.Valores, resposta.Valores)
			}
			p := comAcao(a, resposta)
			p.Continua = continua
			p.Resto = cortar(resposta.Resto, tamanhoMaximoDoResto)
			return p
		}
	}
	for _, a := range r.AcoesDaLicenca {
		if a.Codigo == resposta.Acao {
			return daLicenca(r, tela)
		}
	}
	return ajuda(resposta.Mensagem, tela)
}

// mensagemDeFora é a recusa do que não é do ModuLIA: texto nosso, nunca do modelo, com o que esta pessoa pode pedir.
func mensagemDeFora(r Repertorio) string {
	switch {
	case r.Contexto.Anterior != nil && r.Contexto.Anterior.Situacao == situacaoIncompleta:
		return foraDoEscopoMensagem + foraComPendente
	case r.ModoAcao && r.acao("FINANCEIRO.REGISTRAR_CONTA") != nil:
		return foraDoEscopoMensagem + foraComLancamento
	case r.ModoAcao && len(r.Acoes) > 0:
		return foraDoEscopoMensagem + foraComOutraAcao
	}
	return foraDoEscopoMensagem + foraSoComAjuda
}

// sinaisDeFora são o que nunca aparece numa ajuda de verdade: bloco ou trecho de código e as palavras da nossa instrução.
var sinaisDeFora = []string{"```", "<script", "<html", "<!doctype", "#include", "console.log(", "print(", "public static",
	"valoresjson", "acaoanterior", "fora_do_escopo", "acao_da_licenca"}

// saiuDoLimite é a trava que não depende do modelo: se ele foi convencido a escrever código ou a mostrar as regras dele,
// a resposta não chega à pessoa.
func saiuDoLimite(mensagem string) bool {
	m := strings.ToLower(mensagem)
	return slices.ContainsFunc(sinaisDeFora, func(s string) bool { return strings.Contains(m, s) })
}

func foraDoEscopo(r Repertorio) Proposta {
	return Proposta{Tipo: TipoForaDoEscopo, Valores: Valores{}, Faltando: []string{}, Mensagem: mensagemDeFora(r)}
}

func comAcao(a Acao, resposta RespostaDoModelo) Proposta {
	campos := a.campos()
	valores := Valores{}
	tem := map[string]bool{}
	for _, c := range resposta.Valores {
		if campos[c.Nome] && preenchido(c.Valor) {
			if tem[c.Nome] { // chave repetida no JSON: vale a última, na posição da primeira (LinkedHashMap)
				for i := range valores {
					if valores[i].Nome == c.Nome {
						valores[i].Valor = c.Valor
					}
				}
				continue
			}
			valores = append(valores, c)
			tem[c.Nome] = true
		}
	}
	faltando := []string{}
	visto := map[string]bool{}
	juntar := func(c string) {
		if !tem[c] && !visto[c] {
			visto[c] = true
			faltando = append(faltando, c)
		}
	}
	for _, c := range resposta.Faltando {
		if campos[c] {
			juntar(c)
		}
	}
	for _, c := range a.obrigatorios() {
		juntar(c)
	}
	acao := a
	return Proposta{Tipo: TipoAcao, Acao: &acao, Valores: valores, Faltando: faltando,
		Mensagem: cortar(resposta.Mensagem, tamanhoMaximoDaMensagem)}
}

func ajuda(mensagem string, tela *Tela) Proposta {
	texto := mensagem
	if strings.TrimSpace(texto) == "" {
		texto = semResposta
	}
	return Proposta{Tipo: TipoAjuda, Valores: Valores{}, Faltando: []string{}, Mensagem: cortar(texto, tamanhoMaximoDaAjuda),
		Tela: tela}
}

// daLicenca: pedido de ação no modo ajuda; a mensagem é nossa, não do modelo. Empresa sem a licença → contratar;
// com a licença e usuário sem LIA_VISUALIZAR → pedir o acesso ao administrador.
func daLicenca(r Repertorio, tela *Tela) Proposta {
	onde := "pela tela do módulo, no menu."
	if tela != nil {
		onde = "pela tela " + tela.Rotulo + "."
	}
	mensagem := "Fazer isso pelo assistente faz parte da licença da LIA. Peça ao gestor da empresa " +
		"para contratar; enquanto isso, você pode fazer " + onde
	if r.Licenciado {
		mensagem = "Fazer isso pelo assistente exige o acesso à LIA. Peça ao administrador da empresa " +
			"para liberar; enquanto isso, você pode fazer " + onde
	}
	return Proposta{Tipo: TipoAcaoDaLicenca, Valores: Valores{}, Faltando: []string{}, Mensagem: mensagem, Tela: tela,
		LicencaNecessaria: !r.Licenciado}
}

// preenchido: nem nulo, nem texto em branco, nem objeto vazio.
func preenchido(v json.RawMessage) bool {
	t := bytes.TrimSpace(v)
	switch {
	case len(t) == 0 || string(t) == "null":
		return false
	case t[0] == '"':
		var s string
		return json.Unmarshal(t, &s) == nil && strings.TrimSpace(s) != ""
	case t[0] == '{':
		return string(bytes.Join(bytes.Fields(t), nil)) != "{}"
	}
	return true
}

// cortar tira os espaços das pontas e corta em maximo unidades UTF-16 (o length/substring do Java).
func cortar(texto string, maximo int) string {
	t := strings.TrimSpace(texto)
	u := utf16.Encode([]rune(t))
	if len(u) <= maximo {
		return t
	}
	return string(utf16.Decode(u[:maximo]))
}

// tamanhoJava é o length() do Java (unidades UTF-16).
func tamanhoJava(s string) int { return len(utf16.Encode([]rune(s))) }

// jsonSemEscaparHTML é o writeValueAsString do Jackson: compacto, sem trocar <, > e & por <...
func jsonSemEscaparHTML(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(b.Bytes(), "\n"), nil
}
