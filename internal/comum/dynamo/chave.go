package dynamo

import (
	"strconv"
	"strings"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Nomes dos atributos de chave, iguais em todas as tabelas.
const (
	PK = "PK"
	SK = "SK"
	// ExpiraEm é o atributo de TTL (segundos desde 1970). Itens vencidos somem sozinhos na AWS; as leituras
	// também os ignoram, porque o DynamoDB Local pode não apagá-los.
	ExpiraEm = "expiraEm"
)

// separador das partes de uma chave.
const separador = "#"

// prefixoDaEmpresa é o começo de toda chave de dado de cliente. Só este arquivo escreve esse texto (teste de
// arquitetura): assim nenhuma chave de dado de cliente nasce sem a empresa da requisição.
const prefixoDaEmpresa = "EMPRESA" + separador

// DaEmpresa monta uma chave de dado de cliente: EMPRESA#<id>#<partes...>. Sem a empresa não há chave: é o que
// substitui o RLS do Postgres.
func DaEmpresa(e tenant.EmpresaID, partes ...string) string {
	if !e.Valida() {
		panic("dynamo: chave de dado de cliente sem empresa")
	}
	if len(partes) == 0 {
		return prefixoDaEmpresa + e.String()
	}
	return prefixoDaEmpresa + e.String() + separador + strings.Join(partes, separador)
}

// Global monta uma chave que não pertence a uma empresa (ex.: USUARIO#<id>, EMAIL#<email>, TRAVA#<nome>).
// O primeiro elemento é o tipo do item e nunca pode ser "EMPRESA".
func Global(tipo string, partes ...string) string {
	if tipo == "" || tipo+separador == prefixoDaEmpresa {
		panic("dynamo: chave global com tipo inválido: " + tipo)
	}
	if len(partes) == 0 {
		return tipo
	}
	return tipo + separador + strings.Join(partes, separador)
}

// Indice devolve os nomes do índice secundário n (GSI1, GSI2...) e dos atributos de chave dele.
func Indice(n int) (nome, pk, sk string) {
	nome = "GSI" + strconv.Itoa(n)
	return nome, nome + "PK", nome + "SK"
}
