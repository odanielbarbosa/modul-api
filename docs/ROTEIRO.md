# Roteiro da migração para Go + DynamoDB

O passo a passo para trocar o `modul-backend` (Java/Postgres) por este backend. Cada item vira um commit ou um PR e só é marcado quando tem teste passando. O plano completo, com a modelagem e os riscos, está em `propostas/PLANO-GO-DYNAMODB.md`. As regras de modelagem estão em `docs/MODELAGEM.md`.

> Registro da migração: rotas, códigos e chaves abaixo têm os nomes da época. Desde 09/12/2026 o código usa os nomes do
> produto (Financeiro, Contratos, Estoque, Comercial, Lia; conta, centro de custo, fornecedor ou cliente): ver
> `docs/NOMES.md` e, para as chaves, `docs/MODELAGEM.md` e os comentários de cada módulo.

**Regra de ouro:** o front não muda. Mesma rota, mesmo JSON e mesmo `codigo` de erro. O gabarito são os snapshots `docs/openapi/*.json` (hoje neste repositório; vieram do `modul-backend`).

**Ordem:** primeiro o login funcionando de ponta a ponta, depois o resto aos poucos. Até a virada (fase 6) o Java continua atendendo a produção.

## Decisões (06/12/2026)

| Assunto | Decisão |
|---|---|
| Novidades no Java | Java só recebe correção. O saldo da Lia e as outras novidades ficam para depois da conversão, já em Go (ver "Depois da virada"). |
| Console de operação e atividade | Ficam para depois da virada. Até lá, Beszel e logs do Docker. (Feitos; o Beszel e o `recursos.` saíram em 08/12/2026 e o console virou `/console` do `modul-operacao`.) |
| Gestão de clientes e leads | Feito depois da virada: módulo `internal/leads` (`/rastreador-clientes/*`). |
| Comprovantes e anexos | Continuam na VPS, num serviço compatível com S3 rodando no próprio compose. O código usa a API do S3, então ir para o S3 da AWS depois é só trocar o endereço. |
| Backup | Continua onde está: o cron de backup da VPS. A pasta do DynamoDB Local e a do S3 local entram nele. |
| Banco em produção (07/12/2026) | DynamoDB Local na VPS, sem AWS por enquanto. Modelagem do jeito do DynamoDB (agregado no item, coleções na partição da empresa, cópia em vez de junção, totais na gravação): `docs/MODELAGEM.md`. |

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
- [x] Entrar com um membro de empresa pela tela (em uso na produção desde a virada)

Notas da 1a:
- A conferência do token lê o usuário e a empresa a cada requisição (o Java guarda 60 s em memória). Se o custo de
  leitura pesar, pôr um cache curto.
- O limite de tentativas conta por janela fixa (o Java usa balde que reabastece aos poucos). Efeito parecido; o
  bloqueio solta de uma vez quando a janela vira.
- Métrica `modul.auth.login` e eventos de segurança do login falho ficam para o console de operação (depois da virada).
- O setup grava o contrato e as licenças na mesma transação (ligado na integração da fase 2). A cópia do Postgres grava a marca
  `SISTEMA / META` (com `origem = "postgres"`), senão o `/setup` aceitaria rodar de novo ✅ (`cmd/migrar`).

### 1b. Cadastro e senha ✅
- [x] Envio de e-mail pela fila (mesmo provedor do Java)
- [x] `POST /cadastro`, `POST /auth/confirmar-email`, `POST /auth/confirmar-email/reenviar`
- [x] `POST /esqueci-senha`, `POST /redefinir-senha`, `POST /primeiro-acesso`
- [x] `POST /auth/google`

Notas da 1b:
- E-mail em `comum/email`: SMTP com STARTTLS (Gmail 587), com as variáveis do Java (`SPRING_MAIL_HOST`, `SPRING_MAIL_PORT`,
  `SPRING_MAIL_USERNAME`, `SPRING_MAIL_PASSWORD`, `MODUL_EMAIL_REMETENTE`) e `MODUL_APP_URL` para os links. Sem host, modo
  LOG (só os links); em prod sem host ou sem `MODUL_APP_URL` a API não sobe, como no Java. Os modelos HTML são os do
  Java, copiados para `internal/plataforma/emails/`.
- O e-mail entra na fila na mesma transação da gravação e sai pelo processador da fila (até 5 s depois, não logo
  depois do commit). Tentativas: as da fila (8, espera dobrando a partir de 30 s), não as 6 do Java (1 min a 6 h).
- O Java apaga o destinatário e o corpo da linha ao enviar; aqui a mensagem concluída fica na fila até o TTL (7 dias),
  com o corpo. Rever junto com o console de operação (fila de e-mails e reenvio pelo operador ficam para depois da
  virada).
