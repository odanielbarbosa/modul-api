package comercial

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

const respostaDoBrave = `{"query":{"more_results_available":true},"web":{"results":[
 {"title":"MayBelly Incorporadora | O lançamento","url":"https://www.instagram.com/maybelly/reel/DA1/","description":"18K Followers, 67 Following - MayBelly (@maybelly) on Instagram: \"legenda (47) 99999-1111\""},
 {"title":"MayBelly Incorporadora (@maybelly) • Instagram photos and videos","url":"https://instagram.com/MayBelly/","description":"18K Followers, 67 Following, 311 Posts - MayBelly (@maybelly) on Instagram: \"Porto Belo &amp; Itapema (47) 9 9651 0202 Central: (47) 3170-0343\""},
 {"title":"FJC <strong>Construtora</strong> (@fjcbrasil) • Instagram","url":"https://instagram.com/fjcbrasil","description":"5,798 Followers, 2,199 Following"},
 {"title":"Instagram","url":"https://instagram.com/embraed","description":"Welcome back to Instagram."},
 {"title":"Um post","url":"https://www.instagram.com/p/C3p36/","description":""},
 {"title":"Falso","url":"https://instagram.com.golpe.com/falso","description":""},
 {"title":"Ajuda","url":"https://help.instagram.com/123","description":""}
]}}`

func TestBraveLeOsPerfis(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("q") != "site:instagram.com construtora Blumenau SC" || q.Get("offset") != "2" || q.Get("country") != "BR" ||
			q.Get("spellcheck") != "false" || r.Header.Get("X-Subscription-Token") != "segredo" {
			t.Errorf("pedido: %s", r.URL.RawQuery)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(respostaDoBrave))
	}))
	t.Cleanup(srv.Close)
	b := NovoBrave(srv.URL, "segredo")
	pagina, err := b.Perfis(context.Background(), "construtora Blumenau SC", 2)
	if err != nil || !pagina.TemMais || len(pagina.Perfis) != 3 {
		t.Fatalf("%v %+v", err, pagina)
	}
	esperado := PerfilDoInstagram{Usuario: "maybelly", Nome: "MayBelly Incorporadora", Seguidores: 18000,
		Bio: "Porto Belo & Itapema (47) 9 9651 0202 Central: (47) 3170-0343", Whatsapp: "5547996510202", Telefone: "(47) 3170-0343"}
	if pagina.Perfis[0] != esperado {
		t.Errorf("perfil: %+v", pagina.Perfis[0])
	}
	if p := pagina.Perfis[1]; p.Nome != "FJC Construtora" || p.Seguidores != 5798 || p.Whatsapp != "" {
		t.Errorf("perfil sem bio: %+v", p)
	}
	if p := pagina.Perfis[2]; p.Usuario != "embraed" || p.Nome != "" {
		t.Errorf("perfil só com o @: %+v", p)
	}
	for codigo, esperado := range map[int]string{401: "recusou a chave", 402: "recusou a chave", 429: "não respondeu", 500: "não respondeu"} {
		status = codigo
		if _, err := b.Perfis(context.Background(), "construtora Blumenau SC", 2); err == nil || !strings.Contains(err.Error(), esperado) {
			t.Errorf("%d: %v", codigo, err)
		}
	}
}

func TestTelefonesESeguidores(t *testing.T) {
	for bio, esperado := range map[string][2]string{
		"Vendas: 47 33662330":            {"", "(47) 3366-2330"},
		"WhatsApp +55 (48) 99999-8888 📍": {"5548999998888", ""},
		"048 99999.8888 / 48 3222-1111":  {"5548999998888", "(48) 3222-1111"},
		"CNPJ 12.345.678/0001-90":        {"", ""},
		"Rua 951. n° 281, há 59 anos":    {"", ""},
	} {
		if w, f := telefonesDaBio(bio); w != esperado[0] || f != esperado[1] {
			t.Errorf("%q: %q %q", bio, w, f)
		}
	}
	for texto, esperado := range map[string]int64{"5,798 Followers": 5798, "23K followers": 23000, "1.2M Followers": 1200000,
		"12,3 mil seguidores": 12300, "171 seguidores": 171} {
		g := seguidoresDoPerfil.FindStringSubmatch(texto)
		if g == nil || quantos(g[1], g[2]) != esperado {
			t.Errorf("%q: %v", texto, g)
		}
	}
}

