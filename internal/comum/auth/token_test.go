package auth

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

const segredo64 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" // 512 bits

func novoEmissor(t *testing.T, segredo string) (*Emissor, *relogio.Fixo) {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	e, err := NovoEmissor(segredo, 15*time.Minute, r)
	if err != nil {
		t.Fatal(err)
	}
	return e, r
}

func cabecalho(t *testing.T, token string) map[string]any {
	t.Helper()
	parte, _, _ := strings.Cut(token, ".")
	bruto, err := base64.RawURLEncoding.DecodeString(parte)
	if err != nil {
		t.Fatal(err)
	}
	var h map[string]any
	if err := json.Unmarshal(bruto, &h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestMembroIdaEVolta(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	usuario, empresa := uuid.New(), uuid.New()
	versao := int64(7)
	emitido, err := e.Emitir(DadosDoToken{UsuarioID: usuario, EmpresaID: empresa, Acessos: []string{"EMPRESAS_EDITAR"}, Versao: &versao})
	if err != nil {
		t.Fatal(err)
	}
	if emitido.Tipo != "Bearer" {
		t.Errorf("tipo = %q", emitido.Tipo)
	}
	u, ok := e.Autenticar(emitido.Token)
	if !ok {
		t.Fatal("token recém-emitido recusado")
	}
	if u.ID != usuario || u.Empresa.UUID() != empresa || u.Operador() || !u.Tem("EMPRESAS_EDITAR") || u.Tem("OUTRO") {
		t.Errorf("usuário errado: %+v", u)
	}
	if u.Versao == nil || *u.Versao != 7 {
		t.Errorf("versão = %v", u.Versao)
	}
	if u.SenhaProvisoria {
		t.Error("senha provisória sem ter pedido")
	}
}

func TestOperadorNaoTemEmpresa(t *testing.T) {
	e, _ := novoEmissor(t, segredo64)
	emitido, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), SenhaProvisoria: true})
	u, ok := e.Autenticar(emitido.Token)
	if !ok || !u.Operador() || !u.SenhaProvisoria || u.Versao != nil {
		t.Fatalf("operador errado: ok=%v %+v", ok, u)
	}
}

func TestAlgoritmoPeloTamanhoDaChaveComoNoJjwt(t *testing.T) {
	casos := map[string]string{
		strings.Repeat("a", 32): "HS256",
		strings.Repeat("a", 48): "HS384",
		strings.Repeat("a", 64): "HS512",
		strings.Repeat("a", 90): "HS512",
	}
	for segredo, esperado := range casos {
		e, _ := novoEmissor(t, segredo)
		emitido, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New()})
		h := cabecalho(t, emitido.Token)
		if h["alg"] != esperado {
			t.Errorf("chave de %d bytes: alg = %v, esperado %s", len(segredo), h["alg"], esperado)
		}
		if _, tem := h["typ"]; tem {
			t.Error("o jjwt não põe typ no cabeçalho")
		}
	}
}

func TestSegredoCurtoRecusado(t *testing.T) {
	if _, err := NovoEmissor(strings.Repeat("a", 31), time.Minute, relogio.Sistema{}); err == nil {
		t.Fatal("aceitou segredo com menos de 256 bits")
	}
}

// Token montado à mão no formato do jjwt (claims do JwtTokenProvider do Java, sem typ): precisa valer aqui.
func TestAceitaTokenNoFormatoDoJava(t *testing.T) {
	e, r := novoEmissor(t, segredo64)
	usuario, empresa := uuid.New(), uuid.New()
	claims := jwt.MapClaims{
		"sub": usuario.String(), "tipo": "MEMBRO", "empresaId": empresa.String(), "ver": 3,
		"acessos": []string{"A", "B"}, "iat": r.Agora().Unix(), "exp": r.Agora().Add(time.Minute).Unix(),
	}
	tk := jwt.NewWithClaims(jwt.SigningMethodHS512, claims)
	delete(tk.Header, "typ")
	assinado, err := tk.SignedString([]byte(segredo64))
	if err != nil {
		t.Fatal(err)
	}
	u, ok := e.Autenticar(assinado)
	if !ok || u.Empresa.UUID() != empresa || !u.Tem("B") || *u.Versao != 3 {
		t.Fatalf("token do Java recusado ou lido errado: ok=%v %+v", ok, u)
	}

	// Token antigo, sem "tipo": é de membro.
	delete(claims, "tipo")
	assinado, _ = jwt.NewWithClaims(jwt.SigningMethodHS512, claims).SignedString([]byte(segredo64))
	if u, ok := e.Autenticar(assinado); !ok || u.Operador() {
		t.Fatal("token sem tipo deveria ser de membro")
	}
}

func TestRecusaTokensInvalidos(t *testing.T) {
	e, r := novoEmissor(t, segredo64)
	valido, _ := e.Emitir(DadosDoToken{UsuarioID: uuid.New(), EmpresaID: uuid.New()})

	assinar := func(claims jwt.MapClaims, metodo jwt.SigningMethod, chave any) string {
		s, err := jwt.NewWithClaims(metodo, claims).SignedString(chave)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	base := func() jwt.MapClaims {
		return jwt.MapClaims{"sub": uuid.NewString(), "exp": r.Agora().Add(time.Minute).Unix()}
	}
	operadorComEmpresa := base()
	operadorComEmpresa["tipo"], operadorComEmpresa["empresaId"] = "OPERADOR", uuid.NewString()
	membroSemEmpresa := base()
	membroSemEmpresa["tipo"] = "MEMBRO"
	semExp := jwt.MapClaims{"sub": uuid.NewString(), "empresaId": uuid.NewString()}
	subInvalido := base()
	subInvalido["sub"], subInvalido["empresaId"] = "não-é-uuid", uuid.NewString()

	casos := map[string]string{
		"adulterado":           adulterarAssinatura(valido.Token),
		"outra chave":          assinar(base(), jwt.SigningMethodHS512, []byte(strings.Repeat("z", 64))),
		"alg none":             assinar(base(), jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType),
		"operador com empresa": assinar(operadorComEmpresa, jwt.SigningMethodHS512, []byte(segredo64)),
		"membro sem empresa":   assinar(membroSemEmpresa, jwt.SigningMethodHS512, []byte(segredo64)),
		"sem exp":              assinar(semExp, jwt.SigningMethodHS512, []byte(segredo64)),
		"sub inválido":         assinar(subInvalido, jwt.SigningMethodHS512, []byte(segredo64)),
		"lixo":                 "abc.def.ghi",
	}
	for nome, token := range casos {
		if _, ok := e.Autenticar(token); ok {
			t.Errorf("%s: aceitou", nome)
		}
	}

	r.Avancar(16 * time.Minute)
	if _, ok := e.Autenticar(valido.Token); ok {
		t.Error("aceitou token expirado")
	}
}

// adulterarAssinatura troca o 1º caractere da assinatura (todos os 6 bits dele contam). Trocar os últimos não servia:
// o último caractere do base64 sem padding tem bits que a decodificação ignora, e de vez em quando o token adulterado
// decodificava igual ao original (o teste falhava ao acaso).
func adulterarAssinatura(token string) string {
	i := strings.LastIndex(token, ".") + 1
	troca := "A"
	if token[i] == 'A' {
		troca = "B"
	}
	return token[:i] + troca + token[i+1:]
}