- **Licenças (fase 2):** o cadastro não grava o contrato de trial (30 dias, todos os licenciáveis) nem o plano padrão;
  a resposta já diz os módulos e o `trialAte` como o Java. (Feito na integração da fase 2; o limite de usuários do
  plano, na 1c.)
- Links de uso único (redefinição e confirmação): item `REDEFINICAO#<hash>` / `CONFIRMACAO#<hash>` com TTL e o hash
  vigente guardado no usuário (link novo invalida o anterior).
- Trocar o domínio (primeiro acesso) grava a empresa e depois cada usuário migrado na sua transação; os e-mails novos
  são conferidos antes (no Java é tudo numa transação).
- Métrica e evento de segurança do login pelo Google ficam para o console de operação.

### 1c. Usuários, convites e pedidos ✅
- [x] `GET/POST /usuarios`, `GET/PUT /usuarios/{id}`, `ativar`, `inativar`, `resetar-senha`
- [x] `GET /usuarios/administradores-por-empresa`
- [x] `GET/POST/DELETE /usuarios/convite`, `GET /convites/{token}`, `POST /convites/{token}/pedidos`
- [x] `GET /usuarios/pedidos`, `aprovar`, `recusar`

Notas da 1c:
- Isolamento: o membro que pede usuário de outra empresa (ou um operador) recebe 404 `USUARIO_NAO_ENCONTRADO`, como o
  RLS do Java; o operador recebe os 403 do `Chamador` (`USUARIO_DE_OUTRA_EMPRESA`, `USUARIO_COM_MAIS_ACESSOS`...).
- A lista de usuários lê a partição inteira da empresa no GSI1 e filtra, ordena e pagina em memória (mesmos
  parâmetros e erros `COMUM.PARAMETRO_INVALIDO` do Java). Serve para dezenas/centenas de usuários por empresa. A busca
  é "contém" simples (no Java, `%` e `_` digitados viram curinga do LIKE). Ordem por `nome` ignora maiúsculas.
- `administradores-por-empresa` faz uma consulta por empresa pedida (até 100).
- UUID inválido no caminho ou na query: 400 `COMUM.REQUISICAO_INVALIDA` com mensagem nossa (no Java é o texto do
  Spring).
- Toda edição sobe a `versao` do usuário (no Java só quando algo muda de fato) e derruba o token atual dele.
- ✅ **Limite de usuários do plano** (`limite.go`): criar, ativar (membro inativo), aprovar pedido e o administrador
  pelo operador conferem `LimiteDeUsuarios` → 422 `IDENTIDADE_ACESSO.LIMITE_DE_USUARIOS`, mesma mensagem do Java.
  No lugar da trava por empresa do Java, o item `EMPRESA#<e> / VAGAS` guarda uma marca que a gravação troca na mesma
  transação, condicionada à marca lida antes de contar os ativos (GSI1): duas ao mesmo tempo não passam as duas; a
  que perdeu conta de novo (até 5 vezes, depois 409 `COMUM.CONFLITO_DE_VERSAO`). Os acessos padrão do pedido aprovado
  sem `acessos` são VISUALIZAR dos licenciáveis ligados e liberados para a empresa hoje (plano ou licença), como o
  Java. (O Java preserva na edição os acessos de módulo desligado pelo operador.)
- Convite: `EMPRESA#<id> / CONVITE` (um ativo por empresa) + `CONVITE#<hash>` apontando para a empresa; desativado,
  some na hora (o Java guarda o inativo por 90 dias). Pedido: `EMPRESA#<id> / PEDIDO#<id>`, decidido com TTL de 90
  dias, e o marcador `PEDIDO_EMAIL#<email> / <empresa>` enquanto pendente (usado também pelo `/auth/google`).
- Limite `convite` (30 em 10 min por IP e rota) em `GET /convites/{token}` e `POST /convites/{token}/pedidos`, como
  o Java.

### 1d. Empresas ✅
- [x] `GET/POST /empresas`, `GET/PUT/DELETE /empresas/{id}` (exclusão em etapas)
- [x] `ativar`, `inativar`, `PUT /empresas/{id}/dominio`, `POST /empresas/{id}/administrador`
- [x] `POST /contratos`: **não é aceite dos termos** — no Java é o `ContratoController` do `contratolicenca` (cria o
  contrato de licença: `empresaId`, `inicioVigencia`, `modulos`; `LICENCAS_EDITAR`). Feito no módulo licenças
  (`internal/licencas/contratos_http.go`, ver a fase 2). O aceite dos termos já é gravado no `POST /cadastro`
  (`versaoDosTermos`, 1b).

Notas da 1d:
- Isolamento das rotas por id: o membro que pede outra empresa recebe 403 `EMPRESA.ACESSO_NEGADO` (é o que o Java
  responde aqui, não 404); `/dominio` de outra empresa = 403 `PLATAFORMA.DOMINIO_ACESSO_NEGADO`.
