// Package email envia os e-mails transacionais (cadastro, senha, convite...) pela fila: quem quer mandar um e-mail
// põe a mensagem na fila, de preferência na mesma transação da gravação de negócio (NaTransacao), e o tratador
// registrado no main (Registrar) entrega pelo SMTP, com as novas tentativas da fila se o servidor falhar. É o
// EmailSolicitado + a outbox do Java.
//
// O provedor é o mesmo do Java: SMTP com STARTTLS (Gmail na porta 587 em produção), configurado pelas mesmas
// variáveis (SPRING_MAIL_HOST, SPRING_MAIL_PORT, SPRING_MAIL_USERNAME, SPRING_MAIL_PASSWORD, MODUL_EMAIL_REMETENTE).
// Sem servidor, o e-mail só vai para o log (assunto, destinatário mascarado e os links), como o modo LOG do Java.
package email

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime"
	"net"
	"net/smtp"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

// Tipo da mensagem na fila.
const Tipo = "EMAIL"

// Mensagem é um e-mail a enviar (corpo em HTML), com anexos opcionais (pequenos: vão dentro da mensagem da fila).
type Mensagem struct {
	Para      string  `json:"para"`
	Assunto   string  `json:"assunto"`
	CorpoHTML string  `json:"corpoHtml"`
	Anexos    []Anexo `json:"anexos,omitempty"`
}

// Anexo de um e-mail (ex.: um CSV de relatório). O conteúdo vai em base64 no JSON da fila.
type Anexo struct {
	Nome     string `json:"nome"`
	Tipo     string `json:"tipo"`
	Conteudo []byte `json:"conteudo"`
}

// Enviador entrega um e-mail.
type Enviador interface {
	Enviar(ctx context.Context, m Mensagem) error
}

// Config do SMTP.
type Config struct {
	Host      string
	Porta     int
	Usuario   string
	Senha     string
	Remetente string
	// Tempo máximo para conectar, ler e escrever (o Java usa 5 s).
	Tempo time.Duration
}

// Novo devolve o enviador: SMTP com host, senão o modo log.
func Novo(cfg Config, r relogio.Relogio) Enviador {
	if strings.TrimSpace(cfg.Host) == "" {
		return Log{}
	}
	if cfg.Porta == 0 {
		cfg.Porta = 587
	}
	if cfg.Tempo == 0 {
		cfg.Tempo = 5 * time.Second
	}
	return &SMTP{cfg: cfg, relogio: r}
}

// NaTransacao devolve o e-mail como item de transação da fila: sai só se a gravação de negócio der certo.
func NaTransacao(f *fila.Fila, m Mensagem) (types.TransactWriteItem, error) {
	return f.ItemDaTransacao(Tipo, m)
}

// Registrar liga o tratador dos e-mails na fila. Falha no envio volta para a fila e é tentada de novo.
func Registrar(f *fila.Fila, e Enviador) {
	f.Tratar(Tipo, func(ctx context.Context, msg fila.Mensagem) error {
		var m Mensagem
		if err := json.Unmarshal(msg.Dados, &m); err != nil {
			return err
		}
		if err := e.Enviar(ctx, m); err != nil {
			return fmt.Errorf("e-mail %q para %s: %s", m.Assunto, Mascarar(m.Para), Mascarar(err.Error()))
		}
		return nil
	})
}

// Log é o enviador sem servidor (dev): nunca imprime o corpo (pode ter senha provisória), só os links.
type Log struct{}

var link = regexp.MustCompile(`href="([^"]+)"`)

// Enviar registra o e-mail no log.
func (Log) Enviar(ctx context.Context, m Mensagem) error {
	var links []string
	for _, achado := range link.FindAllStringSubmatch(m.CorpoHTML, -1) {
		links = append(links, achado[1])
	}
	slog.InfoContext(ctx, "e-mail em modo LOG (defina SPRING_MAIL_HOST para envio real)",
		"para", Mascarar(m.Para), "assunto", m.Assunto, "links", links)
	return nil
}

// SMTP envia pelo servidor configurado, com STARTTLS quando o servidor oferece (TLS direto na porta 465).
type SMTP struct {
	cfg     Config
	relogio relogio.Relogio
}

