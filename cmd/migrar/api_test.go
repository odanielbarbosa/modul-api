package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/contratos"
	"github.com/odanielbarbosa/modul-api/internal/financeiro"
	"github.com/odanielbarbosa/modul-api/internal/leads"
	"github.com/odanielbarbosa/modul-api/internal/licencas"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

// A API do Go montada como no cmd/api (plataforma, licenças, financeiro e contratos, com as licenças de verdade),
// sobre as tabelas que a cópia gravou. É por ela que o teste confere o resultado, como o front veria.

const tokenDeSetup = "token-de-setup-do-teste"

type apiDoGo struct {
	t *testing.T
	h http.Handler
	// códigos de recuperação do MFA de cada operador (o primeiro login cadastra; os seguintes gastam um código)
	recuperacao map[string][]string
}

func novaAPI(t *testing.T, c *dynamo.Cliente, arqs arquivos.Arquivos) *apiDoGo {
	t.Helper()
	r := relogio.Sistema{}
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), 15*time.Minute, r)
	if err != nil {
		t.Fatal(err)
	}
	deps := app.NovasDeps(c, r, emissor)
	ativas := &empresasAtivas{}
	modLicencas, err := licencas.Novo(licencas.Deps{Dynamo: c, Relogio: r, Empresas: ativas}, licencas.Config{})
	if err != nil {
		t.Fatal(err)
	}
	modPlataforma := plataforma.Novo(plataforma.Deps{
		Dynamo: c, Relogio: r, Emissor: emissor, Limites: deps.Limites, Fila: deps.Fila, Licencas: modLicencas,
	}, plataforma.Config{TokenDeSetup: tokenDeSetup, URLDoApp: "http://localhost"})
	ativas.p = modPlataforma
	licenca := licencaVigente{modLicencas}
	modFinanceiro := financeiro.Novo(financeiro.Deps{
		Dynamo: c, Relogio: r, Fila: deps.Fila, Travas: deps.Travas, Arquivos: arqs, Licencas: licenca,
	}, financeiro.Config{URLDoApp: "http://localhost"})
	modContratos := contratos.Novo(contratos.Deps{
		Dynamo: c, Relogio: r, Fila: deps.Fila, Travas: deps.Travas, Arquivos: arqs, Licencas: licenca,
		Usuarios: contratos.SemUsuarios{}, Financeiro: modFinanceiro,
	}, contratos.Config{URLDoApp: "http://localhost", FonteDosIndices: "exemplo"})
	modLeads := leads.Novo(leads.Deps{Dynamo: c, Relogio: r, Licencas: licenca}, leads.Config{Fonte: "exemplo"})
	h := app.Handler(deps, app.Opcoes{
		Conferencia: modPlataforma, RotaComSenhaProvisoria: modPlataforma.RotaComSenhaProvisoria,
		TempoDaRequisicao: 20 * time.Second,
	}, modPlataforma, modLicencas, modFinanceiro, modContratos, modLeads)
	return &apiDoGo{t: t, h: h, recuperacao: map[string][]string{}}
}

type empresasAtivas struct{ p *plataforma.Modulo }

func (e *empresasAtivas) EmpresaAtiva(ctx context.Context, empresa tenant.EmpresaID) (bool, error) {
	return e.p.EmpresaAtiva(ctx, empresa)
}

type licencaVigente struct{ l licencasapi.Licencas }

func (a licencaVigente) Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error) {
	if ligado, err := a.l.ModuloLigado(ctx, modulo); err != nil || !ligado {
		return false, err
	}
	return a.l.EmpresaTemAcessoAoModulo(ctx, empresa, modulo)
}

// resposta de uma chamada.
type resposta struct {
	status int
	corpo  []byte
}

func (r resposta) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.corpo, &m); err != nil {
		t.Fatalf("resposta não é JSON (%d): %s", r.status, r.corpo)
	}
	return m
}