- A lista de empresas lê a partição `EMPRESAS` do GSI1 inteira e pagina em memória (como a de usuários). Ordem de
  texto sem diferenciar maiúsculas e acentos (aproxima a collation do Postgres); `nomeFantasia` vazio vai por último.
- **Licenças (fase 2):** `POST /empresas` não grava o contrato nem o plano padrão; a resposta diz os módulos
  informados (sem validar os códigos) ou os do contrato padrão do catálogo (`GESTAO_FINANCEIRA`).
- Inativar não revoga as sessões numa escrita à parte (o Java revoga): a conferência do token e a renovação da sessão
  já recusam empresa inativa a cada requisição.
- Exclusão: o `DELETE` marca EXCLUINDO (`exclusaoPedidaEm` na empresa); `RodarExclusoes` (no main, a cada 30 s, com
  trava) apaga primeiro o que os outros módulos registrarem com `RegistrarLimpeza` (cada módulo registra a
  sua no main: contratos, financeiro com os comprovantes, licenças, leads, cognitivo) e depois usuários, e-mails únicos, convite, pedidos e, por fim, CNPJ, domínio e o cadastro.
  O progresso por etapa (que o Java guarda para o console) não é gravado; sessões e links de usuários apagados vencem
  pelo TTL.
- Trocar o domínio: mesma ressalva da 1b (a empresa e cada usuário migrado em transações separadas).

## Fase 2: licenças, planos e módulos

Módulo `internal/licencas` (no Java, `contratolicenca`), com a tabela `licencas`, e a porta `internal/licencas/api`.

- [x] `GET /plataforma/modulos` (o front chama logo depois do login; antes dava 404)
- [x] O `POST /setup` grava o contrato e as licenças (padrão: GESTAO_FINANCEIRA), pela
  `api.Licencas.ItensDaEmpresaNova` (ver "Integração" abaixo)
- [x] `GET /modulos`, `GET /modulos/catalogo` ("Minhas licenças")
- [x] `GET/POST /empresas/{empresaId}/licencas`, `suspender`, `reativar`
- [x] `GET/PUT/DELETE /empresas/{empresaId}/plano`
- [x] `GET/POST /planos`, `GET/PUT/DELETE /planos/{id}`
- [x] `PUT /plataforma/modulos/{codigo}`
- [x] `POST /contratos` (o `ContratoController` do Java)
- [x] Bloqueio por módulo nas rotas (sem licença ativa → mesmo erro do Java): `api.ExigirModulo` e
  `api.ExigirModuloLigado` (a parte gratuita, o `rotasSemLicenca` do Java)

Modelagem (tabela `licencas`, GSI1):
- `EMPRESA#<e> / CONTRATACAO`: as licenças da empresa (mapa por módulo) e o plano dela, num item só. Com plano,
  `GSI1 = PLANO#<id> / <empresa>`, para contar as empresas do plano na exclusão;
- `EMPRESA#<e> / CONTRATO#<id>`: os contratos (histórico);
- `PLANOS / PLANO#<id>` e `PLANOS / CODIGO#<codigo>` (código único); `MODULOS_DESLIGADOS / <codigo>`.

Para os outros módulos (`internal/licencas/api`):
- `Licencas.EmpresaTemAcessoAoModulo(ctx, empresa, modulo)`: plano ∪ licença vigente, com cache de 60 s como no Java
  (as mudanças feitas na mesma instância limpam o cache na hora);
- `Licencas.ModuloLigado(ctx, modulo)`, `Licencas.LimiteDeUsuarios(ctx, empresa)` (para o limite do plano na 1c);
- `Licencas.ItensDaEmpresaNova(ctx, empresa, modulos)`: os itens para a transação que cria a empresa e os módulos
  liberados (informados → contrato; nenhum → plano padrão; sem plano padrão → contrato padrão do catálogo);
- `ExigirModulo(l, "GESTAO_FINANCEIRA")` em volta das rotas do módulo: 401 sem token, 404 `COMUM.NAO_ENCONTRADO` com
  o módulo desligado, 403 `COMUM.OPERADOR_SEM_EMPRESA` para o operador, 403 `COMUM.MODULO_NAO_LICENCIADO` sem
  licença. O `*licencas.Modulo` do main implementa `api.Licencas`: passe-o nas `Deps` do módulo.

Integração (07/12/2026), feita na junção das branches:
- [x] **Setup e provisionamento** (`POST /setup`, `POST /empresas`): chamam `ItensDaEmpresaNova` e gravam o contrato e
  as licenças na mesma transação que cria a empresa (depois dos itens atuais, os índices do `indiceRecusado` não
  mudam); a resposta traz `nova.Modulos`. A plataforma recebe `api.Licencas` nas `Deps` (nil nos testes dela).
- [x] **Empresa ativa**: o main passa a plataforma (`Modulo.EmpresaAtiva`) em `licencas.Deps.Empresas`, por um
  adaptador ligado depois de a plataforma nascer (uma depende da outra).
