// Package visita guarda, no navegador de quem aceitou os cookies de medição, quem é o visitante e de que link ele veio
// (o primeiro e o último), para o cadastro feito dias depois ainda saber a origem. São cookies do servidor: o Safari
// apaga em 7 dias o que o JavaScript grava, e o iPhone é boa parte de quem vem do Instagram.
package visita

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	cookieDoVisitante = "modul_visitante"
	cookieDoPrimeiro  = "modul_primeiro_toque"
	cookieDoUltimo    = "modul_ultimo_toque"
	duracao           = 90 * 24 * time.Hour
	maximoDoTexto     = 100
	maximoDoClique    = 255
	maximoDoCookie    = 3500
)

// Toque é uma chegada pelo link de uma campanha: os utm_* e os identificadores de clique da Meta e do Google.
type Toque struct {
	Fonte    string `json:"fonte,omitempty"`
	Midia    string `json:"midia,omitempty"`
	Campanha string `json:"campanha,omitempty"`
	Termo    string `json:"termo,omitempty"`
	Conteudo string `json:"conteudo,omitempty"`
	Gclid    string `json:"gclid,omitempty"`
	Fbclid   string `json:"fbclid,omitempty"`
	// Em: quando chegou, em milissegundos.
	Em int64 `json:"em,omitempty"`
}

// Limpo apara e corta os textos; nil se não diz nada da origem.
func (t *Toque) Limpo() *Toque {
	if t == nil {
		return nil
	}
	c := Toque{Fonte: curto(t.Fonte, maximoDoTexto), Midia: curto(t.Midia, maximoDoTexto),
		Campanha: curto(t.Campanha, maximoDoTexto), Termo: curto(t.Termo, maximoDoTexto),
		Conteudo: curto(t.Conteudo, maximoDoTexto), Gclid: curto(t.Gclid, maximoDoClique),
		Fbclid: curto(t.Fbclid, maximoDoClique)}
	if c == (Toque{}) {
		return nil
	}
	c.Em = t.Em
	return &c
}

func curto(s string, maximo int) string {
	letras := []rune(strings.Join(strings.Fields(s), " "))
	return string(letras[:min(len(letras), maximo)])
}

// Visitante é o que os cookies dizem; vazio = não aceitou, é a primeira visita ou os cookies venceram.
type Visitante struct {
	ID               string
	Primeiro, Ultimo *Toque
}

// Ler os cookies. Eles vêm do navegador: o que não tem o formato certo é ignorado.
func Ler(r *http.Request) Visitante {
	var v Visitante
	if c, err := r.Cookie(cookieDoVisitante); err == nil {
		if id, err := uuid.Parse(c.Value); err == nil {
			v.ID = id.String()
		}
	}
	v.Primeiro, v.Ultimo = lerToque(r, cookieDoPrimeiro), lerToque(r, cookieDoUltimo)
	return v
}

func lerToque(r *http.Request, nome string) *Toque {
	c, err := r.Cookie(nome)
	if err != nil {
		return nil
	}
	texto, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return nil
	}
	var t Toque
	if json.Unmarshal(texto, &t) != nil {
		return nil
	}
	return t.Limpo()
}

// Registrar grava a visita de quem aceitou: cria o visitante se não há, nunca troca o primeiro toque e atualiza o
// último quando o link traz origem.
func Registrar(w http.ResponseWriter, v Visitante, toque *Toque, seguro bool) Visitante {
	if v.ID == "" {
		v.ID = uuid.NewString()
		gravar(w, cookieDoVisitante, v.ID, seguro)
	}
	if toque = toque.Limpo(); toque == nil {
		return v
	}
	texto, err := json.Marshal(toque)
	valor := base64.RawURLEncoding.EncodeToString(texto)
	if err != nil || len(valor) > maximoDoCookie {
		return v
	}
	if v.Primeiro == nil {
		v.Primeiro = toque
		gravar(w, cookieDoPrimeiro, valor, seguro)
	}
	v.Ultimo = toque
	gravar(w, cookieDoUltimo, valor, seguro)
	return v
}

// Esquecer apaga os cookies de quem recusou ou voltou atrás.
func Esquecer(w http.ResponseWriter, r *http.Request, seguro bool) {
	for _, nome := range []string{cookieDoVisitante, cookieDoPrimeiro, cookieDoUltimo} {
		if _, err := r.Cookie(nome); err == nil {
			c := cookie(nome, "", seguro) //nolint:gosec // G124: os atributos são postos em cookie()
			c.MaxAge = -1
			http.SetCookie(w, c)
		}
	}
}

func gravar(w http.ResponseWriter, nome, valor string, seguro bool) {
	c := cookie(nome, valor, seguro) //nolint:gosec // G124: os atributos são postos em cookie()
	c.MaxAge = int(duracao.Seconds())
	http.SetCookie(w, c)
}

func cookie(nome, valor string, seguro bool) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // G124: Secure configurável (false só em dev sem https)
		Name: nome, Value: valor, Path: "/", HttpOnly: true, Secure: seguro, SameSite: http.SameSiteLaxMode}
}
