# modul-api

Backend do ModuLIA em **Go** com **DynamoDB**. Substitui aos poucos o `modul-backend` (Java/Postgres), módulo a módulo, mantendo o mesmo contrato HTTP (rotas, JSON, ProblemDetail, JWT e idempotência). O plano está em `propostas/PLANO-GO-DYNAMODB.md`.

## Rodar local

Pré-requisitos: Go 1.27 e Docker.

```powershell
docker compose up -d dynamodb
```

```powershell
$env:MODUL_AMBIENTE='dev'; $env:JWT_SECRET='desenvolvimento-local-com-pelo-menos-64-caracteres-0123456789abcdef'; $env:DYNAMODB_ENDPOINT='http://localhost:8000'; go run ./cmd/api
```

Ou tudo em container: `docker compose up -d --build`.

Para o front local (`ng serve` em :4200) usar o Go, rode a API com `MODUL_CORS_ALLOWED_ORIGINS=http://localhost:4200`, `MODUL_AUTH_COOKIE_PATH=/auth` e `MODUL_AUTH_COOKIE_SECURE=false`. O primeiro operador sai do `POST /setup` com o header `X-Setup-Token` igual ao `MODUL_SETUP_TOKEN`.

- API: http://localhost:8081
- Gestão: http://localhost:8082/saude, `/saude/pronto` (confere o DynamoDB) e `/metrics` (Prometheus)

Com `DYNAMODB_ENDPOINT` definido, as tabelas são criadas na subida (`MODUL_CRIAR_TABELAS=false` desliga).

## Produção

Na VPS, ao lado do Java até a virada: `deploy/docker-compose.prod.yml` (DynamoDB Local com memória limitada, Garage e
a API, sem porta publicada; a API na rede do Caddy do Java). A imagem sai do CI na `main`:
`ghcr.io/odanielbarbosa/modul-api:<sha>`. Segredos só em `/opt/modul-api/.env` (modelo em `deploy/.env.exemplo`).

O passo a passo da virada (subir, ensaiar, trocar o Caddy, voltar atrás e o que ainda não existe no Go) está em
[`docs/VIRADA.md`](docs/VIRADA.md). Cada passo é
um script curto em `deploy/virada/`.

**Publicar** direto do PC, sem o GitHub Actions: com o Docker Desktop ligado, no último commit da `main` e sem mudança
pendente, `bash scripts/publicar-direto.sh` (gofmt, vet e testes, compila para Linux, manda os binários por ssh, a VPS
monta a imagem com o `Dockerfile.binarios` e roda o `02-subir.sh`; se não ficar saudável, a versão anterior volta
sozinha). `--so-testar` faz tudo menos trocar a versão. A imagem existe só na VPS, não no GHCR. Com o Actions, o
`02-subir.sh <sha>` segue valendo.

O Caddy (serviço `caddy` do compose de produção) serve quatro sites, cada um com a `/api` no próprio domínio: o app
(`DOMAIN`, `modul-frontend`), a gestão (`operacao.`, `modul-operacao`), a captação de clientes (`comercial.`,
`modul-comercial`) e o console técnico (`console.`, `modul-console`). Ver "Três sites do operador" no
[`docs/VIRADA.md`](docs/VIRADA.md).

| Pasta | O que tem |
|---|---|
| `deploy/virada/` | `01-criar-env`, `02-subir` (também atualiza a versão), `conferir` e `06-caddy-para-o-modul-api` (recria o Caddy com o Caddyfile do compose). Os scripts da virada que dependiam do Java (cópia, congelar, desligar, voltar) saíram depois que ele foi apagado da VPS (08/12/2026); estão no histórico do git |
| `deploy/backup/` | `backup.sh` (SQLite consistente + JSON das tabelas + arquivos do Garage, age e rclone como o Java), `testar-restore.sh`, `restaurar.sh` e `instalar-cron.sh` |
| `deploy/ferramentas/` | imagem auxiliar (sqlite3, rclone, curl, jq) construída na VPS |

**MFA do operador.** Menos no Comercial (`POST /auth/login/comercial`, sessão restrita a ele), o login do operador (senha ou Google) pede um código do aplicativo autenticador (TOTP): o
primeiro login cadastra o autenticador e mostra 10 códigos de recuperação (ver `internal/plataforma/mfa.go`). O
segredo é cifrado com uma chave derivada de `JWT_SECRET`: trocar esse segredo invalida os autenticadores
cadastrados. Operador que perdeu o celular e os códigos: `docker exec modul-api /api resetar-mfa <e-mail>`, e no
próximo login ele cadastra um autenticador novo.

**Login por e-mail.** Desde 16/12/2026 cada pessoa entra com o e-mail (único no sistema todo) e a senha; as telas
pedem o e-mail ao criar a pessoa. O link de redefinir a senha só vai para o e-mail confirmado pela própria pessoa
(aviso no app, `PUT /auth/email`) ou para o que recebeu a senha provisória e ainda não fez o primeiro acesso. O login antigo, pelo usuário (ex.: `joao.silva`, gerado do nome em
`internal/plataforma/logins.go`), não aparece mais nas telas e continua aceito: é por ele que entra quem ainda não
tem e-mail. Antes de tirá-lo, toda conta precisa ter e-mail.

Exportar as tabelas em JSON (DynamoDB JSON, uma linha por item, mais `manifesto.json`): `go run ./cmd/exportar -saida
./export` com `DYNAMODB_ENDPOINT` apontando para o banco; na VPS o backup usa o `/exportar` da imagem.