- [x] **Cadastro (1b)**: `ItensDoCadastro` grava o trial (todos os licenciáveis até `trialAte`, 30 dias) e o plano
  padrão, se houver, na transação do cadastro, como o `CadastroUseCase` do Java.

Pendências da integração:
1. ✅ **Módulo desligado no `/acessos/catalogo`**: a plataforma tira da matriz os recursos dos módulos desligados
   (`api.Licencas.ModuloLigado`), como o `CatalogoDeModulos.recursos()` do Java.
2. ✅ **Limite de usuários do plano (1c)**: criar, ativar e aprovar usuário conferem `LimiteDeUsuarios` (ver a 1c).
3. ✅ **Exclusão da empresa (1d)**: `licencas` e `financeiro` registram a limpeza da partição da empresa no main
   (`LimparEmpresa`); a do financeiro apaga também os comprovantes dela no S3 local.
4. ✅ **Cópia do Postgres (fase 6)** (`cmd/migrar` e `docs/VIRADA-DADOS.md`, removidos em 09/12/2026 depois da virada): `contratolicenca.licenca`/`plano_empresa` → item `CONTRATACAO`; `contrato` →
   `CONTRATO#`; `plano` → `PLANO#` + `CODIGO#`; `modulo_desligado` → `MODULOS_DESLIGADOS`.
   Licenças repetidas do mesmo módulo viram uma (`licencas.EscolherLicenca`: a vigente de validade mais longa).

Notas da fase 2 (diferenças em relação ao Java):
- **Uma licença por módulo e empresa.** O Java guarda várias (cada contrato cria as suas) e usa "a mais relevante".
  Aqui um contrato novo sobrescreve a licença do módulo (ATIVA, com a validade do contrato), e o
  `GET /empresas/{id}/licencas` mostra uma por módulo. Os contratos continuam guardados como histórico.
- **Rotas de gestão só para o operador.** No Java basta o acesso `LICENCAS_*`; aqui também precisa ser o operador da
  plataforma (membro com o acesso → 403 `COMUM.ACESSO_NEGADO`), porque é ele quem escolhe a empresa do caminho
  (`tenant.ParaOperador`). Na prática nada muda: o recurso LICENCAS não é dado ao administrador de empresa.
- **Bloqueio por rota, não por prefixo.** O interceptor do Java vale para todo caminho sob o `prefixoApi`; aqui cada
  módulo põe o `api.ExigirModulo` nas suas rotas. A checagem do acesso da tela (`auth.ExigirAcesso`) vem por dentro,
  depois da licença.
- **Módulos desligados pelo operador** ficam em cache de 60 s (o Java só relê quando a própria instância muda). Com
  uma instância, o efeito é o mesmo: a mudança limpa o cache na hora.
- `POST /planos` responde 201 com `Location` (o código do Java; o snapshot diz 200) e `DELETE` responde 204.
- `POST /contratos` (`LICENCAS_EDITAR`, só o operador, como as outras rotas de gestão): 201 com `Location` e o
  `ContratoResponse` do Java; mesmos erros (400 dos campos, 422 `EMPRESA_INATIVA`, `MODULO_INVALIDO` e
  `DADOS_INVALIDOS` com o fim antes do início). Grava o contrato e as licenças (ATIVA, validade = fim da vigência)
  numa transação; pela regra de uma licença por módulo, a do contrato novo toma o lugar da anterior.
- O "hoje" da validade das licenças é o de São Paulo (UTC−3 fixo, sem horário de verão), como o relógio do Java.
- `MODUL_MODULOS_DESLIGADOS` (config) desliga módulos pelo ambiente, como no Java; código desconhecido ou módulo sem
  rota própria impede a subida.

## Fase 3: Gestão Financeira

- [x] Serviço S3 local no compose e a interface de arquivos em `comum`
- [x] Categorias, contrapartes, obras e orçamento (CRUDs)
- [x] Lançamentos: avulso, parcelado, recorrente, editar, pagar, cancelar
- [x] Resumo da obra com total guardado na mesma transação e conferência noturna
- [x] Listagem com filtros e cursor, fluxo de caixa, por categoria, exportar CSV
- [x] Comprovantes (upload, download, excluir)
- [x] Avisos de vencimento (`/avisos/meu`) e a rotina diária
- [x] Licença pelo `internal/licencas/api` (módulo ligado e licença vigente), destinatários do aviso pela plataforma
  (`Modulo.BuscarUsuario`) e o e-mail pela fila da 1b: adaptadores no `cmd/api/main.go`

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
- **Licença**: interface `financeiro.Licencas` (403 `COMUM.MODULO_NAO_LICENCIADO`); o main liga um adaptador de
  `internal/licencas/api` (`LiberaTudo` fica só para os testes do módulo).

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

