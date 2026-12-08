package api

import (
	"bytes"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// Controle são os campos que não são "o que mudou" (os do Java: id, empresa, criado/atualizado em/por, versão).
var Controle = []string{"id", "empresaId", "criadoEm", "atualizadoEm", "criadoPor", "atualizadoPor", "versao"}

// Criacao são as alterações de uma entidade criada: todo campo com valor, de nada para o valor.
//
// A entidade vai pelo JSON dela (struct com tags json, ou mapa): os nomes de campo são os do JSON, que seguem os do
// Java. Campos de Controle e valores nulos ficam de fora.
func Criacao(depois any) map[string]Alteracao {
	return Diferenca(nil, depois)
}

// Exclusao são as alterações de uma entidade excluída: todo campo com valor, do valor para nada.
func Exclusao(antes any) map[string]Alteracao {
	return Diferenca(antes, nil)
}

// Diferenca são os campos que mudaram entre antes e depois (nil = a entidade não existia / deixou de existir), como a
// captura automática do Java: só o que mudou, sem os campos de Controle.
func Diferenca(antes, depois any) map[string]Alteracao {
	a, d := campos(antes), campos(depois)
	alteracoes := map[string]Alteracao{}
	for nome := range uniao(a, d) {
		if slices.Contains(Controle, nome) {
			continue
		}
		va, vd := a[nome], d[nome]
		if va == nil && vd == nil || reflect.DeepEqual(va, vd) {
			continue
		}
		alteracoes[nome] = Alteracao{Antes: va, Depois: vd}
	}
	return alteracoes
}

// campos lê a entidade pelo JSON dela. Números ficam como json.Number (10.50 continua 10.50).
func campos(v any) map[string]any {
	if v == nil {
		return nil
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && rv.IsNil() {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var m map[string]any
	if dec.Decode(&m) != nil {
		return nil
	}
	return m
}

func uniao(a, b map[string]any) map[string]struct{} {
	nomes := map[string]struct{}{}
	for k := range a {
		nomes[k] = struct{}{}
	}
	for k := range b {
		nomes[k] = struct{}{}
	}
	return nomes
}

// Omitido é o valor que um campo secreto mostra na trilha.
const Omitido = "[omitido]"

// Palavras que tornam o campo secreto (CamposSensiveis.OMITIDOS do Java).
var omitidos = []string{"senha", "hash", "token", "pin", "segredo", "secret", "password", "chave"}

var (
	quebraDePalavra = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	separadores     = regexp.MustCompile(`[_\-.\s]+`)
)

// palavras quebra o nome do campo: senhaHash → [senha hash]; refresh_token → [refresh token].
func palavras(campo string) []string {
	var r []string
	for _, p := range separadores.Split(quebraDePalavra.ReplaceAllString(campo, "$1 $2"), -1) {
		if p = strings.TrimSpace(p); p != "" {
			r = append(r, strings.ToLower(p))
		}
	}
	return r
}

func temPalavra(campo string, lista ...string) bool {
	for _, p := range palavras(campo) {
		if slices.Contains(lista, p) {
			return true
		}
	}
	return false
}

// Proteger é o valor como pode ir para a trilha (CamposSensiveis.proteger do Java): senha, hash, token, PIN... viram
// Omitido; e-mail e CPF/CNPJ saem mascarados. Nulo e booleano continuam como estão.
func Proteger(campo string, valor any) any {
	if valor == nil {
		return nil
	}
	if _, ok := valor.(bool); ok {
		return valor
	}
	if temPalavra(campo, omitidos...) {
		return Omitido
	}
	if texto, ok := valor.(string); ok {
		if temPalavra(campo, "email") {
			return MascararEmail(texto)
		}
		if temPalavra(campo, "cpf", "cnpj", "documento") {
			return MascararDocumento(texto)
		}
	}
	return valor
}

// MascararEmail mascara o e-mail: daniel@acme.com → d***@acme.com; sem @ → ***; vazio → "" (Mascara.email do Java).
func MascararEmail(email string) string {
	limpo := strings.TrimSpace(email)
	if limpo == "" {
		return ""
	}
	arroba := strings.IndexByte(limpo, '@')
	if arroba <= 0 {
		return "***"
	}
	primeiro := []rune(limpo)[0]
	return string(primeiro) + "***" + limpo[arroba:]
}

// MascararDocumento mascara o CPF/CNPJ, com os 3 primeiros e os 2 últimos dígitos (12345678909 → 123******09).
func MascararDocumento(documento string) string {
	var digitos []byte
	for i := 0; i < len(documento); i++ {
		if c := documento[i]; c >= '0' && c <= '9' {
			digitos = append(digitos, c)
		}
	}
	if len(digitos) <= 5 {
		return strings.Repeat("*", len(digitos))
	}
	return string(digitos[:3]) + strings.Repeat("*", len(digitos)-5) + string(digitos[len(digitos)-2:])
}
