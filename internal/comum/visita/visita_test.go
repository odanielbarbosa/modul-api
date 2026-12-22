package visita

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func voltar(rec *httptest.ResponseRecorder, antes *http.Request) *http.Request {
	r := httptest.NewRequest("POST", "/", nil)
	novos := map[string]bool{}
	for _, c := range rec.Result().Cookies() {
		novos[c.Name] = true
		if c.MaxAge > 0 {
			r.AddCookie(c)
		}
	}
	if antes != nil {
		for _, c := range antes.Cookies() {
			if !novos[c.Name] {
				r.AddCookie(c)
			}
		}
	}
	return r
}

func TestPrimeiroToqueNaoMudaEOUltimoSim(t *testing.T) {
	rec := httptest.NewRecorder()
	v := Registrar(rec, Visitante{}, &Toque{Fonte: "instagram", Campanha: "reel1_lucro", Em: 1}, true)
	for _, c := range rec.Result().Cookies() {
		if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 90*24*3600 {
			t.Fatalf("cookie: %+v", c)
		}
	}
	r := voltar(rec, nil)
	rec = httptest.NewRecorder()
	Registrar(rec, Ler(r), &Toque{Fonte: "whatsapp", Em: 2}, true)
	r = voltar(rec, r)
	// visita direta: não mexe em nada
	rec = httptest.NewRecorder()
	Registrar(rec, Ler(r), nil, true)
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("visita sem origem não grava cookie")
	}
	lido := Ler(r)
	if lido.ID != v.ID || lido.Primeiro.Campanha != "reel1_lucro" || lido.Primeiro.Em != 1 || lido.Ultimo.Fonte != "whatsapp" {
		t.Fatalf("lido: %+v %+v %+v", lido.ID, lido.Primeiro, lido.Ultimo)
	}
	rec = httptest.NewRecorder()
	Esquecer(rec, r, true)
	if len(rec.Result().Cookies()) != 3 || Ler(voltar(rec, r)).ID != "" {
		t.Fatal("esquecer apaga os três cookies")
	}
}

func TestCookieEstragadoEIgnorado(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: cookieDoVisitante, Value: "nao-e-uuid"})
	r.AddCookie(&http.Cookie{Name: cookieDoPrimeiro, Value: "%%%"})
	r.AddCookie(&http.Cookie{Name: cookieDoUltimo, Value: "e30"})
	if v := Ler(r); v.ID != "" || v.Primeiro != nil || v.Ultimo != nil {
		t.Fatalf("%+v", v)
	}
	if o := (&Toque{Fonte: strings.Repeat("ã", 300), Campanha: " a \n b "}).Limpo(); len([]rune(o.Fonte)) != 100 || o.Campanha != "a b" {
		t.Fatalf("%+v", o)
	}
}
