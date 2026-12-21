package plataforma

import (
	"embed"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/email"
)

// Os modelos dos e-mails são os do Java, copiados dos text blocks (EmailBoasVindas, EmailRedefinicaoSenha,
// EmailAdministradorCriado, EmailsDoConvite), com os mesmos %s e %%.
//
//go:embed emails/*.html
var modelos embed.FS

func modelo(nome string) string {
	b, err := modelos.ReadFile("emails/" + nome + ".html")
	if err != nil {
		panic(err)
	}
	return string(b)
}

var (
	modeloBoasVindas       = modelo("boas-vindas")
	modeloBoasVindasGestor = modelo("boas-vindas-gestor")
	modeloBoasVindasTeste  = modelo("boas-vindas-teste-gratis")
	modeloRedefinicao      = modelo("redefinicao-senha")
	modeloAdministrador    = modelo("administrador-criado")
	modeloBotao            = modelo("convite-botao")
	modeloLayout           = modelo("layout")
)

func esc(s string) string { return email.Escapar(s) }

// emailNaFila põe o e-mail na fila, para entrar na transação da gravação.
func (m *Modulo) emailNaFila(para, assunto, html string) (types.TransactWriteItem, error) {
	return email.NaTransacao(m.fila, email.Mensagem{Para: para, Assunto: assunto, CorpoHTML: html})
}

// Cadastro antigo (adm@domínio + senha provisória).
func emailBoasVindas(login, senha, urlApp string) (string, string) {
	return "Bem-vindo ao ModuLIA — suas credenciais de acesso", fmt.Sprintf(modeloBoasVindas, login, senha, urlApp)
}

// Cadastro novo: o gestor com o próprio e-mail, sem senha no e-mail.
func emailBoasVindasDoGestor(nome, login string, viaGoogle bool, urlApp string) (string, string) {
	comoEntrar := "Para entrar, use o e-mail <strong>" + esc(login) + "</strong> e a senha que voc&ecirc; " +
		"escolheu no cadastro."
	if viaGoogle {
		comoEntrar = "Para entrar, use o bot&atilde;o <strong>Entrar com o Google</strong> com a conta <strong>" +
			esc(login) + "</strong>."
	}
	return "Bem-vindo ao ModuLIA — sua empresa foi criada",
		fmt.Sprintf(modeloBoasVindasGestor, esc(nome), comoEntrar, esc(urlApp))
}

// Cadastro do teste grátis: o gestor com o próprio e-mail e a senha provisória, que só vai neste e-mail.
func emailBoasVindasDoTesteGratis(nome, login, senha string, dias int, urlApp string) (string, string) {
	return "Bem-vindo ao ModuLIA — seu acesso ao teste grátis",
		fmt.Sprintf(modeloBoasVindasTeste, esc(nome), esc(login), esc(senha), dias, esc(urlApp+"/login"))
}

func emailRedefinicao(link string) (string, string) {
	return "ModuLIA — redefinição de senha", fmt.Sprintf(modeloRedefinicao, link)
}

func emailAdministradorCriado(empresa, login, senha, urlApp string) (string, string) {
	e := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace
	return "ModuLIA — seu acesso de administrador", fmt.Sprintf(modeloAdministrador, e(empresa), e(login), e(senha), e(urlApp))
}

// emailUsuarioAdicionado: o gestor criou o acesso; a senha provisória só vai neste e-mail e é trocada no 1º acesso.
func emailUsuarioAdicionado(nome, quemAdicionou, empresa, login, senha, linkLogin string) (string, string) {
	quem := "O gestor"
	if strings.TrimSpace(quemAdicionou) != "" {
		quem = "<strong>" + esc(quemAdicionou) + "</strong>"
	}
	credenciais := "Para entrar, use o e-mail <strong>" + esc(login) + "</strong> e a senha tempor&aacute;ria " +
		"<strong style=\"font-family:'Courier New',monospace;\">" + esc(senha) + "</strong>. No primeiro acesso voc&ecirc; " +
		"escolhe a sua pr&oacute;pria senha (a tempor&aacute;ria deixa de valer)."
	return "ModuLIA — seu acesso à " + umaLinha(empresa), layoutDoEmail("Voc&ecirc; foi adicionado &#128075;",
		"Ol&aacute;, "+esc(nome)+"! "+quem+" criou o seu acesso &agrave; <strong>"+esc(empresa)+"</strong> no ModuLIA.",
		credenciais, "Entrar no ModuLIA", linkLogin,
		"Voc&ecirc; recebeu este e-mail porque algu&eacute;m da empresa cadastrou este endere&ccedil;o no ModuLIA. "+
			"N&atilde;o conhece a empresa? Ignore este e-mail.")
}