Migrar os dados para os nomes do produto (uma vez, com a API parada): `go run ./cmd/renomear --seco` e depois sem o
`--seco`; na VPS, `deploy/renomear.sh` (passo a passo em `docs/NOMES.md`).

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
| `MODUL_AUTH_VALIDADE_DA_SESSAO` | 1h | parado mais que isso, o login cai |
| `MODUL_AUTH_DURACAO_MAXIMA_DA_SESSAO` | 8h | teto da sessão desde o login |
| `MODUL_AUTH_COOKIE_PATH` | /api/auth | caminho do cookie da sessão; em dev, `/auth` |
| `MODUL_AUTH_COOKIE_SECURE` | true | `false` só em dev sem https |
| `MODUL_SETUP_TOKEN` | — | liga o `POST /setup` (header `X-Setup-Token`) |
| `MODUL_GOOGLE_CLIENT_ID` | — | "Entrar com o Google" (ainda não portado) |
| `MODUL_TURNSTILE_SECRET` | — (desligado) | segredo do Cloudflare Turnstile: o "não sou um robô" do `POST /cadastro/teste-gratis` (a site key fica no front) |
| `MODUL_S3_ENDPOINT` | — (S3 da AWS) | serviço de arquivos compatível com S3 (no compose, o Garage) |
| `MODUL_S3_BUCKET` / `MODUL_S3_REGIAO` | `modul` / `AWS_REGION` | bucket e região dos arquivos |
| `MODUL_S3_CHAVE` / `MODUL_S3_SEGREDO` | — (cadeia padrão da AWS) | credenciais do serviço de arquivos |
| `MODUL_APP_URL` | — | URL pública do front (link dos e-mails de aviso) |
| `MODUL_TEMPO_DA_REQUISICAO_SEGUNDOS` | 20 | prazo de cada requisição |
| `MODUL_COMERCIAL_EMPRESA_ID` | — | id (UUID) da empresa cujos leads o operador acompanha em `/operacao/comercial` (a do dono); vazio = 404 `COMERCIAL.EMPRESA_NAO_CONFIGURADA` |
| `MODUL_COMERCIAL_FONTE` / `MODUL_COMERCIAL_FONTE_URL` / `MODUL_COMERCIAL_COTA_DIARIA` | minha-receita / https://minhareceita.org / 300 | base pública do CNPJ do Comercial e a cota diária de buscas (continuar a mesma busca não conta) |
| `MODUL_COMERCIAL_BRAVE_CHAVE` / `MODUL_COMERCIAL_INSTAGRAM_COTA_DIARIA` | — / 30 | busca de perfis no Instagram do Comercial (Brave Search API); sem a chave, 404 `COMERCIAL.INSTAGRAM_NAO_CONFIGURADO`. Os resultados não são guardados (termos do Brave) |
| `MODUL_LIA_PROVEDOR` | — | provedor da Lia: `gemini` ou `deepseek`, sem padrão; vazio = Lia desligada (a chave do escolhido liga o assistente) |
| `GEMINI_API_KEY` / `DEEPSEEK_API_KEY` | — | chaves dos provedores (só no `.env` da VPS; vazia = Lia desligada) |
| `MODUL_LIA_MODELO` / `MODUL_LIA_MODELO_RESERVA` | gemini-flash-latest / gemini-flash-lite-latest | modelo do Gemini e o reserva (definida e vazia = sem reserva) |
| `MODUL_LIA_GEMINI_URL` | https://generativelanguage.googleapis.com/v1beta | base da API do Gemini |
| `MODUL_LIA_DEEPSEEK_MODELO` / `MODUL_LIA_DEEPSEEK_URL` | deepseek-chat / https://api.deepseek.com | modelo e base da DeepSeek |
| `MODUL_LIA_COTA_DIARIA` / `MODUL_LIA_AJUDA_POR_DIA` | 200 / 20 | pedidos à Lia por dia e empresa, com e sem a licença |
| `MODUL_LIA_TETO_DIARIO` | 3000 | pedidos à Lia por dia somando todas as empresas (0 = sem teto); estourou, 422 `LIA.TETO_DIARIO` até o dia virar |
| `MODUL_LIA_FRANQUIA_PADRAO` | 300 | saldo da Lia por mês da empresa cujo plano não diz |
| `MODUL_LIA_PRECO_ENTRADA_USD` / `MODUL_LIA_PRECO_SAIDA_USD` / `MODUL_LIA_COTACAO_DOLAR` | 0.30 / 2.50 / 5.40 | preço por milhão de tokens e cotação, para o custo estimado |

## Estrutura

```
cmd/api                 main: config, servidores, desligamento gracioso; "api saude" é o healthcheck
cmd/exportar            exporta as tabelas em JSON (backup e ida para a AWS)
cmd/renomear            migra os dados gravados para os nomes do produto (docs/NOMES.md)
internal/app            monta dependências, cadeia de middlewares e os módulos
internal/comum/...      fundação compartilhada (sem regra de negócio)
  auth                  JWT e o middleware de autenticação
  dynamo                cliente, chaves por empresa, criação de tabelas, falhas
  erros, web            erros de negócio → ProblemDetail, roteador, middlewares
  idempotencia          Idempotency-Key igual ao Java
  fila, trava, limite   outbox/fila, travas distribuídas, rate limit
  tenant                EmpresaID (só nasce do token)
  catalogo              módulos e acessos (a matriz de permissões)
internal/plataforma     usuários, empresas, sessão de login, setup e a conferência do token
internal/lia            a Lia: ajuda, propostas de ação, cota, saldo do mês e pacotes
internal/<modulo>       os próximos módulos
```
