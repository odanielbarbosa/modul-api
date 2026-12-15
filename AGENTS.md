# Regras do modul-api

Backend do ModuLIA em Go + DynamoDB. Código, nomes e mensagens em português.

## Contrato
- O contrato HTTP mora aqui, em `docs/openapi/<grupo>.json` (veio do `modul-backend` Java, hoje arquivado; formato do Jackson, 2 espaços). Mudou rota, campo, código de erro ou enum? Atualize o JSON do grupo no mesmo PR, com o MESMO nome de branch do PR do front: o `contrato.yml` do `modul-frontend` gera os tipos daqui (a branch de mesmo nome ou a `main`) e reprova tipo defasado. Mudar contrato segue a regra das duas releases.
- Erro sempre como ProblemDetail (`application/problem+json`) com `codigo` (`MODULO.MOTIVO`). Handler devolve `error`; use `erros.Novo(tipo, codigo, mensagem)`, nunca escreva status à mão.
- POST/PATCH autenticados exigem `Idempotency-Key`. Handler que devolve segredo chama `idempotencia.MarcarSensivel`.

## Multiempresa (substitui o RLS do Postgres)
- Chave de dado de empresa só por `dynamo.DaEmpresa(empresa, ...)`. Escrever `"EMPRESA#"` fora de `comum/dynamo/chave.go` quebra o teste de arquitetura.
- `tenant.EmpresaID` vem do token (`auth`), do cadastro do próprio usuário no módulo plataforma (`tenant.DoCadastro`, antes de existir token: login, refresh, setup) ou de `tenant.ParaOperador` em rota de operador. Nunca de parâmetro do cliente.
- Exceção de propósito: o Comercial (`internal/comercial`) é área do operador (`/operacao/comercial`) e lê/grava a partição da empresa fixa do `MODUL_COMERCIAL_EMPRESA_ID` (a do dono) por `tenant.ParaOperador`. As rotas antigas `/comercial` (deprecated) saem na próxima release.
- Toda escrita passa por `dynamo.Cliente` (`Gravar`, `Atualizar`, `Excluir`, `Transacao`), não pelo `API` cru: é isso que a idempotência usa para saber se houve efeito.

## Módulos
- Um pacote por módulo em `internal/<modulo>`, que implementa `app.Modulo` (`Tabelas`, `Rotas`). Outro módulo só importa o subpacote `api` dele; `comum` não importa módulo.
- Uma tabela por módulo (PK/SK + GSIs), TTL no atributo `expiraEm`.
- Modelagem em `docs/MODELAGEM.md`: sem junção; pequeno e limitado dentro do item, o que cresce vira item na partição da empresa, cópia do nome em vez de relação, totais em item de resumo gravado na mesma transação.
- Hora só pelo `relogio.Relogio` (nada de `time.Now` fora dele).

## Antes de entregar
```
gofmt -l .
go vet ./...
MODUL_TESTE_EXIGE_DOCKER=1 go test ./...
```
Teste de repositório roda contra o DynamoDB Local (`dynamotest.Cliente`), não contra mock.
