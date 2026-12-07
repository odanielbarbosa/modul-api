# Roteiro da migração para Go + DynamoDB

O passo a passo para trocar o `modul-backend` (Java/Postgres) por este backend. Cada item vira um commit ou um PR e só é marcado quando tem teste passando. O plano completo, com a modelagem e os riscos, está em `propostas/PLANO-GO-DYNAMODB.md`.

**Regra de ouro:** o front não muda. Mesma rota, mesmo JSON e mesmo `codigo` de erro. O gabarito são os snapshots `docs/openapi/*.json` do `modul-backend`.

**Ordem:** primeiro o login funcionando de ponta a ponta, depois o resto aos poucos. Até a virada (fase 6) o Java continua atendendo a produção.

## Decisões (06/12/2026)

| Assunto | Decisão |
|---|---|
| Novidades no Java | Java só recebe correção. O saldo da Lia e as outras novidades ficam para depois da conversão, já em Go (ver "Depois da virada"). |
| Console de operação e atividade | Ficam para depois da virada. Até lá, Beszel e logs do Docker. |
| Gestão de clientes e leads | Ficam para depois da virada. |
| Comprovantes e anexos | Continuam na VPS, num serviço compatível com S3 rodando no próprio compose. O código usa a API do S3, então ir para o S3 da AWS depois é só trocar o endereço. |
| Backup | Continua onde está: o cron de backup da VPS. A pasta do DynamoDB Local e a do S3 local entram nele. |

## Como portar uma rota

1. Ler o controller e o serviço no Java e a operação no snapshot OpenAPI (request, response, códigos de erro).
2. Escrever o teste do handler primeiro, com o JSON esperado igual ao do Java, incluindo os erros.
3. Implementar `dominio` → `store` (DynamoDB, chaves por `dynamo.DaEmpresa`) → `http`.
4. Teste de isolamento: usuário da empresa A pedindo id da empresa B recebe 404.
5. `gofmt -l .`, `go vet ./...` e `go test ./...` limpos. Marcar aqui.

## Fase 0: fundação ✅

- [x] Config, logs, erros (ProblemDetail), relógio
- [x] Cliente DynamoDB, chaves por empresa, criação de tabelas e TTL
- [x] JWT compatível com o Java e o middleware de autenticação
- [x] Roteador, middlewares, idempotência, travas, limite de tentativas, fila
- [x] Saúde, métricas, testes de arquitetura, Dockerfile, compose e CI

## Fase 1: acesso e empresas

### 1a. Entrar no sistema (o mínimo para o front logar) ✅
- [x] Tabela `plataforma`: empresa (CNPJ e domínio únicos), usuário (e-mail único), sessão (refresh) com TTL
- [x] Conferência real do token (versão do usuário, usuário ativo, empresa ativa), no lugar do `auth.RecusaTudo`
- [x] `POST /setup`: cria a primeira empresa e o operador (uso único)
- [x] `POST /auth/login`: BCrypt, limites por IP e por e-mail, cookie de sessão igual ao Java
- [x] `POST /auth/refresh` (rotação, abas concorrentes, reuso), `POST /auth/logout`, `POST /auth/sair-de-todos`
- [x] `GET /auth/me`, `GET /auth/opcoes`, `GET /acessos/catalogo`
- [x] `POST /auth/trocar-senha` (inclui a senha provisória)
- [x] Front local apontando para o Go: entrar, recarregar (refresh pelo cookie) e sair com o operador
- [ ] Entrar com um membro de empresa pela tela (depende de criar usuários, 1c)

Notas da 1a:
- A conferência do token lê o usuário e a empresa a cada requisição (o Java guarda 60 s em memória). Se o custo de
  leitura pesar, pôr um cache curto.
- O limite de tentativas conta por janela fixa (o Java usa balde que reabastece aos poucos). Efeito parecido; o
  bloqueio solta de uma vez quando a janela vira.
- Métrica `modul.auth.login` e eventos de segurança do login falho ficam para o console de operação (depois da virada).
- O setup ainda não grava as licenças dos módulos (fase 2). A cópia do Postgres precisa gravar a marca
  `SISTEMA / META`, senão o `/setup` aceitaria rodar de novo.

### 1b. Cadastro e senha
- [ ] Envio de e-mail pela fila (mesmo provedor do Java)
- [ ] `POST /cadastro`, `POST /auth/confirmar-email`, `POST /auth/confirmar-email/reenviar`
- [ ] `POST /esqueci-senha`, `POST /redefinir-senha`, `POST /primeiro-acesso`
- [ ] `POST /auth/google`