## Fase 4: Gestão de Contratos ✅

- [x] Contratos: `GET/POST /gestao-contratos/contratos` (filtros e página), `GET/PUT/DELETE /{id}`, `encerrar`, `renovar`
- [x] Reajuste (`GET /{id}/reajuste` com a sugestão do índice acumulado, `POST /reajustes`), `POST /aditivos`,
  `GET /alteracoes` (histórico)
- [x] Anexos em PDF no S3 local: `GET/POST /{id}/anexos`, `GET/DELETE /{id}/anexos/{anexoId}` (até 20, 10 MB)
- [x] Ligação com a Gestão Financeira: obra conferida, `GET/POST /{id}/lancamentos` (parcelas no financeiro) e
  cancelar as contas futuras ao encerrar, pelo `internal/financeiro/api`
- [x] Rotina diária (7h de São Paulo, com trava): renovação automática, aviso de vencimento e aviso de reajuste por
  e-mail pela fila; destinatários pela plataforma (ativos com `CONTRATOS_EDITAR` + o e-mail de aviso do contrato)
- [x] Licença `CONTRATOS` pelo `internal/licencas/api`, limpeza na exclusão da empresa, tudo ligado no `cmd/api/main.go`

Notas da 4 (módulo `internal/contratos`, tabela `contratos`):
- **Chaves** (partição `EMPRESA#<id>`): `CONTRATO#<id>` (a parte e o último aviso enviado vão dentro do item),
  `ALTERACAO#<contrato>#<criadoEm>#<id>` (histórico em ordem), `ANEXO#<contrato>#<id>` (metadado; o PDF fica no S3
  em `<empresa>/contratos/<id>`), `ANEXOS#<contrato>` (contador: o limite de 20 é condição da transação) e
  `SEQ#CONTRATO` (o número sem buraco, na mesma transação do contrato novo).
- **GSI1 esparso** da rotina: chave global `CONTRATOS#ROTINA`, ordenada por `<empresa>#<contrato>`; só os contratos
  abertos com data de fim ou com valor e índice de reajuste. Encerrar tira o contrato do índice.
- **Financeiro**: o contratos só importa `internal/financeiro/api` (`NomeDaObra`, `LancarParcelasDoContrato`,
  `LancamentosDoContrato`, `CancelarContasDoContratoDepoisDe`), implementado em `internal/financeiro/contratos.go`
  (as contas guardam `contratoId`; a listagem aceita o filtro `contratoId`). Sem a licença da Gestão Financeira,
  as contas vêm zeradas e lançar dá 422 `CONTRATOS.FINANCEIRO_INDISPONIVEL`, como no Java.
- **Índices**: série do Banco Central (SGS 433/189/188), 5 s de prazo, cache de 12 h (falha: 10 min);
  `MODUL_CONTRATOS_INDICES_FONTE=exemplo` usa a série fixa (testes e dev sem rede). O acumulado segue o
  `BigDecimal` do Java (DECIMAL64, arredondado a 2 casas).
- **Dinheiro e percentual** em inteiros (centavos; percentual × 10⁴); a leitura do JSON imita o `BigDecimal`
  (`@Digits`, escala, `toPlainString`) para dar os mesmos erros e o mesmo texto.

Diferenças em relação ao Java (contrato igual; o que muda é por dentro ou em casos de borda):
- Os e-mails da rotina vão para a fila na mesma transação do contrato (um contrato por vez; no Java, uma transação
  por empresa). Um conflito de versão com uma edição no mesmo instante pula o contrato até o dia seguinte.
- O filtro "vence em até 365 dias" da rotina é feito em memória sobre o GSI esparso.
- Encerrar com `cancelarContasFuturas` cancela as contas no financeiro depois de gravar o contrato, não na mesma
  transação (são tabelas de módulos diferentes).
- Lançar no financeiro usa trava (do DynamoDB, entre cópias, e local, dentro da cópia) no lugar do
  `SELECT ... FOR UPDATE`: espera até 10 s e depois responde 409 `COMUM.CONFLITO`.
- A listagem lê os contratos da empresa e filtra, ordena e pagina em memória (o volume por empresa é pequeno).
- O 413 do anexo acima de 10 MB sai depois de conferir o contrato (no Spring, antes do controller).
- A versão só sobe quando o contrato muda (como o JPA); `PUT` igual não grava. Instantes com precisão de
  milissegundos.
- Fora desta fase: a demonstração (`DemonstracaoDaGestaoDeContratos`) e as ações/ajudas da Lia sobre contratos
  (fase 5).

## Fase 5: Lia

- [x] `POST /cognitivo/interpretar`, `GET /cognitivo/status`, cota diária e custo por tokens
- [x] Saldo da Lia (franquia do mês do plano, `pedidosDaLiaPorMes`) e pacotes extras, com as rotas da gestão do
  ModulAI: `GET /operacao/empresas/{empresaId}/lia` e `POST /operacao/empresas/{empresaId}/lia/pacotes`
