// Package tenant define a empresa da requisição. Substitui o RLS do Postgres: a empresa só nasce do token
// (DoToken, chamado só pelo pacote auth), do cadastro do próprio usuário (DoCadastro, só no módulo plataforma) ou
// de uma decisão explícita do operador (ParaOperador), e as chaves do
// DynamoDB só se montam a partir dela. O teste de arquitetura garante quem pode chamar cada construtor.
package tenant

import (
	"context"

	"github.com/google/uuid"
)

// EmpresaID é a empresa (tenant). O valor zero não é uma empresa: não há como montar uma chave com ele.
type EmpresaID struct {
	id uuid.UUID
}

// DoToken é a empresa que veio do token. Só o pacote auth chama (teste de arquitetura).
func DoToken(id uuid.UUID) EmpresaID { return EmpresaID{id: id} }

// ParaOperador é a empresa que o operador da plataforma escolheu agir sobre (ex.: ?empresaId= numa rota do operador).
// Só em rota de operador, depois de conferir que o usuário é operador.
func ParaOperador(id uuid.UUID) EmpresaID { return EmpresaID{id: id} }

// DoCadastro é a empresa gravada no cadastro de um usuário, de uma sessão ou de um convite, lida pelo módulo
// plataforma (dono desses cadastros) antes de existir token: login, refresh, setup. Só o pacote plataforma chama
// (teste de arquitetura).
func DoCadastro(id uuid.UUID) EmpresaID { return EmpresaID{id: id} }

// DaRotina é a empresa sobre a qual uma rotina de fundo (sem requisição: aviso diário, conferência noturna,
// consumidor da fila) age, lida de um índice ou de uma mensagem do próprio módulo. Nunca em handler HTTP: lá a
// empresa vem do token.
func DaRotina(id uuid.UUID) EmpresaID { return EmpresaID{id: id} }

// Valida diz se é uma empresa de verdade (não o valor zero).
func (e EmpresaID) Valida() bool { return e.id != uuid.Nil }

// UUID devolve o id.
func (e EmpresaID) UUID() uuid.UUID { return e.id }

func (e EmpresaID) String() string { return e.id.String() }

type chave struct{}

// NoContexto guarda a empresa da requisição.
func NoContexto(ctx context.Context, e EmpresaID) context.Context {
	return context.WithValue(ctx, chave{}, e)
}

// DoContexto lê a empresa da requisição. Falso para rota pública ou operador sem empresa.
func DoContexto(ctx context.Context) (EmpresaID, bool) {
	e, ok := ctx.Value(chave{}).(EmpresaID)
	return e, ok && e.Valida()
}
