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
- O setup ainda não grava as licenças dos módulos (fase 2, ver "Falta ligar" lá). A cópia do Postgres precisa gravar a marca
  `SISTEMA / META`, senão o `/setup` aceitaria rodar de novo.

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
  a resposta já diz os módulos e o `trialAte` como o Java. O limite de usuários do plano também não é conferido.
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
- **Licenças (fase 2):** o limite de usuários do plano (criar, ativar, aprovar → 422 `LIMITE_DE_USUARIOS`) não é
  conferido. Os acessos padrão do pedido aprovado sem `acessos` são VISUALIZAR de todos os módulos licenciáveis que o
  gestor tem (no Java, só os licenciados para a empresa hoje). Módulo desligado pelo operador também não existe ainda
  (o Java preserva os acessos dele na edição).
- Convite: `EMPRESA#<id> / CONVITE` (um ativo por empresa) + `CONVITE#<hash>` apontando para a empresa; desativado,
  some na hora (o Java guarda o inativo por 90 dias). Pedido: `EMPRESA#<id> / PEDIDO#<id>`, decidido com TTL de 90
  dias, e o marcador `PEDIDO_EMAIL#<email> / <empresa>` enquanto pendente (usado também pelo `/auth/google`).
- Limite `convite` (30 em 10 min por IP e rota) em `GET /convites/{token}` e `POST /convites/{token}/pedidos`, como
  o Java.

### 1d. Empresas ✅ (menos `POST /contratos`)
- [x] `GET/POST /empresas`, `GET/PUT/DELETE /empresas/{id}` (exclusão em etapas)
- [x] `ativar`, `inativar`, `PUT /empresas/{id}/dominio`, `POST /empresas/{id}/administrador`
- [ ] `POST /contratos`: **não é aceite dos termos** — no Java é o `ContratoController` do `contratolicenca` (cria o
  contrato de licença: `empresaId`, `inicioVigencia`, `modulos`; `LICENCAS_EDITAR`). Fica com licenças (fase 2). O
  aceite dos termos já é gravado no `POST /cadastro` (`versaoDosTermos`, 1b).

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
  trava) apaga primeiro o que os outros módulos registrarem com `RegistrarLimpeza` (hoje nenhum: cada módulo novo
  registra a sua no main) e depois usuários, e-mails únicos, convite, pedidos e, por fim, CNPJ, domínio e o cadastro.
  O progresso por etapa (que o Java guarda para o console) não é gravado; sessões e links de usuários apagados vencem
  pelo TTL.
- Trocar o domínio: mesma ressalva da 1b (a empresa e cada usuário migrado em transações separadas).

## Fase 2: licenças, planos e módulos

Módulo `internal/licencas` (no Java, `contratolicenca`), com a tabela `licencas`, e a porta `internal/licencas/api`.

- [x] `GET /plataforma/modulos` (o front chama logo depois do login; antes dava 404)
- [ ] O `POST /setup` grava o contrato e as licenças (padrão: GESTAO_FINANCEIRA): a função está pronta
  (`api.Licencas.ItensDaEmpresaNova`); falta ligar na plataforma (ver "Falta ligar" abaixo)
- [x] `GET /modulos`, `GET /modulos/catalogo` ("Minhas licenças")
- [x] `GET/POST /empresas/{empresaId}/licencas`, `suspender`, `reativar`
- [x] `GET/PUT/DELETE /empresas/{empresaId}/plano`
- [x] `GET/POST /planos`, `GET/PUT/DELETE /planos/{id}`
- [x] `PUT /plataforma/modulos/{codigo}`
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

Falta ligar (integração com a plataforma, que não foi mexida aqui):
1. **Setup**: em `plataforma.setup`, depois de validar e antes de `gravarSetup`, chamar
   `licencas.ItensDaEmpresaNova(ctx, tenant.DoCadastro(idDaEmpresa), pedido.Modulos)`; acrescentar `nova.Itens` à
   transação de `gravarSetup` (depois dos itens atuais, para os índices 0-4 do `indiceRecusado` não mudarem) e
   responder `modulos: nova.Modulos` no lugar do padrão fixo. A plataforma recebe um `api.Licencas` nas `Deps`, e o
   main passa o `modLicencas` (hoje criado depois da plataforma: inverter a ordem). Erro 422
   `CONTRATO_LICENCA.MODULO_INVALIDO` com módulo que não é de negócio, como no Java.
2. **Empresa ativa**: `licencas.Deps.Empresas` (`EmpresaAtiva(ctx, empresa)`) está `nil` no main, então conceder
   licença e atribuir plano ainda não respondem 422 `CONTRATO_LICENCA.EMPRESA_INATIVA` para empresa inexistente ou
   inativa. Quando a plataforma tiver a `api`, passar a implementação no main.
3. **Módulo desligado no `/acessos/catalogo`**: no Java o desligado some da matriz de acessos. O catálogo da
   plataforma ainda lista todos; ela pode filtrar com `api.Licencas.ModuloLigado`.
4. **Empresa nova pelo cadastro/provisionamento (1b, 1d)**: usar o mesmo `ItensDaEmpresaNova`.
5. **Exclusão da empresa (1d)**: apagar a partição `EMPRESA#<e>` da tabela `licencas`.
6. **Cópia do Postgres (fase 6)**: `contratolicenca.licenca`/`plano_empresa` → item `CONTRATACAO`; `contrato` →
   `CONTRATO#`; `plano` → `PLANO#` + `CODIGO#`; `modulo_desligado` → `MODULOS_DESLIGADOS`.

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
- `POST /contratos` (criar contrato pela tela, `LICENCAS_EDITAR`) não foi portado aqui (nenhuma tela do front o
  chama; está listado na 1d). É a mesma montagem do `ItensDaEmpresaNova`, com a vigência informada.
- O "hoje" da validade das licenças é o de São Paulo (UTC−3 fixo, sem horário de verão), como o relógio do Java.
- `MODUL_MODULOS_DESLIGADOS` (config) desliga módulos pelo ambiente, como no Java; código desconhecido ou módulo sem
  rota própria impede a subida.

## Fase 3: Gestão Financeira

- [ ] Serviço S3 local no compose e a interface de arquivos em `comum`
- [ ] Categorias, contrapartes, obras e orçamento (CRUDs)
- [ ] Lançamentos: avulso, parcelado, recorrente, editar, pagar, cancelar
- [ ] Resumo da obra com total guardado na mesma transação e conferência noturna
- [ ] Listagem com filtros e cursor, fluxo de caixa, por categoria, exportar CSV
- [ ] Comprovantes (upload, download, excluir)
- [ ] Avisos de vencimento (`/avisos/meu`) e a rotina diária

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