- [x] Provedores Gemini (repete o "ocupado", vai ao reserva no tempo esgotado) e DeepSeek, com as mesmas variáveis

Notas da 5:
- Tabela `cognitivo` (GSI1): `USO#<dia>` (pedidos e tokens de entrada/saída, TTL de 400 dias; GSI1 = `USO` /
  `dia#empresa`, para o Console ler o período), `FRANQUIA#<AAAA-MM>` (só o que foi gasto; o tamanho vem do plano) e
  `PACOTE#<id>` (valor em centavos). Reservar a cota, gastar a franquia e gastar o pacote são `UpdateItem` com
  condição (o upsert com `WHERE` do Java); o pacote escolhido é o que vence antes e, se outro pedido levou o último
  dele, tenta o seguinte (o `SKIP LOCKED`). O texto do pedido nunca é gravado.
- Plano ganhou `pedidosDaLiaPorMes` (opcional, ≥ 0) e o catálogo o recurso `GESTAO_DO_NEGOCIO` (Gestão do ModulAI),
  como no Java. A limpeza da empresa excluída apaga a partição dela na tabela `cognitivo`.
- O catálogo de ajuda e de ações e os esquemas dos Commands foram copiados do Java (`catalogo_dados.go`,
  `esquemas.go`): ao mudar um texto ou um Command, mudar aqui também.
- O prazo da requisição é 20 s e o Gemini pode levar 12 + 1 + 12 s (principal e reserva): da reserva da cota em
  diante o `interpretar` segue sem o cancelamento do prazo (`context.WithoutCancel`), para responder e devolver a
  cota e o saldo se o provedor falhar. O `WriteTimeout` do servidor (60 s) continua valendo.
- Diferenças do Java: ~~os tópicos e as ações do Estoque (`ESTOQUE.*`) não aparecem enquanto o catálogo do Go não tiver
  o módulo ESTOQUE~~ (o catálogo já tem, ver "Gestão de Estoque"); as rotas da gestão da Lia exigem, além do acesso,
  ser o operador da plataforma (como as de licenças); o 400 de `valor` negativo do pacote sai junto com os outros
  campos inválidos; os números que o modelo manda em `valores` saem como o Jackson escreve (decimal como double:
  `130.50` → `130.5`).
- Fica para depois: o front da gestão no `modul-operacao` (as rotas já existem aqui) e a aba de custo do Console
  (`UsoEntre` e `Precos` já estão no módulo, esperando o Console de Operação).

## Fase 6: virada

- [x] Script de cópia Postgres → DynamoDB, módulo a módulo, e os arquivos para o S3 local (`cmd/migrar`, removido em 09/12/2026; como
  rodar, o que fica de fora e como ler o relatório em `docs/VIRADA-DADOS.md`)
  - Lê o Postgres numa transação só de leitura (modo plataforma do RLS), monta os itens com
    `internal/<modulo>/migracao.go` (mesmas chaves, índices e resumos da API), grava com `Put` (rodar de novo não
    duplica) e confere contagens por tipo e empresa e os totais do financeiro. Divergência sai com 1.
  - Grava a marca `SISTEMA / META` (`origem = "postgres"`); recusa rodar se o `/setup` do Go já rodou.
  - Não copia sessões, refresh tokens, links de senha e e-mail, filas e idempotência: todos entram de novo.
    Estoque, operação e auditoria ficam no Postgres até terem módulo no Go.
  - Teste com o schema das migrações Flyway do Java (`cmd/migrar/testdata/flyway`, atualizar se o Java ganhar
    migração nova), duas empresas e conferência pela API do Go.
- [ ] Ensaio numa cópia do banco de produção
- [ ] e2e do front contra o Go
- [ ] Esconder no front as telas que ainda não existem no Go (operação, atividade, clientes, leads), para não mostrar erro
- [x] `deploy/docker-compose.prod.yml` com `dynamodb` (memória limitada), S3 local e `api`; imagem publicada no GHCR pelo CI
- [x] Backup consistente do SQLite do DynamoDB Local e do S3 local no cron da VPS, mais a exportação em JSON das tabelas (`cmd/exportar`); teste de restauração
- [ ] Trocar `/api/*` no Caddy para o Go. Java e Postgres parados por 30 dias para voltar atrás, se precisar (scripts e passo a passo prontos em `docs/VIRADA.md`; falta executar na janela)

Notas da 6 (produção, `docs/VIRADA.md`):
- **Pilha na VPS** em `/opt/modul-api/deploy` (cópia de `deploy/`), `.env` em `/opt/modul-api/.env` (modo 600, criado
  pelo `deploy/virada/01-criar-env.sh` a partir do `.env` do Java). Projeto compose `modul-api-prod`; containers
  `modul-api`, `modul-dynamodb` e `modul-s3`; volumes `modul-api-dynamodb` e `modul-api-s3`. Nenhuma porta publicada: a
  API entra na rede do Caddy do Java (`modul_modul-net`); DynamoDB e Garage numa rede interna sem internet.
