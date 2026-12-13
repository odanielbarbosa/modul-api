package plataforma

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

func idem() map[string]string {
	return map[string]string{"Idempotency-Key": "00000000-0000-4000-8000-" + strings.Repeat("0", 12)}
}

func (a *ambiente) minhasEmpresas(token string) respostaDeMinhasEmpresas {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "GET", caminho: "/minhas-empresas", token: token})
	if rec.Code != http.StatusOK {
		a.t.Fatalf("minhas-empresas: %d %s", rec.Code, rec.Body.String())
	}
	var r respostaDeMinhasEmpresas
	lerJSON(rec, &r)
	return r
}

func (a *ambiente) renovarToken(cookie string) (string, *http.Cookie) {
	a.t.Helper()
	rec := a.renovar(cookie)
	if rec.Code != http.StatusOK {
		a.t.Fatalf("refresh: %d %s", rec.Code, rec.Body.String())
	}
	var tok tokenResposta
	lerJSON(rec, &tok)
	return tok.Token, cookieDaSessao(rec)
}

func (a *ambiente) trocar(cookie, token, empresa string) (*http.Cookie, string, int) {
	a.t.Helper()
	rec := a.chamar(pedido{metodo: "POST", caminho: "/auth/trocar-empresa", cookie: cookie, token: token,
		corpo: `{"empresaId":"` + empresa + `"}`, cabecalhos: map[string]string{HeaderAntiCSRF: "XMLHttpRequest"}})
	var tok tokenResposta
	lerJSON(rec, &tok)
	return cookieDaSessao(rec), tok.Token, rec.Code
}

