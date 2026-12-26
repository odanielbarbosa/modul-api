package auth

import (
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

func TestSessaoRestritaSoNasRotasDoEscopo(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	acessos := []string{"GESTAO_DO_NEGOCIO_EDITAR", "OPERACAO_VISUALIZAR"}
	doComercial, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), Acessos: acessos, Escopo: EscopoComercial})
	desconhecido, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), Acessos: acessos, Escopo: "OUTRO"})
	inteiro, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), Acessos: acessos})
	h := Autenticar(e, conferenciaFixa(Vigente), nil)(Exigir(ok()))

	casos := []struct {
		metodo, caminho, token string
		status                 int
	}{
		{"GET", "/operacao/comercial/empresas", doComercial.Token, 200},
		{"PUT", "/operacao/comercial/mensagens", doComercial.Token, 200},
		{"GET", "/operacao/campanhas", doComercial.Token, 200},
		{"POST", "/operacao/campanhas/custos", doComercial.Token, 200},
		{"GET", "/auth/me", doComercial.Token, 200},
		{"POST", "/auth/sair-de-todos", doComercial.Token, 200},
		{"POST", "/auth/trocar-senha", doComercial.Token, 403},
		{"GET", "/operacao", doComercial.Token, 403},
		{"GET", "/operacao/empresas", doComercial.Token, 403},
		{"GET", "/operacao/logs", doComercial.Token, 403},
		{"GET", "/operacao/comercial-outro", doComercial.Token, 403},
		{"GET", "/operacao/comercial/../logs", doComercial.Token, 403},
		{"GET", "/operacao/comercial/%2e%2e/logs", doComercial.Token, 403},
		{"GET", "/empresas", doComercial.Token, 403},
		{"DELETE", "/usuarios/1", doComercial.Token, 403},
		{"GET", "/operacao/comercial/empresas", desconhecido.Token, 403},
		{"GET", "/operacao/logs", inteiro.Token, 200},
	}
	for _, c := range casos {
		req := httptest.NewRequest(c.metodo, c.caminho, nil)
		req.Header.Set("Authorization", "Bearer "+c.token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.status {
			t.Errorf("%s %s: %d, esperava %d", c.metodo, c.caminho, rec.Code, c.status)
		}
	}
}