type perfisFalsos struct {
	textos []string
	pagina PaginaDePerfis
	erro   error
}

func (p *perfisFalsos) Perfis(_ context.Context, texto string, _ int) (PaginaDePerfis, error) {
	p.textos = append(p.textos, texto)
	return p.pagina, p.erro
}

func TestBuscarNoInstagram(t *testing.T) {
	a := montarComEmpresa(t)
	op := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar, AcessoDoOperadorEditar})
	const rota = raizDoOperador + "/instagram"
	a.erro(404, "COMERCIAL.INSTAGRAM_NAO_CONFIGURADO", op, "GET", rota+"?termo=construtora&uf=SC", "")

	falsos := &perfisFalsos{pagina: PaginaDePerfis{TemMais: true, Perfis: []PerfilDoInstagram{
		{Usuario: "alfa.obras", Nome: "Alfa Obras", Seguidores: 900, Whatsapp: "5547999998888"}, {Usuario: "beta"}}}}
	a.m.perfis = falsos
	a.m.cfg.BuscasNoInstagramPorDia = 2
	var lead leadJSON
	a.ok(201, op, "POST", raizDoOperador+"/empresas/manual", `{"nome":"Beta","instagram":"@Beta","origem":"INSTAGRAM"}`, &lead)

	// Só o operador; o que está errado e o que falha não gastam a cota.
	a.erro(403, "COMUM.ACESSO_NEGADO", a.a, "GET", rota+"?termo=construtora&uf=SC", "")
	for _, consulta := range []string{"uf=SC", "termo=%22%3A&uf=SC", "termo=obra", "termo=obra&uf=XX", "termo=obra&uf=SC&municipio=3550308",
		"termo=obra&uf=SC&pagina=10", "termo=obra&uf=SC&pagina=-1", "uf=SC&termo=" + strings.Repeat("a", 81)} {
		a.erro(422, "COMERCIAL.DADOS_INVALIDOS", op, "GET", rota+"?"+consulta, "")
	}
	falsos.erro = errBuscaDePerfisForaDoAr()
	a.erro(503, "COMERCIAL.INSTAGRAM_INDISPONIVEL", op, "GET", rota+"?termo=obra&uf=SC", "")
	falsos.erro = nil

	var r respostaDosPerfis
	a.ok(200, op, "GET", rota+"?termo=-site%3Ax+%22Constru%C3%A7%C3%B5es+D%27Avila%22&uf=sc&municipio=4202404", "", &r)
	if texto := falsos.textos[len(falsos.textos)-1]; texto != "site x Construções D'Avila Blumenau SC" {
		t.Errorf("texto: %q", texto)
	}
	if len(r.Perfis) != 2 || r.BuscasRestantes != 1 || r.ProximaPagina == nil || *r.ProximaPagina != 1 ||
		*r.Perfis[0].Whatsapp != "5547999998888" || r.Perfis[0].LeadID != nil || r.Perfis[1].Nome != nil ||
		r.Perfis[1].LeadID == nil || *r.Perfis[1].LeadID != lead.ID {
		t.Fatalf("resposta: %+v", r)
	}
	falsos.pagina.TemMais = false
	r = respostaDosPerfis{}
	a.ok(200, op, "GET", rota+"?termo=obra&uf=SC&pagina=1", "", &r)
	if r.ProximaPagina != nil || r.BuscasRestantes != 0 {
		t.Fatalf("última: %+v", r)
	}
	a.erro(422, "COMERCIAL.COTA_ESGOTADA", op, "GET", rota+"?termo=obra&uf=SC", "")
}
