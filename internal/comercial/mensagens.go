package comercial

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Mensagens prontas da abordagem (GET e PUT /mensagens): um item só, SK = MENSAGENS, com a lista inteira. Enquanto
// ninguém salvou, valem as mensagensPadrao. O front troca {empresa}, {cidade} e {meuNome} na hora de abrir o WhatsApp.
const (
	skMensagens        = "MENSAGENS"
	maximoDeMensagens  = 12
	tamanhoDoNome      = 60
	tamanhoDaMensagem  = 1000
	linkDaAbordagem    = "https://modul.ia.br/?utm_source=whatsapp&utm_medium=organico&utm_campaign=abordagem"
	prefixoDoIDPadrao  = "padrao-"
	mensagemSemNome    = "Dê um nome para cada mensagem."
	mensagemSemTexto   = "Escreva o texto de cada mensagem."
	mensagemDemais     = "São no máximo 12 mensagens prontas."
	mensagemNomeLongo  = "O nome da mensagem deve ter no máximo 60 caracteres."
	mensagemTextoLongo = "Cada mensagem deve ter no máximo 1000 caracteres."
)

type mensagem struct {
	ID    string `dynamodbav:"id" json:"id"`
	Nome  string `dynamodbav:"nome" json:"nome"`
	Texto string `dynamodbav:"texto" json:"texto"`
}

type mensagens struct {
	Mensagens []mensagem `dynamodbav:"mensagens" json:"mensagens"`
	Versao    int64      `dynamodbav:"versao" json:"versao"`
}

func mensagensPadrao() []mensagem {
	return []mensagem{
		{ID: prefixoDoIDPadrao + "primeiro-contato", Nome: "Primeiro contato",
			Texto: "Oi, tudo bem? Aqui é {meuNome}, do ModuLIA. Vi que a {empresa} trabalha com obras em {cidade}.\n\n" +
				"Posso te fazer uma pergunta rápida? Hoje vocês controlam o gasto de cada obra em planilha, no caderno ou em algum sistema?"},
		{ID: prefixoDoIDPadrao + "retomar", Nome: "Retomar a conversa",
			Texto: "Oi! Sei que a correria de obra é grande, então vou ser breve. O ModuLIA mostra quanto cada obra está " +
				"custando e se vai dar lucro, e dá para lançar os gastos por mensagem.\n\nFaz sentido te mostrar em 10 minutos? Se não for a hora, me avisa que eu não incomodo mais."},
		{ID: prefixoDoIDPadrao + "convite", Nome: "Convite para o teste",
			Texto: "Combinado! O teste é grátis por 30 dias e não pede cartão: " + linkDaAbordagem +
				"\n\nSe quiser, eu te ajudo a cadastrar a primeira obra. É só me chamar aqui."},
		{ID: prefixoDoIDPadrao + "depois-do-cadastro", Nome: "Depois do cadastro",
			Texto: "Oi! Vi que a {empresa} criou a conta no ModuLIA. Conseguiu entrar? A senha provisória foi por e-mail " +
				"(vale olhar o spam).\n\nQualquer dúvida, me chama aqui que eu te ajudo a começar."},
	}
}

func (m *Modulo) lerMensagens(w http.ResponseWriter, r *http.Request) error {
	var atual mensagens
	ok, err := m.obter(r.Context(), empresa(r), skMensagens, &atual)
	if err != nil {
		return err
	}
	if !ok {
		atual = mensagens{Mensagens: mensagensPadrao()}
	}
	return web.JSON(w, http.StatusOK, atual)
}

type corpoDasMensagens struct {
	Mensagens []mensagem `json:"mensagens"`
	Versao    *int64     `json:"versao"`
}

// gravarMensagens troca a lista inteira, com o controle otimista pela versão lida. Lista vazia volta às padrão.
func (m *Modulo) gravarMensagens(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDasMensagens
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	if len(corpo.Mensagens) > maximoDeMensagens {
		return dadosInvalidos(mensagemDemais)
	}
	ctx, e := r.Context(), empresa(r)
	var antes mensagens
	existia, err := m.obter(ctx, e, skMensagens, &antes)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, antes.Versao); err != nil {
		return err
	}
	novas := mensagens{Mensagens: make([]mensagem, 0, len(corpo.Mensagens)), Versao: antes.Versao + 1}
	for _, x := range corpo.Mensagens {
		x.ID, x.Nome, x.Texto = strings.TrimSpace(x.ID), strings.TrimSpace(x.Nome), strings.TrimSpace(x.Texto)
		switch {
		case x.Nome == "":
			return dadosInvalidos(mensagemSemNome)
		case x.Texto == "":
			return dadosInvalidos(mensagemSemTexto)
		case tamanho(x.Nome) > tamanhoDoNome:
			return dadosInvalidos(mensagemNomeLongo)
		case tamanho(x.Texto) > tamanhoDaMensagem:
			return dadosInvalidos(mensagemTextoLongo)
		}
		if x.ID == "" || tamanho(x.ID) > tamanhoDoNome {
			x.ID = uuid.NewString()
		}
		novas.Mensagens = append(novas.Mensagens, x)
	}
	if len(novas.Mensagens) == 0 {
		novas.Mensagens = mensagensPadrao()
	}
	item, err := m.item(e, skMensagens, novas)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	if existia {
		cond, valores := versaoIgual(antes.Versao)
		t.gravar(item, cond, valores)
	} else {
		t.gravar(item, naoExiste, nil)
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	return web.JSON(w, http.StatusOK, novas)
}