// Conta com titular e secundária: limite do plano, criação, troca de empresa, vínculo e exclusão da titular.
func TestMultiempresa(t *testing.T) {
	a, operador, ana, beto := duasEmpresas(t)
	a.m.licencas = licencasFalsas{empresas: map[string]int{ana.EmpresaID: 2}}
	_, cookie := a.entrar("ana@gmail.com", "senha-da-ana")

	r := a.minhasEmpresas(ana.Token)
	if len(r.Empresas) != 1 || !r.PodeCriar || r.LimiteDeEmpresas == nil || *r.LimiteDeEmpresas != 2 ||
		r.EmpresasNaConta != 1 || r.LimiteAtingido || !r.Empresas[0].Titular || !r.Empresas[0].Atual ||
		r.Empresas[0].Papel != "ADMINISTRADOR" {
		t.Fatalf("minhas empresas: %+v", r)
	}

	// cria a secundária
	rec := a.chamar(pedido{metodo: "POST", caminho: "/minhas-empresas", token: ana.Token,
		corpo: `{"razaoSocial":"Alfa Locações Ltda","nomeFantasia":"Alfa Loc"}`, cabecalhos: idem()})
	if rec.Code != http.StatusCreated {
		t.Fatalf("criar: %d %s", rec.Code, rec.Body.String())
	}
	var loc struct {
		ID        string  `json:"id"`
		TitularID *string `json:"titularId"`
	}
	lerJSON(rec, &loc)
	if criadas := a.empresasCriadas(); !slices.Contains(criadas, loc.ID) {
		t.Fatalf("aviso de empresa criada: %v (esperava %s)", criadas, loc.ID)
	}
	if loc.TitularID == nil || *loc.TitularID != ana.EmpresaID {
		t.Fatalf("secundária: %s", rec.Body.String())
	}
	// entrar na empresa nova muda a versão da pessoa: o token velho cai e o front renova
	if rec = a.chamar(pedido{metodo: "GET", caminho: "/minhas-empresas", token: ana.Token}); rec.Code != 401 {
		t.Fatalf("token velho: %d", rec.Code)
	}
	ana.Token, cookie = a.renovarToken(cookie.Value)
	r = a.minhasEmpresas(ana.Token)
	if len(r.Empresas) != 2 || r.EmpresasNaConta != 2 || !r.LimiteAtingido {
		t.Fatalf("depois de criar: %+v", r)
	}
	// acima do limite
	rec = a.chamar(pedido{metodo: "POST", caminho: "/minhas-empresas", token: ana.Token,
		corpo: `{"razaoSocial":"Alfa Três Ltda"}`, cabecalhos: map[string]string{"Idempotency-Key": "00000000-0000-4000-8000-000000000001"}})
	if rec.Code != 422 || codigo(t, rec) != "EMPRESA.LIMITE_DE_EMPRESAS" ||
		!strings.Contains(rec.Body.String(), "Seu plano permite 2 empresas. Para adicionar outra, contrate uma empresa extra: fale com a gente.") {
		t.Fatalf("limite: %d %s", rec.Code, rec.Body.String())
	}
	// uma empresa extra licenciada (módulo licencas) soma no limite
	a.m.licencas = licencasFalsas{empresas: map[string]int{ana.EmpresaID: 2}, extras: map[string]int{ana.EmpresaID: 1}}
	if r = a.minhasEmpresas(ana.Token); *r.LimiteDeEmpresas != 3 || *r.EmpresasDoPlano != 2 || *r.EmpresasExtras != 1 ||
		r.LimiteAtingido {
		t.Fatalf("com a extra: %+v", r)
	}
	// Beto (de outra conta) não troca para a secundária da Ana
	_, cookieDoBeto := a.entrar("beto@gmail.com", "senha-do-beto")
	if _, _, st := a.trocar(cookieDoBeto.Value, beto.Token, loc.ID); st != 404 {
		t.Fatalf("beto trocou: %d", st)
	}

	// Ana troca para a secundária: token, refresh e me valem nela
	novo, tokLoc, st := a.trocar(cookie.Value, ana.Token, loc.ID)
	if st != 200 || novo == nil || tokLoc == "" {
		t.Fatalf("trocar: %d", st)
	}
	var me respostaDoUsuario
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tokLoc}), &me)
	if me.EmpresaID == nil || *me.EmpresaID != loc.ID || me.EmpresaDeOrigemID == nil || *me.EmpresaDeOrigemID != ana.EmpresaID {
		t.Fatalf("me na secundária: %+v", me)
	}
	rec = a.renovar(novo.Value)
	if rec.Code != 200 {
		t.Fatalf("refresh: %d %s", rec.Code, rec.Body.String())
	}
	// o próximo login entra na última usada
	tokLogin, _ := a.entrar("ana@gmail.com", "senha-da-ana")
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tokLogin.Token}), &me)
	if *me.EmpresaID != loc.ID {
		t.Fatalf("login não entrou na última: %+v", me)
	}

	// Bia, da titular, ganha acesso à secundária pelo vínculo
	bia := a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia","acessos":["FINANCEIRO_VISUALIZAR"]}`)
	rec = a.chamar(pedido{metodo: "GET", caminho: "/usuarios/da-conta", token: tokLoc})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), bia.ID) {
		t.Fatalf("da conta: %d %s", rec.Code, rec.Body.String())
	}
	// sem nenhum acesso não dá: a pessoa entraria sem ver nada
	rec = a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + bia.ID + "/vinculo", token: tokLoc,
		corpo: `{"acessos":[]}`, cabecalhos: map[string]string{"Idempotency-Key": "00000000-0000-4000-8000-000000000009"}})
	if rec.Code != 422 || codigo(t, rec) != "IDENTIDADE_ACESSO.VINCULO_SEM_ACESSOS" {
		t.Fatalf("vínculo sem acessos: %d %s", rec.Code, rec.Body.String())
	}
	rec = a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + bia.ID + "/vinculo", token: tokLoc,
		corpo: `{"acessos":["FINANCEIRO_EDITAR"]}`, cabecalhos: idem()})
	var biaLoc respostaDoUsuario
	lerJSON(rec, &biaLoc)
	if rec.Code != 201 || *biaLoc.EmpresaID != loc.ID || biaLoc.EmpresaDeOrigemID == nil ||
		!strings.Contains(strings.Join(biaLoc.Acessos, ","), "FINANCEIRO_EDITAR") {
		t.Fatalf("vínculo: %d %s", rec.Code, rec.Body.String())
	}
	// na secundária, tirar todos os acessos de quem veio da titular é "Remover desta empresa"
	rec = a.chamar(pedido{metodo: "PUT", caminho: "/usuarios/" + bia.ID, token: tokLoc, corpo: `{"nome":"Bia","acessos":[]}`})
	if rec.Code != 422 || codigo(t, rec) != "IDENTIDADE_ACESSO.VINCULO_SEM_ACESSOS" {
		t.Fatalf("editar vínculo sem acessos: %d %s", rec.Code, rec.Body.String())
	}
	rec = a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + bia.ID + "/vinculo", token: tokLoc,
		corpo: `{"acessos":[]}`, cabecalhos: map[string]string{"Idempotency-Key": "00000000-0000-4000-8000-000000000002"}})
	if rec.Code != 409 || codigo(t, rec) != "IDENTIDADE_ACESSO.JA_E_MEMBRO" {
		t.Fatalf("de novo: %d %s", rec.Code, rec.Body.String())
	}
	// Beto não ganha vínculo (outra conta)
	rec = a.chamar(pedido{metodo: "POST", caminho: "/usuarios/" + beto.Usuario + "/vinculo", token: tokLoc,
		corpo: `{"acessos":[]}`, cabecalhos: map[string]string{"Idempotency-Key": "00000000-0000-4000-8000-000000000003"}})
	if rec.Code == 201 {
		t.Fatalf("vínculo de outra conta: %s", rec.Body.String())
	}
	// a lista da secundária mostra a Bia, e a da titular continua com os acessos de lá
	rec = a.chamar(pedido{metodo: "GET", caminho: "/usuarios", token: tokLoc})
	if !strings.Contains(rec.Body.String(), bia.ID) || !strings.Contains(rec.Body.String(), `"empresaDeOrigemNome"`) {
		t.Fatalf("lista na secundária: %s", rec.Body.String())
	}
	var biaNaTitular respostaDoUsuario
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/usuarios/" + bia.ID, token: ana.Token}), &biaNaTitular)
	if strings.Contains(strings.Join(biaNaTitular.Acessos, ","), "FINANCEIRO_EDITAR") || biaNaTitular.EmpresaDeOrigemID != nil {
		t.Fatalf("bia na titular: %+v", biaNaTitular)
	}
	// Bia vê as duas e troca
	tokBia, cookieBia := a.entrar("bia@alfa.com", "senha-da-bia")
	if r = a.minhasEmpresas(tokBia.Token); len(r.Empresas) != 2 || r.PodeCriar {
		t.Fatalf("bia: %+v", r)
	}
	var cookieNovo *http.Cookie
	if cookieNovo, _, st = a.trocar(cookieBia.Value, tokBia.Token, loc.ID); st != 200 {
		t.Fatalf("bia trocou: %d", st)
	}
	cookieBia = cookieNovo
	// tirar o vínculo
	rec = a.chamar(pedido{metodo: "DELETE", caminho: "/usuarios/" + bia.ID + "/vinculo", token: ana.Token})
	if rec.Code != 422 || codigo(t, rec) != "IDENTIDADE_ACESSO.VINCULO_DE_ORIGEM" {
		t.Fatalf("vínculo de origem: %d %s", rec.Code, rec.Body.String())
	}
	if rec = a.chamar(pedido{metodo: "DELETE", caminho: "/usuarios/" + bia.ID + "/vinculo", token: tokLoc}); rec.Code != 204 {
		t.Fatalf("excluir vínculo: %d %s", rec.Code, rec.Body.String())
	}
	// a sessão dela estava na secundária: o refresh encerra, e o login volta para a de origem
	if rec = a.renovar(cookieBia.Value); rec.Code != 401 {
		t.Fatalf("refresh sem vínculo: %d", rec.Code)
	}
	tokBia, cookieBia = a.entrar("bia@alfa.com", "senha-da-bia")
	lerJSON(a.chamar(pedido{metodo: "GET", caminho: "/auth/me", token: tokBia.Token}), &me)
	if *me.EmpresaID != ana.EmpresaID {
		t.Fatalf("bia não voltou para a origem: %+v", me)
	}
	if _, _, st = a.trocar(cookieBia.Value, tokBia.Token, loc.ID); st != 404 {
		t.Fatalf("bia sem vínculo trocou: %d", st)
	}

	// a titular não sai com secundária; a cobrança da secundária é a da titular
	rec = a.chamar(pedido{metodo: "DELETE", caminho: "/empresas/" + ana.EmpresaID, token: operador.Token})
	if rec.Code != 422 || codigo(t, rec) != "PLATAFORMA.TITULAR_COM_SECUNDARIAS" {
		t.Fatalf("excluir titular: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMensagemDoLimiteDeEmpresas(t *testing.T) {
	casos := map[string]licencasapi.LimiteDeEmpresas{
		"Seu plano permite 1 empresa. Para adicionar outra, contrate uma empresa extra: fale com a gente.":                          {DoPlano: 1},
		"Sua conta permite 3 empresas (2 do plano e 1 extra). Para adicionar outra, contrate uma empresa extra: fale com a gente.":  {DoPlano: 2, Extras: 1},
		"Sua conta permite 5 empresas (3 do plano e 2 extras). Para adicionar outra, contrate uma empresa extra: fale com a gente.": {DoPlano: 3, Extras: 2},
	}
	for texto, limite := range casos {
		if err := errLimiteDeEmpresas(limite); !strings.Contains(err.Error(), texto) {
			t.Errorf("%+v: %v", limite, err)
		}
	}
}
