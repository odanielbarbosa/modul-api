package auth

import (
	"net/http"
	"path"
	"strings"
)

// EscopoComercial é o da sessão aberta no comercial.modul.ia.br, só com e-mail e senha (POST /auth/login/comercial,
// sem o MFA). Vai no token e na sessão e só serve para as rotas do rotaDoEscopo: a gestão e o console técnico, onde o
// operador muda todas as empresas, seguem exigindo a sessão do MFA.
const EscopoComercial = "COMERCIAL"

// rotaDoEscopo diz se o token com escopo pode usar a rota. É uma lista do que PODE: rota nova nasce fechada, e um
// escopo desconhecido não abre nada. Token sem escopo (a sessão inteira) não passa por aqui.
func rotaDoEscopo(escopo string, r *http.Request) bool {
	if escopo != EscopoComercial {
		return false
	}
	caminho := path.Clean(r.URL.Path)
	for _, raiz := range []string{"/operacao/comercial", "/operacao/campanhas"} {
		if caminho == raiz || strings.HasPrefix(caminho, raiz+"/") {
			return true
		}
	}
	switch r.Method + " " + caminho {
	case "GET /auth/me", "POST /auth/sair-de-todos":
		return true
	}
	return false
}