### 1c. Usuários, convites e pedidos
- [ ] `GET/POST /usuarios`, `GET/PUT /usuarios/{id}`, `ativar`, `inativar`, `resetar-senha`
- [ ] `GET /usuarios/administradores-por-empresa`
- [ ] `GET/POST/DELETE /usuarios/convite`, `GET /convites/{token}`, `POST /convites/{token}/pedidos`
- [ ] `GET /usuarios/pedidos`, `aprovar`, `recusar`

### 1d. Empresas
- [ ] `GET/POST /empresas`, `GET/PUT/DELETE /empresas/{id}` (exclusão em etapas)
- [ ] `ativar`, `inativar`, `PUT /empresas/{id}/dominio`, `POST /empresas/{id}/administrador`
- [ ] `POST /contratos` (aceite dos termos)

## Fase 2: licenças, planos e módulos

- [ ] `GET /plataforma/modulos` (o front chama logo depois do login; hoje dá 404)
- [ ] O `POST /setup` grava o contrato e as licenças (padrão: GESTAO_FINANCEIRA)
- [ ] `GET /modulos`, `GET /modulos/catalogo` ("Minhas licenças")
- [ ] `GET/POST /empresas/{empresaId}/licencas`, `suspender`, `reativar`
- [ ] `GET/PUT/DELETE /empresas/{empresaId}/plano`
- [ ] `GET/POST /planos`, `GET/PUT/DELETE /planos/{id}`
- [ ] `PUT /plataforma/modulos/{codigo}`
- [ ] Bloqueio por módulo nas rotas (sem licença ativa → mesmo erro do Java)

## Fase 3: Gestão Financeira

- [x] Serviço S3 local no compose e a interface de arquivos em `comum`
- [x] Categorias, contrapartes, obras e orçamento (CRUDs)
- [x] Lançamentos: avulso, parcelado, recorrente, editar, pagar, cancelar
- [x] Resumo da obra com total guardado na mesma transação e conferência noturna
- [x] Listagem com filtros e cursor, fluxo de caixa, por categoria, exportar CSV
- [x] Comprovantes (upload, download, excluir)
- [x] Avisos de vencimento (`/avisos/meu`) e a rotina diária
- [ ] Ligar a licença em `internal/licencas/api` (hoje `financeiro.LiberaTudo`), os usuários do aviso no `api` da
  plataforma (hoje `financeiro.SemUsuarios`: nenhum aviso sai) e o envio de e-mail da 1b (hoje só log)

Notas da 3 (módulo `internal/financeiro`, tabela `financeiro`, as 35 rotas de `/gestao-financeira`):
- **Chaves** (tudo na partição `EMPRESA#<id>`): `LANC#<vencimento>#<id>` (o lançamento, com cópia dos nomes de
  categoria, obra e contraparte), `LANCID#<id>` (aponta o vencimento: o front só manda o id), `PARCELAMENTO#<id>`
  (ids das parcelas), `RECORRENTE#<id>`, `CATEGORIA#`/`CATNOME#`, `CONTRAPARTE#`/`CONTRAPARTENOME#`,
  `OBRA#`/`OBRANOME#` (os `...NOME#<minúsculo>` garantem o nome único na transação), `ORCAMENTO#<obra>` (um item com
  as linhas), `RESUMO#OBRA#<id>`, `RESUMO#OBRA#<id>#CAT#<categoria>`, `RESUMO#CONTRAPARTE#<id>`,
  `ANEXO#<lançamento>#<id>`, `AVISO#<usuário>` e `SEQ#LANC` (o número do lançamento, sem buraco: o contador muda
  na mesma transação, condicionado ao valor lido).
- **GSIs**: 1 por obra, 2 por contraparte, 4 por categoria (lançamentos e regras; servem para "em uso", para a
  listagem filtrada e para trocar a cópia do nome), 3 pendentes por vencimento (esparso, só PENDENTE; é o aviso
  diário) e 5 das rotinas (chave global `FINANCEIRO#RESUMOS`/`FINANCEIRO#AVISOS`: as empresas com resumo e os
  avisos ligados).
- **Resumos**: o lançamento grava, na mesma transação, ADD nos itens de resumo da obra, da obra por categoria e da
  contraparte (tira o antigo, põe o novo). Resumo da obra, orçado × realizado e o "já pago/pendente" da contraparte
  leem só esses itens. A conferência (`ConferirResumos`, 3h30 de São Paulo, com trava) recalcula tudo dos
  lançamentos e corrige o item divergente, condicionado à versão lida.
- **Rotinas**: `Modulo.Rodar` agenda os avisos (7h10) e a conferência (3h30), cada uma atrás de uma trava.
- **Licença**: interface `financeiro.Licencas` (403 `COMUM.MODULO_NAO_LICENCIADO`); o main liga `LiberaTudo` até
  o módulo de licenças expor `internal/licencas/api` — aí é um adaptador de 5 linhas.

