package plataforma

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/odanielbarbosa/modul-api/internal/comum/email"
	"github.com/odanielbarbosa/modul-api/internal/comum/eventos"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
)

const (
	urlDoApp         = "https://app.modul.test"
	clientIDDoGoogle = "cliente-do-teste.apps.googleusercontent.com"
)

// caixaDeEmails é o enviador dos testes: guarda o que a fila entregou.
type caixaDeEmails struct {
	mu        sync.Mutex
	recebidos []email.Mensagem
}

func (c *caixaDeEmails) Enviar(_ context.Context, m email.Mensagem) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.recebidos = append(c.recebidos, m)
	return nil
}

var (
	chaveDoGoogle     *rsa.PrivateKey
	geraChaveDoGoogle sync.Once
)

func (a *ambiente) prepararEmails() {
	a.caixa = &caixaDeEmails{}
	email.Registrar(a.fila, a.caixa)
	a.criadas = &empresasAvisadas{}
	a.fila.Tratar(eventos.EmpresaCriada, func(_ context.Context, m fila.Mensagem) error {
		var d eventos.DadosDaEmpresaCriada
		if err := json.Unmarshal(m.Dados, &d); err != nil {
			return err
		}
		a.criadas.mu.Lock()
		defer a.criadas.mu.Unlock()
		a.criadas.ids = append(a.criadas.ids, d.EmpresaID)
		return nil
	})
	geraChaveDoGoogle.Do(func() { chaveDoGoogle, _ = rsa.GenerateKey(rand.Reader, 2048) })
	a.m.google.clientID = clientIDDoGoogle
	a.m.google.buscar = func(context.Context) ([]byte, time.Duration, error) {
		n := base64.RawURLEncoding.EncodeToString(chaveDoGoogle.N.Bytes())
		e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(chaveDoGoogle.E)).Bytes())
		return []byte(`{"keys":[{"kid":"k1","kty":"RSA","alg":"RS256","n":"` + n + `","e":"` + e + `"}]}`), time.Hour, nil
	}
}

// empresasAvisadas guarda as empresas da mensagem EmpresaCriada (o Financeiro cadastra as categorias por ela).
type empresasAvisadas struct {
	mu  sync.Mutex
	ids []string
}

// empresasCriadas processa a fila e devolve (e esvazia) as empresas avisadas pela mensagem EmpresaCriada.
func (a *ambiente) empresasCriadas() []string {
	a.t.Helper()
	a.emails()
	a.criadas.mu.Lock()
	defer a.criadas.mu.Unlock()
	ids := a.criadas.ids
	a.criadas.ids = nil
	return ids
}

// emails processa a fila e devolve (e esvazia) o que chegou.
func (a *ambiente) emails() []email.Mensagem {
	a.t.Helper()
	for {
		n, err := a.fila.ProcessarVencidas(context.Background())
		if err != nil {
			a.t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	a.caixa.mu.Lock()
	defer a.caixa.mu.Unlock()
	lista := a.caixa.recebidos
	a.caixa.recebidos = nil
	return lista
}

// emailCom acha o e-mail pelo assunto.
func (a *ambiente) emailCom(lista []email.Mensagem, assunto string) email.Mensagem {
	a.t.Helper()
	for _, m := range lista {
		if strings.Contains(m.Assunto, assunto) {
			return m
		}
	}
	a.t.Fatalf("sem e-mail %q em %d e-mails", assunto, len(lista))
	return email.Mensagem{}
}

var href = regexp.MustCompile(`href="([^"]+)"`)

// tokenDoLink tira o token do link do e-mail (o que vem depois do prefixo).
func tokenDoLink(t interface{ Fatalf(string, ...any) }, html, prefixo string) string {
	for _, l := range href.FindAllStringSubmatch(html, -1) {
		if resto, ok := strings.CutPrefix(l[1], urlDoApp+prefixo); ok {
			return strings.ReplaceAll(resto, "%3D", "=")
		}
	}
	t.Fatalf("sem link %s no e-mail", prefixo)
	return ""
}

// credencialGoogle assina um ID token como o do Google.
func (a *ambiente) credencialGoogle(endereco, nome string) string {
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": "https://accounts.google.com", "aud": clientIDDoGoogle, "sub": "123", "email": endereco,
		"email_verified": true, "name": nome, "exp": a.relogio.Agora().Add(time.Hour).Unix(),
		"iat": a.relogio.Agora().Unix(),
	})
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(chaveDoGoogle)
	if err != nil {
		a.t.Fatal(err)
	}
	return s
}

func lerJSON(rec *httptest.ResponseRecorder, destino any) {
	_ = json.Unmarshal(rec.Body.Bytes(), destino)
}