func (a *apiDoGo) chamar(metodo, caminho, token string, corpo any, cabecalhos ...string) resposta {
	a.t.Helper()
	var leitor io.Reader
	if corpo != nil {
		b, err := json.Marshal(corpo)
		if err != nil {
			a.t.Fatal(err)
		}
		leitor = strings.NewReader(string(b))
	}
	req := httptest.NewRequest(metodo, caminho, leitor)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if metodo == http.MethodPost || metodo == http.MethodPut {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	for i := 0; i+1 < len(cabecalhos); i += 2 {
		req.Header.Set(cabecalhos[i], cabecalhos[i+1])
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return resposta{rec.Code, rec.Body.Bytes()}
}

// entrar faz o login e devolve o token de acesso.
func (a *apiDoGo) entrar(email, senha string) string {
	a.t.Helper()
	r := a.chamar(http.MethodPost, "/auth/login", "", map[string]string{"email": email, "senha": senha})
	if r.status == http.StatusUnauthorized && r.json(a.t)["codigo"] == "IDENTIDADE_ACESSO.MFA_NECESSARIO" {
		r = a.passarMFA(email, r)
	}
	if r.status != http.StatusOK {
		a.t.Fatalf("login de %s: %d %s", email, r.status, r.corpo)
	}
	token, _ := r.json(a.t)["token"].(string)
	if token == "" {
		a.t.Fatalf("login de %s sem token: %s", email, r.corpo)
	}
	return token
}

// passarMFA: no primeiro login do operador, cadastra o autenticador (código do relógio de agora) e guarda os códigos
// de recuperação; nos seguintes, gasta um código de recuperação (com o relógio do sistema, o código de 6 dígitos do
// mesmo passo não vale duas vezes).
func (a *apiDoGo) passarMFA(email string, r resposta) resposta {
	a.t.Helper()
	dados, _ := r.json(a.t)["dados"].(map[string]any)
	desafio, _ := dados["desafio"].(string)
	if dados["etapa"] != "CADASTRO" {
		lista := a.recuperacao[email]
		if len(lista) == 0 {
			a.t.Fatalf("sem código de recuperação para %s", email)
		}
		a.recuperacao[email] = lista[1:]
		return a.chamar(http.MethodPost, "/auth/mfa", "", map[string]string{"desafio": desafio, "codigo": lista[0]})
	}
	cad := a.chamar(http.MethodPost, "/auth/mfa/cadastro", "", map[string]string{"desafio": desafio})
	a.esperar(cad, http.StatusOK, "cadastro do MFA")
	segredo, _ := cad.json(a.t)["segredo"].(string)
	ok := a.chamar(http.MethodPost, "/auth/mfa", "", map[string]string{"desafio": desafio, "codigo": codigoTOTP(a.t, segredo)})
	if ok.status == http.StatusOK {
		var corpo struct {
			Codigos []string `json:"codigosDeRecuperacao"`
		}
		_ = json.Unmarshal(ok.corpo, &corpo)
		a.recuperacao[email] = corpo.Codigos
	}
	return ok
}

// codigoTOTP do instante atual (RFC 6238: HMAC-SHA1, 30 s, 6 dígitos).
func codigoTOTP(t *testing.T, segredo string) string {
	t.Helper()
	chave, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(segredo)
	if err != nil {
		t.Fatal(err)
	}
	var contador [8]byte
	binary.BigEndian.PutUint64(contador[:], uint64(time.Now().Unix()/30))
	mac := hmac.New(sha1.New, chave)
	mac.Write(contador[:])
	soma := mac.Sum(nil)
	d := soma[len(soma)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(soma[d:d+4])&0x7fffffff)%1_000_000)
}

func (a *apiDoGo) esperar(r resposta, status int, contexto string) {
	a.t.Helper()
	if r.status != status {
		a.t.Fatalf("%s: esperava %d, veio %d: %s", contexto, status, r.status, r.corpo)
	}
}