Diferenças em relação ao Java (contrato igual; o que muda é por dentro ou em casos de borda):
- Renomear categoria, obra ou contraparte troca a cópia do nome nos lançamentos, regras e orçamentos pela fila
  (segundos depois), não na mesma transação. O Java mostra sempre o nome atual por join.
- A listagem mantém `pagina`/`tamanho` (o front usa) e lê todas as páginas da Query do período; o cursor do DynamoDB
  fica por dentro. Filtro por obra ou contraparte lê pelo GSI (consistência eventual, como toda leitura de GSI).
- Fluxo de caixa e por categoria somam na leitura (o período é livre); não há resumo mensal gravado.
- Parcelado com mais de 40 parcelas grava em blocos de 40 (limite de 100 itens da transação): uma falha no meio
  deixa as primeiras gravadas. Cancelar parcelamento grava parcela por parcela.
- A categoria nova que o catálogo cadastra (nome digitado que não existe) é gravada antes do lançamento, fora da
  transação dele (no Java, mesma transação): um lançamento que falha depois pode deixar a categoria criada.
- Lançamento avulso: o valor que arredonda para zero (ex. 0,001) dá 422 `VALOR_INVALIDO` depois do catálogo, como
  no Java; a obra e a contraparte são conferidas antes do recorrente, também como lá.
- O comprovante é gravado no S3 antes do metadado (se o metadado falhar, o arquivo é apagado); o 413 de arquivo
  acima de 10 MB sai depois de conferir o lançamento (no Spring, antes de chegar no controller).
- Editar e pagar com outra gravação no meio: lê de novo e reaplica (até 5 vezes) em vez de responder 409 de cara,
  salvo quando o cliente mandou `versao` e ela mudou.

Notas da 3 (arquivos):
- **S3 local: Garage** (`dxflrs/garage`, serviço `s3` do compose, config em `deploy/garage.toml`, dados no volume
  `s3_data`). Por quê: é um binário só, feito para auto-hospedagem, mantido (Deuxfleurs), gasta ~10 MB de memória
  parado e, desde a 2.x, sobe um nó com a chave e o bucket prontos (`--single-node --default-bucket`), sem passo
  manual. O MinIO deixou de publicar imagem e binário da edição comunitária (só código-fonte, modo de manutenção) e
  o SeaweedFS é mais pesado (mestre, volume e filer) para o que precisamos.
- `comum/arquivos`: interface `Arquivos` (gravar, abrir, apagar, apagar tudo da empresa) com a implementação pelo
  aws-sdk-go-v2/s3. Chave `<empresa>/<modulo>/<id>`, o mesmo caminho da pasta do Java (a cópia da fase 6 é copiar
  os arquivos). Ir para o S3 da AWS: esvaziar `MODUL_S3_ENDPOINT` e as credenciais (vale a cadeia padrão da AWS).
- Testes: `comum/arquivostest` sobe o mesmo Garage via testcontainers (`S3_TESTE_ENDPOINT` usa um já rodando).
- Backup: a pasta do volume `s3_data` entra no cron da VPS junto com a do DynamoDB.

## Fase 4: Gestão de Contratos

- [ ] Contratos (CRUD, encerrar, renovar), anexos no S3 local e a rotina diária

## Fase 5: Lia

- [ ] `POST /cognitivo/interpretar`, `GET /cognitivo/status`, cota diária e custo por tokens

## Fase 6: virada

- [ ] Script de cópia Postgres → DynamoDB, módulo a módulo, e os arquivos para o S3 local
- [ ] Ensaio numa cópia do banco de produção
- [ ] e2e do front contra o Go
- [ ] Esconder no front as telas que ainda não existem no Go (operação, atividade, clientes, leads), para não mostrar erro
- [ ] `docker-compose.prod.yml` com `dynamodb`, S3 local e `api`; backup e teste de restauração das duas pastas
- [ ] Trocar `/api/*` no Caddy para o Go. Java e Postgres parados por 30 dias para voltar atrás, se precisar

## Depois da virada (anotado para não esquecer)

Um por vez, em Go:

1. **Novidades que estavam no Java:** o saldo da Lia e pacotes (worktree `wt/lia-saldo-back`), e o que mais tiver ficado parado.
2. **Console de operação** (`/operacao/*`, 27 rotas) e **atividade** (`/atividade/*`): requisições, erros, logs, alertas, backups, e-mails, eventos.
3. **Gestão de clientes** (`/rastreador-clientes/*`) e **leads**.
4. `POST /erros-front` (erros do front para o console).
5. Estoque.
