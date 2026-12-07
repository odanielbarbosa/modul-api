package plataforma

import (
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// Regras da senha, iguais às do Java (Senha.java): ao menos 8 caracteres e no máximo 72 BYTES, porque o BCrypt só
// usa os 72 primeiros.
const (
	TamanhoMinimoDaSenha        = 8
	TamanhoMaximoDaSenhaEmBytes = 72
)

// senhas codifica e confere senhas com BCrypt, custo 10 (o do Spring): os hashes do Java valem aqui e vice-versa.
type senhas struct {
	custo       int
	ficticio    []byte
	gerarUmaVez sync.Once
}

func novasSenhas() *senhas { return &senhas{custo: bcrypt.DefaultCost} }

// codificar gera o hash. A senha já passou pelo limite de bytes.
func (s *senhas) codificar(senha string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(senha), s.custo)
	return string(hash), err
}

// confere compara a senha com o hash. Sem hash (conta inexistente ou inativa) compara com o hash de uma senha que
// ninguém tem: a resposta leva o mesmo tempo de uma senha errada e não revela quem existe.
func (s *senhas) confere(senha, hash string) bool {
	if hash == "" {
		s.gerarUmaVez.Do(func() {
			s.ficticio, _ = bcrypt.GenerateFromPassword([]byte(uuid.NewString()), s.custo)
		})
		_ = bcrypt.CompareHashAndPassword(s.ficticio, []byte(senha))
		return false
	}
	if len(senha) > TamanhoMaximoDaSenhaEmBytes {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(senha)) == nil
}

// exigirNovaSenhaValida: curta → IDENTIDADE_ACESSO.DADOS_INVALIDOS, longa demais também.
func exigirNovaSenhaValida(senha string) error {
	if utf8.RuneCountInString(senha) < TamanhoMinimoDaSenha {
		return erros.Novo(erros.RegraDeNegocio, "IDENTIDADE_ACESSO.DADOS_INVALIDOS",
			"Nova senha deve ter ao menos 8 caracteres.")
	}
	return exigirTamanhoMaximoDaSenha(senha)
}

func exigirTamanhoMaximoDaSenha(senha string) error {
	if len(senha) > TamanhoMaximoDaSenhaEmBytes {
		return erros.Novo(erros.RegraDeNegocio, "IDENTIDADE_ACESSO.DADOS_INVALIDOS",
			"A senha pode ter no máximo 72 caracteres (letras com acento e símbolos contam mais).")
	}
	return nil
}