- **Imagem**: o CI publica `ghcr.io/odanielbarbosa/modul-api:<sha>` (e `latest`) na main. Leva dois binários: `/api`
  (`/api saude` é o healthcheck: a imagem é distroless) e `/exportar`.
- **Caddy**: sobreposição `deploy/caddy/caddy-go.yml` do compose do Java (só `modul-backend:8081` → `modul-api:8081`),
  aplicada e desfeita por script, sem editar o arquivo do Java. Mudar o Caddyfile embutido em `configs:` exige
  `--force-recreate` (o compose não recria o container só por isso).
- **Backup** (`deploy/backup`): `.backup` do SQLite + `/exportar` + objetos do Garage num tar cifrado com age,
  mesmo `offsite:` do Java, 03:30 UTC; teste de restauração numa pilha temporária sem internet aos domingos.
  Testado de ponta a ponta localmente (backup, teste de restauração, restauração na pilha, troca e volta do Caddy).
- **Não existe no Go** (o que quebra na virada, lista completa no VIRADA.md): `/operacao/*` do console técnico e
  `GET /operacao/empresas` e `GET /operacao/assistente` da gestão; `POST /erros-front`, `POST /operacao/web-vitals`,
  `POST /operacao/csp`, `/readyz`; `POST /operacao/backups` (o backup do Go só grava o resumo local).

## Depois da virada (anotado para não esquecer)

Um por vez, em Go:

1. **Novidades que estavam no Java:** ~~o saldo da Lia e pacotes (worktree `wt/lia-saldo-back`)~~ (feito na fase 5), e o que mais tiver ficado parado.
2. ~~**Console de operação** (`/operacao/*`, 27 rotas)~~ (feito: `internal/operacao`, ver "Console de Operação" abaixo) e ~~**atividade** (`/atividade/*`)~~ (feito: `internal/atividade` e a trilha em `internal/auditoria`, gravada pelos módulos na mesma transação da mudança; acessos e erros vêm do Console pela `internal/operacao/api`; a trilha antiga do Postgres não é copiada).
3. ~~**Gestão de clientes** (`/rastreador-clientes/*`) e **leads**~~ (feito: `internal/leads`; dados antigos com `migrar.sh producao --modulo leads`).
4. ~~`POST /erros-front`, `POST /operacao/csp` e `POST /operacao/web-vitals`; `GET /operacao/empresas` e `GET /operacao/assistente`; `POST /operacao/backups`~~ (feito junto com o Console). O backup e o teste de restauração do Go notificam a rota (`tipo` `backup`/`restore`).
5. **Caddy neste repositório**: serviço `caddy` (perfil `caddy`) do `deploy/docker-compose.prod.yml`, mesmos volumes de certificado, troca pelo `deploy/virada/06-caddy-para-o-modul-api.sh` e volta pelo `VOLTAR-CADDY-DO-JAVA.sh --confirmar` (`docs/VIRADA.md`, passo 6; falta rodar na VPS).
6. ~~**Estoque** (`/gestao-estoque/*`)~~ (feito: `internal/estoque`, notas abaixo).

## Console de Operação ✅ (depois da virada)

- [x] As 27 rotas de `/operacao/*` do console técnico (`modul-console`), `GET /operacao/empresas` e
  `GET /operacao/assistente` da gestão (`modul-operacao`), `POST /erros-front`, `POST /operacao/web-vitals`,
  `POST /operacao/csp` e `POST /operacao/backups` (token `BACKUP_NOTIFICAR_TOKEN`). As rotas da Lia por empresa
  continuam no `cognitivo`.
- [x] Interface para a Atividade em `internal/operacao/api` (logins falhos e erros por dia da empresa), como a
  `OperacaoApi` do Java.

Notas do Console:
- **Nada é copiado do Postgres**: métricas, erros e logs nascem no Go. Os ganchos ficam no `internal/comum`:
  `app.Opcoes.AoMedir` recebe a `web.Medida` de cada requisição (rota, status, duração, código do erro, o erro
  inesperado com a pilha, as anotações do login); `logs.Copiar` manda as linhas INFO ou acima
  (`MODUL_LOGS_NO_CONSOLE`); `tarefas` guarda em memória a última execução das rotinas com trava; a `fila` ganhou
  `Listar`, `Reenviar` e o estado concluído (as telas de e-mails e de eventos).
- **Como no Java, nada é gravado por requisição**: tudo é capturado em memória e gravado em lote pela rotina (15 s;
  logs a cada 3 s), com tetos por hora (grupos de erro do navegador, chaves de segurança e de Web Vitals) e uma última
  gravação no desligamento, depois das requisições em andamento. Batimento e alertas a cada minuto e retenção às 3 h,
  com trava.
