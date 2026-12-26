// Package auth emite e valida o JWT, compatível com o do backend em Java (jjwt, HMAC): o mesmo segredo, os mesmos
// claims e a mesma escolha de algoritmo pelo tamanho da chave. Um token emitido por um vale no outro, o que deixa
// a virada sem derrubar ninguém.
//
// Claims: sub (id do usuário), tipo (MEMBRO | OPERADOR), empresaId (só do membro), acessos, ver (versão do usuário
// na emissão), senhaProvisoria (só quando verdadeira), escopo (só na sessão restrita, ver escopo.go), iat e exp. Token
// sem tipo é de membro.
package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Tipos de usuário.
const (
	TipoMembro   = "MEMBRO"
	TipoOperador = "OPERADOR"
)

// Usuario é quem fez a requisição, como veio no token.
type Usuario struct {
	ID uuid.UUID
	// Empresa do membro; inválida (valor zero) para o operador da plataforma.
	Empresa         tenant.EmpresaID
	Acessos         map[string]bool
	Versao          *int64
	SenhaProvisoria bool
	// Escopo da sessão restrita (EscopoComercial); vazio = a sessão inteira.
	Escopo string
}

// Operador diz se é o operador da plataforma (sem empresa).
func (u Usuario) Operador() bool { return !u.Empresa.Valida() }

// Tem diz se o usuário tem o acesso.
func (u Usuario) Tem(acesso string) bool { return u.Acessos[acesso] }

// DadosDoToken é o que vai num token novo.
type DadosDoToken struct {
	UsuarioID uuid.UUID
	// Empresa do membro; uuid.Nil para o operador.
	EmpresaID       uuid.UUID
	Acessos         []string
	Versao          *int64
	SenhaProvisoria bool
	// Escopo da sessão restrita (EscopoComercial); vazio = a sessão inteira.
	Escopo string
}

// TokenEmitido é a resposta do login.
type TokenEmitido struct {
	Token           string
	Tipo            string
	ExpiraEm        time.Time
	SenhaProvisoria bool
}

// Emissor emite e valida tokens.
type Emissor struct {
	chave     []byte
	metodo    jwt.SigningMethod
	expiracao time.Duration
	relogio   relogio.Relogio
}

// NovoEmissor cria o emissor. O segredo precisa de pelo menos 32 bytes, como no jjwt.
func NovoEmissor(segredo string, expiracao time.Duration, r relogio.Relogio) (*Emissor, error) {
	chave := []byte(segredo)
	if len(chave) < 32 {
		return nil, errors.New("segredo do JWT com menos de 256 bits")
	}
	return &Emissor{chave: chave, metodo: metodoPelaChave(chave), expiracao: expiracao, relogio: r}, nil
}

// metodoPelaChave repete a escolha do jjwt (Keys.hmacShaKeyFor + signWith): o maior HS que o tamanho da chave
// permite.
func metodoPelaChave(chave []byte) jwt.SigningMethod {
	switch bits := len(chave) * 8; {
	case bits >= 512:
		return jwt.SigningMethodHS512
	case bits >= 384:
		return jwt.SigningMethodHS384
	default:
		return jwt.SigningMethodHS256
	}
}

// Emitir cria um token.
func (e *Emissor) Emitir(d DadosDoToken) (TokenEmitido, error) {
	agora := e.relogio.Agora()
	expira := agora.Add(e.expiracao)
	acessos := d.Acessos
	if acessos == nil {
		acessos = []string{}
	}
	claims := jwt.MapClaims{
		"sub":     d.UsuarioID.String(),
		"acessos": acessos,
		"iat":     agora.Unix(),
		"exp":     expira.Unix(),
	}
	if d.EmpresaID == uuid.Nil {
		claims["tipo"] = TipoOperador
	} else {
		claims["tipo"] = TipoMembro
		claims["empresaId"] = d.EmpresaID.String()
	}
	if d.Versao != nil {
		claims["ver"] = *d.Versao
	}
	if d.SenhaProvisoria {
		claims["senhaProvisoria"] = true
	}
	if d.Escopo != "" {
		claims["escopo"] = d.Escopo
	}
	token := jwt.NewWithClaims(e.metodo, claims)
	delete(token.Header, "typ") // o jjwt não põe "typ"
	assinado, err := token.SignedString(e.chave)
	if err != nil {
		return TokenEmitido{}, err
	}
	return TokenEmitido{Token: assinado, Tipo: "Bearer", ExpiraEm: expira, SenhaProvisoria: d.SenhaProvisoria}, nil
}

// Autenticar valida o token e devolve o usuário. Falso para token inválido, expirado, adulterado ou incoerente
// (operador com empresa, membro sem empresa).
func (e *Emissor) Autenticar(token string) (Usuario, bool) {
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(token, claims, func(*jwt.Token) (any, error) { return e.chave, nil },
		jwt.WithValidMethods([]string{"HS256", "HS384", "HS512"}),
		jwt.WithTimeFunc(e.relogio.Agora),
		jwt.WithExpirationRequired())
	if err != nil {
		return Usuario{}, false
	}
	sub, _ := claims["sub"].(string)
	id, err := uuid.Parse(sub)
	if err != nil {
		return Usuario{}, false
	}
	operador := claims["tipo"] == TipoOperador
	empresaTexto, temEmpresa := claims["empresaId"].(string)
	if operador == temEmpresa {
		return Usuario{}, false
	}
	u := Usuario{ID: id, Acessos: map[string]bool{}}
	if !operador {
		empresa, err := uuid.Parse(empresaTexto)
		if err != nil || empresa == uuid.Nil {
			return Usuario{}, false
		}
		u.Empresa = tenant.DoToken(empresa)
	}
	if lista, ok := claims["acessos"].([]any); ok {
		for _, a := range lista {
			if s, ok := a.(string); ok {
				u.Acessos[s] = true
			}
		}
	}
	if v, ok := claims["ver"].(float64); ok {
		versao := int64(v)
		u.Versao = &versao
	}
	u.SenhaProvisoria = claims["senhaProvisoria"] == true
	if escopo, tem := claims["escopo"]; tem {
		texto, ok := escopo.(string)
		if !ok || texto == "" {
			return Usuario{}, false
		}
		u.Escopo = texto
	}
	return u, true
}