// Enviar entrega o e-mail.
func (s *SMTP) Enviar(ctx context.Context, m Mensagem) error {
	endereco := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Porta))
	dialer := &net.Dialer{Timeout: s.cfg.Tempo}
	var conexao net.Conn
	var err error
	if s.cfg.Porta == 465 {
		seguro := &tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}}
		conexao, err = seguro.DialContext(ctx, "tcp", endereco)
	} else {
		conexao, err = dialer.DialContext(ctx, "tcp", endereco)
	}
	if err != nil {
		return err
	}
	_ = conexao.SetDeadline(s.relogio.Agora().Add(4 * s.cfg.Tempo))
	c, err := smtp.NewClient(conexao, s.cfg.Host)
	if err != nil {
		_ = conexao.Close()
		return err
	}
	defer func() { _ = c.Close() }()
	if ok, _ := c.Extension("STARTTLS"); ok && s.cfg.Porta != 465 {
		if err := c.StartTLS(&tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if s.cfg.Usuario != "" {
		if err := c.Auth(smtp.PlainAuth("", s.cfg.Usuario, s.cfg.Senha, s.cfg.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(enderecoDe(s.cfg.Remetente)); err != nil {
		return err
	}
	if err := c.Rcpt(m.Para); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(Montar(s.cfg.Remetente, m, s.relogio.Agora())); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// enderecoDe tira o nome de "Modul <no-reply@modul.com.br>".
func enderecoDe(remetente string) string {
	if i, j := strings.LastIndex(remetente, "<"), strings.LastIndex(remetente, ">"); i >= 0 && j > i {
		return remetente[i+1 : j]
	}
	return strings.TrimSpace(remetente)
}

// Montar gera a mensagem MIME (HTML em UTF-8, base64), como o MimeMessageHelper do Java. Com anexos, vira
// multipart/mixed: o HTML na primeira parte e cada anexo numa parte "attachment".
func Montar(remetente string, m Mensagem, agora time.Time) []byte {
	var b strings.Builder
	cabecalho := func(nome, valor string) { b.WriteString(nome + ": " + valor + "\r\n") }
	cabecalho("From", remetente)
	cabecalho("To", m.Para)
	cabecalho("Subject", mime.QEncoding.Encode("UTF-8", m.Assunto))
	cabecalho("Date", agora.Format(time.RFC1123Z))
	cabecalho("Message-ID", "<"+uuid.NewString()+"@"+dominioDe(enderecoDe(remetente))+">")
	cabecalho("MIME-Version", "1.0")
	if len(m.Anexos) == 0 {
		cabecalho("Content-Type", `text/html; charset="UTF-8"`)
		cabecalho("Content-Transfer-Encoding", "base64")
		b.WriteString("\r\n")
		escreverBase64(&b, []byte(m.CorpoHTML))
		return []byte(b.String())
	}
	fronteira := "modul-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cabecalho("Content-Type", `multipart/mixed; boundary="`+fronteira+`"`)
	b.WriteString("\r\n--" + fronteira + "\r\n")
	cabecalho("Content-Type", `text/html; charset="UTF-8"`)
	cabecalho("Content-Transfer-Encoding", "base64")
	b.WriteString("\r\n")
	escreverBase64(&b, []byte(m.CorpoHTML))
	for _, a := range m.Anexos {
		tipo := a.Tipo
		if tipo == "" {
			tipo = "application/octet-stream"
		}
		nome := mime.QEncoding.Encode("UTF-8", a.Nome)
		b.WriteString("--" + fronteira + "\r\n")
		cabecalho("Content-Type", tipo+`; name="`+nome+`"`)
		cabecalho("Content-Disposition", `attachment; filename="`+nome+`"`)
		cabecalho("Content-Transfer-Encoding", "base64")
		b.WriteString("\r\n")
		escreverBase64(&b, a.Conteudo)
	}
	b.WriteString("--" + fronteira + "--\r\n")
	return []byte(b.String())
}

// escreverBase64 escreve o conteúdo em base64, em linhas de 76 caracteres.
func escreverBase64(b *strings.Builder, conteudo []byte) {
	codificado := base64.StdEncoding.EncodeToString(conteudo)
	for len(codificado) > 76 {
		b.WriteString(codificado[:76] + "\r\n")
		codificado = codificado[76:]
	}
	b.WriteString(codificado + "\r\n")
}

func dominioDe(endereco string) string {
	if _, d, ok := strings.Cut(endereco, "@"); ok && d != "" {
		return d
	}
	return "modul.local"
}

var emailNoTexto = regexp.MustCompile(`([A-Za-z0-9._%+-])[A-Za-z0-9._%+-]*@([A-Za-z0-9.-]+)`)

// Mascarar esconde os e-mails de um texto (j***@gmail.com), para o log e o erro guardado na fila.
func Mascarar(texto string) string {
	return emailNoTexto.ReplaceAllString(texto, "$1***@$2")
}

// Escapar escapa texto para HTML (nome digitado, nome da empresa, links), como o html() do Java.
func Escapar(texto string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(texto)
}
