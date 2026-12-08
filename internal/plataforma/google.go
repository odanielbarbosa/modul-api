package plataforma

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// URLDasChavesDoGooglePadrao é o endereço das chaves públicas que assinam os ID tokens do Google (RS256).
const URLDasChavesDoGooglePadrao = "https://www.googleapis.com/oauth2/v3/certs"

const (
	intervaloMinimoEntreBuscas = time.Minute
	cacheDasChavesPadrao       = time.Hour
	toleranciaDoRelogio        = 60 * time.Second
)

var (
	errGoogleDesligado = erros.Novo(erros.RegraDeNegocio, "IDENTIDADE_ACESSO.GOOGLE_DESLIGADO",
		"Entrar com o Google não está disponível.")
	errGoogleInvalido = erros.Novo(erros.NaoAutorizado, "IDENTIDADE_ACESSO.GOOGLE_INVALIDO",
		"Não foi possível confirmar a sua conta Google. Tente de novo.")
	errContaNaoEncontrada = erros.Novo(erros.NaoEncontrado, "IDENTIDADE_ACESSO.CONTA_NAO_ENCONTRADA",
		"Não encontramos uma conta no Modul com este e-mail.")
	errAcessoPendente = erros.Novo(erros.Conflito, "IDENTIDADE_ACESSO.ACESSO_PENDENTE",
		"Seu pedido de acesso aguarda o gestor da empresa.")
	errUsuarioInativoGoogle = erros.Novo(erros.AcessoNegado, "IDENTIDADE_ACESSO.USUARIO_INATIVO",
		"Sua conta está inativa. Fale com o gestor da sua empresa.")
	errEmailNaoConfirmado = erros.Novo(erros.AcessoNegado, "IDENTIDADE_ACESSO.EMAIL_NAO_CONFIRMADO",
		"Confirme o seu e-mail pelo link que enviamos ou entre com a sua senha.")
)

// contaGoogle é quem o Google diz que é o dono da credencial (e-mail já verificado pelo Google).
type contaGoogle struct {
	Email string
	Nome  string
}

// buscadorDeChaves traz o JWKS do Google e por quanto tempo vale (0 = sem max-age).
type buscadorDeChaves func(ctx context.Context) ([]byte, time.Duration, error)

// verificadorGoogle confere o ID token do "Entrar com o Google", como o VerificadorGoogleJwks do Java: RS256 por uma
// das chaves do Google (pelo kid), emissor accounts.google.com, audiência = o client id, exp com 60 s de tolerância e
// email_verified. As chaves ficam em memória pelo max-age (1 min a 24 h; 1 h sem ele); kid desconhecido busca de novo,
// no máximo uma vez por minuto; Google fora do ar: segue com as que tem.
type verificadorGoogle struct {
	clientID string
	buscar   buscadorDeChaves
	relogio  relogio.Relogio

	mu         sync.Mutex
	chaves     map[string]*rsa.PublicKey
	validasAte time.Time
	ultima     time.Time
}

func novoVerificadorGoogle(clientID, url string, r relogio.Relogio) *verificadorGoogle {
	if url == "" {
		url = URLDasChavesDoGooglePadrao
	}
	return &verificadorGoogle{clientID: strings.TrimSpace(clientID), buscar: buscarPorHTTP(url), relogio: r}
}

var maxAge = regexp.MustCompile(`max-age=(\d+)`)

func buscarPorHTTP(url string) buscadorDeChaves {
	cliente := &http.Client{Timeout: 5 * time.Second}
	return func(ctx context.Context) ([]byte, time.Duration, error) {
		pedido, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, 0, err
		}
		resposta, err := cliente.Do(pedido)
		if err != nil {
			return nil, 0, err
		}
		defer func() { _ = resposta.Body.Close() }()
		if resposta.StatusCode != http.StatusOK {
			return nil, 0, fmt.Errorf("JWKS do Google respondeu %d", resposta.StatusCode)
		}
		corpo, err := io.ReadAll(io.LimitReader(resposta.Body, 1<<20))
		var validade time.Duration
		if achado := maxAge.FindStringSubmatch(resposta.Header.Get("Cache-Control")); achado != nil {
			segundos, _ := strconv.Atoi(achado[1])
			validade = time.Duration(segundos) * time.Second
		}
		return corpo, validade, err
	}
}

