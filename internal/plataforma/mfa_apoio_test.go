package plataforma

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
)

type desafioResposta struct {
	Codigo string            `json:"codigo"`
	Dados  map[string]string `json:"dados"`
}

func lerDesafioDaResposta(rec *httptest.ResponseRecorder) (desafio, etapa string) {
	var d desafioResposta
	_ = json.Unmarshal(rec.Body.Bytes(), &d)
	return d.Dados["desafio"], d.Dados["etapa"]
}

// passarMFA responde ao desafio do operador como o aplicativo faria: cadastra (guarda o segredo) ou manda o código.
// Com o relógio parado, o código do passo atual já pode ter sido usado: avança um passo antes.
func (a *ambiente) passarMFA(email string, rec *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	a.t.Helper()
	desafio, etapa := lerDesafioDaResposta(rec)
	email = strings.ToLower(email)
	if etapa == etapaCadastro {
		cad := a.chamar(pedido{metodo: "POST", caminho: "/auth/mfa/cadastro", corpo: `{"desafio":"` + desafio + `"}`})
		if cad.Code != http.StatusOK {
			a.t.Fatalf("cadastro do MFA: %d %s", cad.Code, cad.Body.String())
		}
		var c respostaDoCadastroDoMFA
		_ = json.Unmarshal(cad.Body.Bytes(), &c)
		a.segredos[email] = c.Segredo
	} else {
		a.relogio.Avancar(passoDoTOTP)
	}
	return a.chamar(pedido{metodo: "POST", caminho: "/auth/mfa",
		corpo: `{"desafio":"` + desafio + `","codigo":"` + a.codigoAgora(email) + `"}`})
}

func (a *ambiente) codigoAgora(email string) string {
	a.t.Helper()
	c, err := codigoTOTP(a.segredos[strings.ToLower(email)], passoTOTP(a.relogio.Agora()))
	if err != nil {
		a.t.Fatal(err)
	}
	return c
}
