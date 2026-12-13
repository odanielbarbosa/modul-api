package email

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

func TestMontar(t *testing.T) {
	agora := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	m := Mensagem{Para: "ana@x.com.br", Assunto: "ModulAI — confirme o seu e-mail", CorpoHTML: "<p>Olá</p>"}
	bruto := string(Montar("no-reply@modul.com.br", m, agora))
	cabecalho, corpo, _ := strings.Cut(bruto, "\r\n\r\n")
	for _, esperado := range []string{"From: no-reply@modul.com.br", "To: ana@x.com.br", "Subject: =?UTF-8?q?",
		`Content-Type: text/html; charset="UTF-8"`, "Content-Transfer-Encoding: base64", "@modul.com.br>"} {
		if !strings.Contains(cabecalho, esperado) {
			t.Errorf("sem %q em %s", esperado, cabecalho)
		}
	}
	html, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(corpo, "\r\n", ""))
	if err != nil || string(html) != "<p>Olá</p>" {
		t.Fatalf("corpo: %q %v", html, err)
	}
}

func TestMontarComAnexo(t *testing.T) {
	agora := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	m := Mensagem{Para: "ana@x.com.br", Assunto: "Relatórios", CorpoHTML: "<p>Olá</p>",
		Anexos: []Anexo{{Nome: "resumo.csv", Tipo: "text/csv; charset=UTF-8", Conteudo: []byte("a;b\r\n1;2\r\n")}}}
	bruto := string(Montar("no-reply@modul.com.br", m, agora))
	cabecalho, resto, _ := strings.Cut(bruto, "\r\n\r\n")
	_, fronteira, ok := strings.Cut(cabecalho, `multipart/mixed; boundary="`)
	if !ok {
		t.Fatalf("sem multipart: %s", cabecalho)
	}
	fronteira = fronteira[:strings.Index(fronteira, `"`)]
	partes := strings.Split(resto, "--"+fronteira)
	// "", html, anexo, "--\r\n"
	if len(partes) != 4 || !strings.HasPrefix(partes[3], "--") {
		t.Fatalf("partes: %d %q", len(partes), resto)
	}
	cab, corpo, _ := strings.Cut(partes[2], "\r\n\r\n")
	if !strings.Contains(cab, `Content-Disposition: attachment; filename="resumo.csv"`) {
		t.Fatalf("anexo: %s", cab)
	}
	csv, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(corpo, "\r\n", ""))
	if err != nil || string(csv) != "a;b\r\n1;2\r\n" {
		t.Fatalf("csv: %q %v", csv, err)
	}
}

func TestMascararEEscapar(t *testing.T) {
	if got := Mascarar("550 joao.silva@gmail.com recusado"); got != "550 j***@gmail.com recusado" {
		t.Fatal(got)
	}
	if got := Escapar(`<a href="x">'&'</a>`); got != "&lt;a href=&quot;x&quot;&gt;&#39;&amp;&#39;&lt;/a&gt;" {
		t.Fatal(got)
	}
}

type enviadorFalso struct {
	enviados []Mensagem
	falhar   int
}

func (e *enviadorFalso) Enviar(_ context.Context, m Mensagem) error {
	if e.falhar > 0 {
		e.falhar--
		return errors.New("smtp fora: ana@x.com.br")
	}
	e.enviados = append(e.enviados, m)
	return nil
}

// O e-mail entra na fila junto com a transação e o tratador entrega; falhou, tenta de novo depois.
func TestEnvioPelaFila(t *testing.T) {
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	c := dynamotest.Cliente(t, comum.Tabela)
	f := fila.Nova(c, r)
	e := &enviadorFalso{falhar: 1}
	Registrar(f, e)
	ctx := context.Background()
	item, err := NaTransacao(f, Mensagem{Para: "ana@x.com.br", Assunto: "Oi", CorpoHTML: "<p>oi</p>"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{item}}); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.ProcessarVencidas(ctx); n != 1 || len(e.enviados) != 0 {
		t.Fatalf("primeira tentativa: %d %v", n, e.enviados)
	}
	r.Avancar(time.Minute)
	if n, _ := f.ProcessarVencidas(ctx); n != 1 || len(e.enviados) != 1 || e.enviados[0].Para != "ana@x.com.br" {
		t.Fatalf("segunda tentativa: %d %v", n, e.enviados)
	}
}