func emailConfirmacao(nome, endereco, link string, dias int) (string, string) {
	return "ModuLIA — confirme o seu e-mail", layoutDoEmail("Confirme o seu e-mail &#9989;",
		"Ol&aacute;, "+esc(nome)+"! Falta s&oacute; confirmar que <strong>"+esc(endereco)+
			"</strong> &eacute; mesmo o seu e-mail.",
		"O link vale por "+strconv.Itoa(dias)+" dias e pode ser usado uma vez. Depois de confirmar, voc&ecirc; "+
			"pode redefinir a sua senha por este e-mail se esquec&ecirc;-la.",
		"Confirmar meu e-mail", link,
		"N&atilde;o criou uma conta no ModuLIA? N&atilde;o clique no bot&atilde;o: ignore este e-mail.")
}

func emailPedidoDeAcesso(nome, endereco, empresa, linkUsuarios string) (string, string) {
	return "ModuLIA — pedido de acesso à " + umaLinha(empresa), layoutDoEmail("Pedido de acesso &#128075;",
		"<strong>"+esc(nome)+"</strong> ("+esc(endereco)+") pediu acesso &agrave; <strong>"+esc(empresa)+
			"</strong> pelo link de convite.",
		"Aprove ou recuse em <strong>Configura&ccedil;&otilde;es &rarr; Usu&aacute;rios</strong>. Ao aprovar, "+
			"a pessoa recebe um e-mail para entrar.",
		"Ver pedidos de acesso", linkUsuarios,
		"Voc&ecirc; recebeu este e-mail por ser gestor de usu&aacute;rios desta empresa no ModuLIA.")
}

// emailAprovado: com linkDefinirSenha (pedido sem Google), o botão leva a definir a senha; senão, a entrar.
func emailAprovado(nome, endereco, empresa, linkLogin, linkDefinirSenha string, dias int) (string, string) {
	comoEntrar := "Entre com o <strong>Google</strong>, usando a conta <strong>" + esc(endereco) + "</strong>."
	botao, link := "Entrar no ModuLIA", linkLogin
	if linkDefinirSenha != "" {
		comoEntrar = "Para entrar, defina a sua senha pelo bot&atilde;o abaixo (o link vale por " + strconv.Itoa(dias) +
			" dias e pode ser usado uma vez; depois disso, use &ldquo;Esqueci a senha&rdquo; na tela de " +
			"login). O seu login &eacute; <strong>" + esc(endereco) + "</strong>."
		botao, link = "Definir minha senha", linkDefinirSenha
	}
	return "ModuLIA — seu acesso à " + umaLinha(empresa) + " foi aprovado", layoutDoEmail("Acesso aprovado &#127881;",
		"Ol&aacute;, "+esc(nome)+"! O gestor da <strong>"+esc(empresa)+"</strong> aprovou o seu acesso ao ModuLIA.",
		comoEntrar, botao, link,
		"Voc&ecirc; recebeu este e-mail porque pediu acesso a esta empresa no ModuLIA.")
}

func emailRecusado(nome, empresa string) (string, string) {
	return "ModuLIA — pedido de acesso à " + umaLinha(empresa), layoutDoEmail("Pedido de acesso",
		"Ol&aacute;, "+esc(nome)+". O seu pedido de acesso &agrave; <strong>"+esc(empresa)+
			"</strong> no ModuLIA n&atilde;o foi aprovado.",
		"Se acha que foi um engano, fale com o gestor da empresa.", "", "",
		"Voc&ecirc; recebeu este e-mail porque pediu acesso a esta empresa no ModuLIA.")
}

func layoutDoEmail(titulo, paragrafo, detalhe, botao, link, rodape string) string {
	cta := ""
	if botao != "" {
		cta = fmt.Sprintf(modeloBotao, esc(link), botao)
	}
	return fmt.Sprintf(modeloLayout, titulo, paragrafo, detalhe, cta, rodape)
}

var quebras = regexp.MustCompile(`[\r\n\t]+`)

func umaLinha(s string) string { return strings.TrimSpace(quebras.ReplaceAllString(s, " ")) }
