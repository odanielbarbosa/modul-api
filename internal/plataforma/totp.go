package plataforma

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // G505: o TOTP (RFC 6238) dos aplicativos autenticadores é HMAC-SHA1
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// TOTP (RFC 6238) dos aplicativos autenticadores (Google Authenticator, Microsoft Authenticator, 1Password...):
// HMAC-SHA1, passo de 30 s, 6 dígitos. Aceita um passo antes e um depois (relógio do celular adiantado ou atrasado).
const (
	passoDoTOTP     = 30 * time.Second
	digitosDoTOTP   = 6
	toleranciaTOTP  = 1
	bytesDoSegredo  = 20 // 160 bits, o tamanho da saída do SHA-1 (RFC 4226)
	emissorDoTOTP   = "ModulAI"
	moduloDoCodigo  = 1_000_000
	formatoDoCodigo = "%06d"
)

var base32SemPreenchimento = base32.StdEncoding.WithPadding(base32.NoPadding)

// novoSegredoTOTP gera o segredo, já em base32 (o que o aplicativo recebe).
func novoSegredoTOTP() string {
	b := make([]byte, bytesDoSegredo)
	_, _ = rand.Read(b)
	return base32SemPreenchimento.EncodeToString(b)
}

// passoTOTP é o contador do instante (segundos desde 1970 divididos pelo passo).
func passoTOTP(t time.Time) int64 { return t.Unix() / int64(passoDoTOTP/time.Second) }

// codigoTOTP é o código de 6 dígitos de um passo (RFC 4226, truncamento dinâmico).
func codigoTOTP(segredo string, passo int64) (string, error) {
	chave, err := base32SemPreenchimento.DecodeString(strings.ToUpper(segredo))
	if err != nil {
		return "", err
	}
	var contador [8]byte
	binary.BigEndian.PutUint64(contador[:], uint64(passo)) //nolint:gosec // G115: passo é sempre positivo
	mac := hmac.New(sha1.New, chave)
	mac.Write(contador[:])
	soma := mac.Sum(nil)
	desloc := soma[len(soma)-1] & 0x0f
	n := binary.BigEndian.Uint32(soma[desloc:desloc+4]) & 0x7fffffff
	return fmt.Sprintf(formatoDoCodigo, n%moduloDoCodigo), nil
}

// conferirTOTP devolve o passo em que o código confere (dentro da tolerância), ou falso. Compara em tempo constante.
func conferirTOTP(segredo, codigo string, agora time.Time) (int64, bool) {
	if len(codigo) != digitosDoTOTP {
		return 0, false
	}
	atual := passoTOTP(agora)
	achado, ok := int64(0), false
	for d := -toleranciaTOTP; d <= toleranciaTOTP; d++ {
		esperado, err := codigoTOTP(segredo, atual+int64(d))
		if err != nil {
			return 0, false
		}
		if hmac.Equal([]byte(esperado), []byte(codigo)) && !ok {
			achado, ok = atual+int64(d), true
		}
	}
	return achado, ok
}

// uriDoTOTP é o otpauth:// que o QR code carrega.
func uriDoTOTP(segredo, email string) string {
	rotulo := url.PathEscape(emissorDoTOTP + ":" + email)
	q := url.Values{}
	q.Set("secret", segredo)
	q.Set("issuer", emissorDoTOTP)
	q.Set("algorithm", "SHA1")
	q.Set("digits", fmt.Sprint(digitosDoTOTP))
	q.Set("period", fmt.Sprint(int(passoDoTOTP/time.Second)))
	return "otpauth://totp/" + rotulo + "?" + q.Encode()
}