- **Retenção**: o DynamoDB Local não aplica TTL, então a rotina diária varre a tabela `operacao` (`Scan` com
  `expiraEm < agora`, manutenção) e apaga em lotes; as leituras já ignoram o que venceu. Prazos do Java: logs 7 dias,
  requisições por minuto 14, o resto 90 (backups 365). O grupo de erro vence 90 dias depois da última ocorrência e
  leva o fingerprint e as empresas afetadas junto.
- **Exclusão de empresa**: a limpeza apaga a partição dela (erros por dia, logins falhos, espelho dos grupos) e a
  ligação com os grupos (o contador de empresas afetadas desce); por 2 dias a captura em memória não grava mais nada
  dela.
- Diferenças do Java:
  - `consultas-lentas` responde `disponivel: false` sempre (não há `pg_stat_statements`); `stackOriginal` é sempre
    nulo (sem source maps no servidor), e `thread` dos logs também (Go não tem nome de thread).
  - Versão e SHA no ar são os dois o `MODUL_VERSAO` (a imagem só recebe o SHA); `construidoEm` é nulo.
  - Saúde: app, banco (`DescribeTable` da tabela `operacao`) e disco (`statfs` de `/`, DOWN abaixo de 10 MB livres,
    como o actuator; fora de unix fica `UNKNOWN`). O uptime sai do resumo do dia (minutos UP e primeiro batimento) e
    dos minutos das pontas do período.
  - O erro do backend é agrupado por `tipo@rota` (erro devolvido) ou pela primeira função nossa da pilha (pânico).
  - Endpoints de 7 e 30 dias saem do agregado por dia (o primeiro dia entra inteiro).
  - Exclusões em andamento: a exclusão do Go não guarda etapa nem linhas apagadas (`etapa` nula, `linhasApagadas` 0).
  - As filas de e-mails e de eventos são a mesma fila do Go (o e-mail é o tipo `EMAIL`); `eventoId` e `ouvinte` de
    uma entrega são o id e o tipo da mensagem.
  - Além do acesso, as rotas pedem o operador da plataforma (membro de empresa com o acesso recebe 403).

### Gestão de Estoque ✅

Módulo `internal/estoque` (no Java, `estoque`, código `ESTOQUE`), tabela `estoque`. Decisão do dono (07/12/2026): v1 só
estoque, vários locais, sem ligação com a Gestão Financeira; os dados do Postgres não são copiados (começa do zero).

- [x] `GET/POST /gestao-estoque/materiais`, `GET/PUT/DELETE /gestao-estoque/materiais/{id}`
- [x] `GET/POST /gestao-estoque/locais`, `GET/PUT/DELETE /gestao-estoque/locais/{id}`
- [x] `GET /gestao-estoque/movimentos`, `POST .../entrada`, `saida`, `transferencia`, `ajuste`, `POST .../{id}/cancelar`
- [x] `GET /gestao-estoque/saldos`
- [x] ESTOQUE no catálogo (licenciável, fora do contrato padrão); limpeza da empresa excluída (`RegistrarLimpeza`)

Notas:
- O saldo de cada material em cada local é um item (`SALDO#<material>#<local>`) mudado na mesma transação do
  movimento. A retirada leva a condição `quantidade >= pedido` (o `UPDATE ... WHERE` do Java): duas saídas ao mesmo
  tempo nunca deixam o saldo negativo. O ajuste grava com a condição "o saldo ainda é o lido" e, se outro movimento
  mudou o saldo no meio, lê e calcula de novo (no lugar do `FOR UPDATE`).
- A transação do movimento confere que o material e os locais existem e estão ativos e grava a marca de uso
  (`USO#MATERIAL#`/`USO#LOCAL#`); a exclusão confere que a marca não existe. Assim um movimento e uma exclusão ao
  mesmo tempo não deixam movimento órfão.
- As listas leem a partição (materiais, locais, saldos, movimentos) e filtram, ordenam e paginam em memória, como a
  de leads. Os nomes de material e local nas listas de saldos e movimentos vêm do cadastro na leitura (renomear vale
  na hora, como a junção do Java), sem cópia no movimento. Se a lista de movimentos de uma empresa ficar grande,
  pôr a data na SK e ler só o período.
- Nome único de material e de local por empresa, sem diferenciar maiúsculas: marca `NOME_MATERIAL#`/`NOME_LOCAL#`.
- Toda edição sobe a `versao` (no Java só quando algo muda de fato).
- O Java não tem rotina no estoque: o "abaixo do mínimo" é calculado na leitura (filtro `abaixoDoMinimo` e o selo).
- Com o ESTOQUE no catálogo, os tópicos e as ações do Estoque da Lia (`ESTOQUE.*`) voltam a aparecer, como no Java.