// verificar confere a credencial e devolve a conta.
func (v *verificadorGoogle) verificar(ctx context.Context, credencial string) (contaGoogle, error) {
	if v.clientID == "" {
		return contaGoogle{}, errGoogleDesligado
	}
	if strings.TrimSpace(credencial) == "" {
		return contaGoogle{}, errGoogleInvalido
	}
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(credencial, claims, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("credencial sem kid")
		}
		if chave := v.chave(ctx, kid); chave != nil {
			return chave, nil
		}
		return nil, errors.New("chave do Google desconhecida")
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithAudience(v.clientID), jwt.WithExpirationRequired(),
		jwt.WithLeeway(toleranciaDoRelogio), jwt.WithTimeFunc(v.relogio.Agora))
	if err != nil {
		slog.InfoContext(ctx, "credencial do Google recusada", "erro", err.Error())
		return contaGoogle{}, errGoogleInvalido
	}
	emissor, _ := claims["iss"].(string)
	endereco, _ := claims["email"].(string)
	verificado := claims["email_verified"] == true || claims["email_verified"] == "true"
	if (emissor != "accounts.google.com" && emissor != "https://accounts.google.com") ||
		strings.TrimSpace(endereco) == "" || !verificado {
		return contaGoogle{}, errGoogleInvalido
	}
	normalizado, err := NormalizarEmail(endereco)
	if err != nil {
		return contaGoogle{}, err
	}
	nome, _ := claims["name"].(string)
	return contaGoogle{Email: normalizado, Nome: nome}, nil
}

func (v *verificadorGoogle) chave(ctx context.Context, kid string) *rsa.PublicKey {
	v.mu.Lock()
	defer v.mu.Unlock()
	agora := v.relogio.Agora()
	if chave := v.chaves[kid]; chave != nil && agora.Before(v.validasAte) {
		return chave
	}
	if v.ultima.IsZero() || !agora.Before(v.ultima.Add(intervaloMinimoEntreBuscas)) {
		v.atualizar(ctx, agora)
	}
	return v.chaves[kid]
}

func (v *verificadorGoogle) atualizar(ctx context.Context, agora time.Time) {
	v.ultima = agora
	bruto, validade, err := v.buscar(ctx)
	if err != nil {
		slog.WarnContext(ctx, "não deu para buscar as chaves do Google; seguindo com as que havia", "erro", err.Error())
		return
	}
	var conjunto struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(bruto, &conjunto); err != nil {
		slog.WarnContext(ctx, "JWKS do Google ilegível", "erro", err.Error())
		return
	}
	novas := map[string]*rsa.PublicKey{}
	for _, k := range conjunto.Keys {
		n, errN := base64.RawURLEncoding.DecodeString(k.N)
		e, errE := base64.RawURLEncoding.DecodeString(k.E)
		if k.Kty != "RSA" || k.Kid == "" || errN != nil || errE != nil {
			continue
		}
		novas[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	switch {
	case validade == 0:
		validade = cacheDasChavesPadrao
	case validade < time.Minute:
		validade = time.Minute
	case validade > 24*time.Hour:
		validade = 24 * time.Hour
	}
	v.chaves, v.validasAte = novas, agora.Add(validade)
}

type pedidoDoGoogle struct {
	Credencial string `json:"credencial" validate:"naovazio,max=4096" msg:"naovazio:credencial é obrigatória|max:credencial grande demais"`
}

// entrarComGoogle: entra o usuário ATIVO com o e-mail que o Google verificou, com a mesma resposta e o mesmo cookie
// do login por senha.
func (m *Modulo) entrarComGoogle(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.consumir(ctx, limiteDoLogin, web.IPDoCliente(r)); err != nil {
		return err
	}
	var pedido pedidoDoGoogle
	if err := web.LerJSONDeSessao(r, &pedido); err != nil {
		return err
	}
	conta, err := m.google.verificar(ctx, pedido.Credencial)
	if err != nil {
		return err
	}
	u, existe, err := m.usuarios.buscarPorEmail(ctx, conta.Email)
	if err != nil {
		return err
	}
	if !existe {
		pendente, err := m.pedidoPendenteComEmail(ctx, conta.Email)
		if err != nil {
			return err
		}
		if pendente {
			return errAcessoPendente
		}
		return errContaNaoEncontrada
	}
	if !u.Ativo() {
		return errUsuarioInativoGoogle
	}
	// O Google prova o e-mail de quem clica, não o de quem criou a conta: sem confirmação, quem se cadastrou com o
	// e-mail de outra pessoa receberia essa pessoa na própria empresa.
	if u.EmailConfirmadoEm == 0 {
		return errEmailNaoConfirmado
	}
	if !u.Operador() {
		ativa, err := m.empresas.ativa(ctx, u.Empresa())
		if err != nil {
			return err
		}
		if !ativa {
			return errEmpresaInativa
		}
	}
	if err := m.usuarios.registrarAcesso(ctx, u.ID, m.relogio.Agora()); err != nil {
		return err
	}
	token, sessao, err := m.iniciarSessao(ctx, u)
	if err != nil {
		return err
	}
	m.escreverCookie(w, sessao)
	return web.JSON(w, http.StatusOK, doToken(token))
}
