# modul-api

Backend do ModulAI em **Go** com **DynamoDB**. Substitui aos poucos o `modul-backend` (Java/Postgres), módulo a módulo, mantendo o mesmo contrato HTTP (rotas, JSON, ProblemDetail, JWT e idempotência). O plano está em `propostas/PLANO-GO-DYNAMODB.md`.

## Rodar local

Pré-requisitos: Go 1.27 e Docker.

```powershell
docker compose up -d dynamodb
```

```powershell
$env:MODUL_AMBIENTE='dev'; $env:JWT_SECRET='desenvolvimento-local-com-pelo-menos-64-caracteres-0123456789abcdef'; $env:DYNAMODB_ENDPOINT='http://localhost:8000'; go run ./cmd/api
```

Ou tudo em container: `docker compose up -d --build`.

- API: http://localhost:8081
- Gestão: http://localhost:8082/saude, `/saude/pronto` (confere o DynamoDB) e `/metrics` (Prometheus)

Com `DYNAMODB_ENDPOINT` definido, as tabelas são criadas na subida (`MODUL_CRIAR_TABELAS=false` desliga).

## Testes

```powershell
go test ./...
```

Os testes de banco sobem o DynamoDB Local via Testcontainers e pulam se não houver Docker. Com `MODUL_TESTE_EXIGE_DOCKER=1` (o CI usa) a falta de Docker vira falha. `DYNAMODB_TESTE_ENDPOINT` aponta para um DynamoDB já rodando.

## Configuração

| Variável | Padrão | O que é |
|---|---|---|
| `MODUL_PORTA` | 8081 | porta da API |
| `MANAGEMENT_PORT` | 8082 | porta de saúde e métricas (não expor na internet) |
| `MODUL_AMBIENTE` | prod | `dev` deixa o log legível |
| `JWT_SECRET` | — | obrigatório, ≥ 32 caracteres; o mesmo do Java durante a migração |
| `MODUL_JWT_EXPIRACAO_MINUTOS` | 15 | validade do token de acesso |
| `DYNAMODB_ENDPOINT` | — | DynamoDB Local; vazio usa a AWS |
| `AWS_REGION` | sa-east-1 | região |
| `MODUL_TABELA_PREFIXO` | modul- | prefixo das tabelas |
| `MODUL_CRIAR_TABELAS` | sim, se há endpoint | cria as tabelas na subida |
| `MODUL_CORS_ALLOWED_ORIGINS` | — | origens separadas por vírgula |
| `MODUL_TEMPO_DA_REQUISICAO_SEGUNDOS` | 20 | prazo de cada requisição |

## Estrutura

```
cmd/api                 main: config, servidores, desligamento gracioso
internal/app            monta dependências, cadeia de middlewares e os módulos
internal/comum/...      fundação compartilhada (sem regra de negócio)
  auth                  JWT e o middleware de autenticação
  dynamo                cliente, chaves por empresa, criação de tabelas, falhas
  erros, web            erros de negócio → ProblemDetail, roteador, middlewares
  idempotencia          Idempotency-Key igual ao Java
  fila, trava, limite   outbox/fila, travas distribuídas, rate limit
  tenant                EmpresaID (só nasce do token)
internal/<modulo>       um pacote por módulo (fase 1 em diante)
```
