package web

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLerJSONDeSessaoRecusaCorpoQueNaoEJSON(t *testing.T) {
	var destino struct {
		Email string `json:"email"`
	}
	// o formulário text/plain de outro site, com o nome do campo montado como JSON
	for _, tipo := range []string{"", "text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x"} {
		r := httptest.NewRequest("POST", "/auth/login", strings.NewReader(`{"email":"a@b.c","x":"="}`))
		if tipo != "" {
			r.Header.Set("Content-Type", tipo)
		}
		if err := LerJSONDeSessao(r, &destino); err == nil {
			t.Fatalf("Content-Type %q: esperava recusa", tipo)
		}
	}
	r := httptest.NewRequest("POST", "/auth/login", strings.NewReader(`{"email":"a@b.c"}`))
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	if err := LerJSONDeSessao(r, &destino); err != nil || destino.Email != "a@b.c" {
		t.Fatalf("JSON: %v %+v", err, destino)
	}
}
