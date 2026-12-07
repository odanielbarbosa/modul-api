// Package comum reúne a tabela de uso comum: idempotência, travas das rotinas, fila de tarefas e limites de
// tentativas. Fica numa tabela só, separada dos dados de negócio.
package comum

import "github.com/odanielbarbosa/modul-api/internal/comum/dynamo"

// Tabela é a tabela comum: PK/SK e o GSI1 (fila por estado e momento).
var Tabela = dynamo.DefinicaoDeTabela{Nome: "comum", Indices: 1}
