// Package api é a porta do módulo auditoria para os outros módulos (no Java, a TrilhaDeAuditoria do shared, que a
// captura automática do Hibernate chamava a cada INSERT/UPDATE/DELETE de entidade auditável, e a AuditoriaApi de
// leitura).
//
// Gravar: quem muda uma entidade auditável monta o Registro (DoRequest, com as Alteracoes de Criacao, Diferenca ou
// Exclusao) e põe Trilha.Itens na MESMA transação da mudança: rollback desfaz o registro junto, e uma falha ao gravar
// o registro falha a operação, como no Java.
//
//	reg := auditoriaapi.DoRequest(ctx, empresa, agora, "gestaofinanceira", "lancamento", id,
//		auditoriaapi.Alterou, auditoriaapi.Diferenca(antes, depois))
//	t.itens = append(t.itens, m.trilha.Itens(reg)...)
//
// Ler: Leitura (a tela Atividade da empresa e o Console de operação), sempre com a empresa de quem chama.
//
// Quem implementa é o módulo auditoria; o main entrega a implementação a quem precisa. Sem ela, Desligada (não grava,
// como a TrilhaDeAuditoriaDesligada do Java).
package api

import (
	"context"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Acao gravada na trilha.
type Acao string

// Ações, as do Java.
const (
	Criou   Acao = "CRIOU"
	Alterou Acao = "ALTEROU"
	Excluiu Acao = "EXCLUIU"
)

// Alteracao é o valor de um campo antes e depois (nil = não havia / deixou de haver). Vai para o JSON como
// [antes, depois].
type Alteracao struct {
	Antes, Depois any
}

// Registro é uma mudança numa entidade de uma empresa.
type Registro struct {
	Empresa tenant.EmpresaID
	Quando  time.Time
	// UsuarioID de quem mudou; uuid.Nil = sem usuário (cadastro público, rotina, seed).
	UsuarioID uuid.UUID
	// Operador: quem mudou é o operador da plataforma (não pertence à empresa).
	Operador bool
	// Modulo é o schema do Java dono da tabela (ex.: gestaofinanceira); Entidade, a tabela (ex.: lancamento).
	Modulo, Entidade, EntidadeID string
	Acao                         Acao
	// Alteracoes campo → antes/depois. Os valores sensíveis já saem protegidos de DoRequest (Proteger).
	Alteracoes map[string]Alteracao
	RequestID  string
}

// DoRequest é o registro feito agora pelo usuário da requisição (ou sem usuário, fora de requisição), com o
// requestId do log. Aplica a lista central de campos sensíveis (Proteger). Igual ao RegistroDeAuditoria.doRequestAtual.
func DoRequest(ctx context.Context, empresa tenant.EmpresaID, quando time.Time, modulo, entidade, entidadeID string,
	acao Acao, alteracoes map[string]Alteracao) Registro {
	r := Registro{
		Empresa: empresa, Quando: quando, Modulo: modulo, Entidade: entidade, EntidadeID: entidadeID, Acao: acao,
		Alteracoes: map[string]Alteracao{}, RequestID: logs.Campo(ctx, logs.RequestID),
	}
	if u, ok := auth.UsuarioDoContexto(ctx); ok {
		r.UsuarioID, r.Operador = u.ID, u.Operador()
	}
	for campo, a := range alteracoes {
		r.Alteracoes[campo] = Alteracao{Antes: Proteger(campo, a.Antes), Depois: Proteger(campo, a.Depois)}
	}
	return r
}

// Vazio diz se o registro de uma alteração não tem o que mostrar (UPDATE em que nada do que importa mudou): o Java
// não grava esse.
func (r Registro) Vazio() bool { return r.Acao == Alterou && len(r.Alteracoes) == 0 }

// Trilha grava a trilha de auditoria.
type Trilha interface {
	// Itens devolve o que gravar os registros, para entrar na transação de quem muda (um item por registro). Pula
	// os registros sem empresa e as alterações vazias (Registro.Vazio). Desligada devolve nada.
	Itens(registros ...Registro) ([]types.TransactWriteItem, error)
}

// Desligada não grava (sem o módulo auditoria, não há onde).
type Desligada struct{}

// Itens não devolve nada.
func (Desligada) Itens(...Registro) ([]types.TransactWriteItem, error) { return nil, nil }

// Filtro da listagem (tudo opcional; zero = qualquer um).
type Filtro struct {
	UsuarioID uuid.UUID
	// Entidade é a tabela (ex.: lancamento).
	Entidade string
	Acao     Acao
	// De (inclusive) e Ate (exclusive).
	De, Ate time.Time
}

// RegistroAuditado é um registro lido da trilha.
type RegistroAuditado struct {
	ID         uuid.UUID
	Quando     time.Time
	UsuarioID  uuid.UUID
	Operador   bool
	Modulo     string
	Entidade   string
	EntidadeID string
	Acao       Acao
	// Campos alterados, em ordem alfabética (o que a lista mostra; os valores ficam em Alteracoes, só no Buscar).
	Campos     []string
	Alteracoes map[string]Alteracao
	RequestID  string
}

// Pagina de registros (pagina começa em 0).
type Pagina struct {
	Itens      []RegistroAuditado
	TotalItens int64
}

// Leitura lê a trilha de uma empresa (quem chama já decidiu que pode ver).
type Leitura interface {
	// Listar devolve a página dos registros da empresa que passam no filtro, por quando (mais recente primeiro com
	// decrescente), sem os valores das alterações.
	Listar(ctx context.Context, empresa tenant.EmpresaID, f Filtro, pagina, tamanho int, decrescente bool) (Pagina, error)
	// Buscar devolve um registro da empresa, com as alterações; de outra empresa (ou inexistente) = falso.
	Buscar(ctx context.Context, empresa tenant.EmpresaID, id uuid.UUID) (RegistroAuditado, bool, error)
}
