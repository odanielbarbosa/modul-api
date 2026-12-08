package main

import (
	"context"
	"encoding/json"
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
	return &apiDoGo{t: t, h: h}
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
	if r.status != http.StatusOK {
		a.t.Fatalf("login de %s: %d %s", email, r.status, r.corpo)
	}
	token, _ := r.json(a.t)["token"].(string)
	if token == "" {
		a.t.Fatalf("login de %s sem token: %s", email, r.corpo)
	}
	return token
}

func (a *apiDoGo) esperar(r resposta, status int, contexto string) {
	a.t.Helper()
	if r.status != status {
		a.t.Fatalf("%s: esperava %d, veio %d: %s", contexto, status, r.status, r.corpo)
	}
}
