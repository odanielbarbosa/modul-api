# Virada: do Java para o Go em produção

> **Concluída.** O Go está em produção desde 07/12/2026 e o Java foi **apagado** da VPS em 08/12/2026 (containers,
> imagens e volumes do Java e do Postgres). Não há mais volta para o Java: os scripts dos passos que dependiam dele
> (`03-congelar-java`, `04-caddy-para-o-go`, `05-desligar-java`, `migrar`, `ensaio-copia-do-postgres`,
> `zerar-dados-go`, `VOLTAR-PARA-O-JAVA`, `VOLTAR-CADDY-DO-JAVA`) e a sobreposição `deploy/caddy/caddy-go.yml` saíram
> do repositório e ficam só no histórico do git, como o `cmd/migrar` (a cópia dos dados) e o `VIRADA-DADOS.md`,
> removidos em 09/12/2026. O que segue é o registro de como foi feito. No dia a dia valem o
> `02-subir.sh <sha>` (nova versão da API; volta = o mesmo comando com o SHA anterior), o `06-caddy-para-o-modul-api.sh`
> (mudança no Caddyfile) e o `conferir.sh`. A pasta `/opt/modul` continua: o compose dela sobe os fronts (app,
> `operacao.`; o `modul-console` deixou de ser servido: o `console.` só redireciona para `operacao./console`, ver "Um
> subdomínio só para o operador") e o `.env` dela guarda as chaves do backup. O Beszel (`recursos.`) saiu.

O passo a passo para o dono executar na VPS. A cópia dos dados (Postgres → DynamoDB, anexos → Garage) é do
`cmd/migrar` (removido em 09/12/2026; ver o `VIRADA-DADOS.md` no histórico do git); aqui só se diz **onde** ela entra.

**Como ler os comandos.** O terminal quebra blocos colados com várias linhas, então nada aqui tem mais de uma linha:

- **[PC]** (PowerShell, fora da sessão SSH): só o `scp` que copia a pasta `deploy/` para a VPS;
- **[VPS]** (dentro do `ssh`, como root): um comando curto que roda um script da pasta copiada.

Troque `SEU_IP` pelo endereço que você usa no `ssh` (o mesmo `root@...`). Cada script para sozinho se algo estiver
errado e diz o que fazer; nenhum imprime segredo. Os comandos de **VOLTAR ATRÁS** estão em caixas próprias.

## Como fica na VPS

| | Java (hoje) | Go (novo) |
|---|---|---|
| Pasta | `/opt/modul` (compose do `modul-backend`) | `/opt/modul-api/deploy` (cópia da pasta `deploy/` deste repo) |
| `.env` | `/opt/modul/.env` | `/opt/modul-api/.env` (modo 600, criado pelo passo 1) |
| Containers | `modul-backend`, `modul-postgres` | `modul-api`, `modul-dynamodb`, `modul-s3` (Garage) |
| Dados | volume do Postgres + volume `modul-arquivos` | volumes `modul-api-dynamodb` (SQLite) e `modul-api-s3` |
| Imagem | `ghcr.io/odanielbarbosa/modul-backend:<sha>` | `ghcr.io/odanielbarbosa/modul-api:<sha>` (CI na main) |
| Backup | `/etc/cron.d/modul-backup`, 03:15 | `/etc/cron.d/modul-api-backup`, 03:30 (mesmo age, mesmo `offsite:`) |

Na virada o Caddy continua sendo o do compose do Java (`modul-caddy`); depois dela ele passa para este repositório
(passo 6, [Caddy no modul-api](#6-caddy-no-modul-api-depois-da-virada)). A API fala com ele pela rede
`modul-api-borda` (só os dois; a API não fica na `modul_modul-net`, onde estão os outros projetos da VPS) e, fora o Caddy (80/443), **não publica porta nenhuma** no host: nem 8000 (DynamoDB), nem 3900
(Garage), nem 8081/8082 (API). O DynamoDB e o Garage ficam numa rede interna sem saída para a internet.

## 0. Pré-requisitos

- [ ] Este branch e o do `cmd/migrar` (VIRADA-DADOS.md) na `main`, com o CI verde. O CI publica a imagem
      `ghcr.io/odanielbarbosa/modul-api:<sha>`; anote o SHA completo do commit (40 caracteres).
- [ ] O front com as telas que o Go ainda não tem escondidas (console, atividade, clientes, leads) pronto para
      publicar junto com a virada (worktree `modul-frontend-wt-virada`).
- [ ] Ensaio feito (passo 3) e o tempo da cópia anotado: é ele que dá o tamanho da janela.
- [ ] Aviso aos clientes com dia e hora da janela (todos vão precisar entrar de novo, ver "O que muda").
- [ ] Na VPS, memória para as duas pilhas juntas durante o ensaio (limites do Go: 640 MB DynamoDB, 256 MB Garage,
      384 MB API; o uso real parado é ~170 MB). Confira com `free -m` e no Beszel.
- [ ] `AGE_PUBKEY`, `AGE_RESTORE_PUBKEY` e `AGE_RESTORE_IDENTITY` no `/opt/modul/.env` (os do backup do Java; o do Go
      usa os mesmos). Sem a chave de restore o teste semanal falha.
- [ ] Imagem do GHCR acessível. Se o pacote `modul-api` for privado, ou o deixe público (GitHub → Packages →
      modul-api → Package settings → Change visibility; a imagem não tem segredo), ou, na VPS, entre só para o pull:
      [VPS] `docker login ghcr.io -u odanielbarbosa` (cole um token com `read:packages` quando ele pedir a senha) e,
      depois do passo 2, [VPS] `docker logout ghcr.io`.

Copiar os scripts para a VPS (repita sempre que a pasta `deploy/` mudar):

1. [VPS] `mkdir -p /opt/modul-api`
2. [PC] `scp -r D:\modulai\modul-api\deploy root@SEU_IP:/opt/modul-api/`

## 1. Criar o `.env` da pilha Go

[VPS] `bash /opt/modul-api/deploy/virada/01-criar-env.sh`

Cria `/opt/modul-api/.env` (modo 600) a partir de `deploy/.env.exemplo`, copia do `.env` do Java o que é igual
(domínios, `JWT_SECRET`, e-mail `MAIL_*` → `SPRING_MAIL_*`, Google, chaves da Lia) e gera os segredos do Garage.
Rodar de novo só preenche o que estiver vazio. Para ver os nomes (sem valores): `grep -o '^[A-Z_0-9]*=' /opt/modul-api/.env`.

## 2. Subir a pilha Go ao lado do Java, sem tráfego

[VPS] `bash /opt/modul-api/deploy/virada/02-subir.sh <sha-completo>`

Grava `API_TAG=<sha>` no `.env`, baixa as imagens e sobe DynamoDB, Garage e API (espera todos saudáveis). O Caddy
continua mandando a `/api` para o Java. Conferir a qualquer momento (não muda nada):

[VPS] `bash /opt/modul-api/deploy/virada/conferir.sh`

Mostra os containers, o `/saude/pronto`, para onde o Caddy manda a `/api`, itens por tabela, arquivos no Garage e a
memória de cada um.

## 3. Ensaio com uma cópia do banco de produção

Sem tráfego e sem parar o Java, quantas vezes precisar:

1. [VPS] `bash /opt/modul-api/deploy/virada/ensaio-copia-do-postgres.sh` — restaura o backup do Java mais recente
   (`/var/backups/modul/modul-*.dump.age`) num banco descartável `modul_ensaio_go`, no próprio `modul-postgres`.
2. [VPS] `bash /opt/modul-api/deploy/virada/migrar.sh ensaio --seco` e depois [VPS] `bash /opt/modul-api/deploy/virada/migrar.sh ensaio`
   — o `/migrar` da imagem lendo do `modul_ensaio_go` e gravando na pilha Go (DynamoDB e Garage), como manda
   o `VIRADA-DADOS.md`. Anote quanto tempo levou.
3. [VPS] `bash /opt/modul-api/deploy/virada/conferir.sh` e a conferência própria do VIRADA-DADOS.md (contagem do
   Postgres × itens no DynamoDB, arquivos × objetos).
4. Backup e restauração da pilha Go com esses dados (prova que o backup funciona com o volume real):
   [VPS] `bash /opt/modul-api/deploy/backup/backup.sh` e depois [VPS] `bash /opt/modul-api/deploy/backup/testar-restore.sh`
5. Limpar para a próxima rodada ou para a virada:
   [VPS] `bash /opt/modul-api/deploy/virada/zerar-dados-go.sh --confirmar` (apaga os dados da pilha Go; recusa se o
   Caddy já aponta para o Go) e [VPS] `bash /opt/modul-api/deploy/virada/ensaio-copia-do-postgres.sh --apagar`.

O ensaio não testa as telas (o Caddy ainda manda tudo para o Java): as telas são conferidas na janela, logo depois do
passo 4.2, com a volta a um comando de distância.

## Checklist de conferência

Depois do ensaio (só o que dá sem tela) e na janela, depois de trocar o Caddy (tudo):

- [ ] `conferir.sh` termina com `ok` (containers saudáveis, `/saude/pronto` UP; na janela também a
      `https://<DOMAIN>/api/auth/opcoes` respondendo 200).
- [ ] Itens por tabela e arquivos batem com a conferência do VIRADA-DADOS.md.
- [ ] Entrar no app com o operador e com um usuário de empresa (todos entram de novo: senha igual à do Java).
- [ ] Gestão Financeira de uma empresa conhecida: a lista de lançamentos do mês, o resumo de uma obra e o fluxo de
      caixa batem com o que o Java mostrava (tire prints antes da janela); abrir um comprovante.
- [ ] Gestão de Contratos: a lista, um contrato e um anexo em PDF.
- [ ] A Lia responde (`/cognitivo/status`), se a chave estiver no `.env`.
- [ ] "Esqueci a senha" com uma conta sua: o e-mail chega e o link abre no domínio certo.
- [ ] `operacao.`: entrar, Empresas, Licenças, Planos, Módulos, Usuários, a Lia da empresa. ("Uso das empresas",
      "Resumo" e "Assistente" quebram: ver "O que quebra".)
- [ ] `console.` e `recursos.` (Beszel) abrem; o console mostra erro nas telas (esperado).
- [ ] Memória na VPS (Beszel) estável depois de 15 minutos de uso.

## 4. Janela da virada

Aviso no ar, de preferência fora do horário comercial. Ordem:

1. **Congelar o Java** — [VPS] `bash /opt/modul-api/deploy/virada/03-congelar-java.sh`
   Roda o backup do Java (dump cifrado e offsite: o ponto de volta) e para o `modul-backend`. A partir daqui o app
   mostra "sem conexão". O Postgres continua no ar para a cópia.

   > **VOLTAR ATRÁS (desistir aqui):** [VPS] `docker start modul-backend`

2. **Cópia final:**
   - [VPS] `bash /opt/modul-api/deploy/virada/zerar-dados-go.sh --confirmar` (tira o que sobrou do ensaio);
   - [VPS] `bash /opt/modul-api/deploy/virada/migrar.sh producao --seco` e depois [VPS] `bash /opt/modul-api/deploy/virada/migrar.sh producao`
     (o banco de produção, parado para escrita; tem de sair com 0, ver VIRADA-DADOS.md);
   - [VPS] `bash /opt/modul-api/deploy/virada/conferir.sh` e a conferência do VIRADA-DADOS.md.

   > **VOLTAR ATRÁS (desistir aqui):** [VPS] `docker start modul-backend`

3. **Trocar o Caddy** — [VPS] `bash /opt/modul-api/deploy/virada/04-caddy-para-o-go.sh`
   Antes de trocar ele confere que a API Go está saudável e alcançável pelo Caddy, que a única diferença no
   Caddyfile é `modul-backend:8081` → `modul-api:8081` nos três domínios (app, `operacao.`, `console.`) e que o
   Caddyfile novo passa no `caddy validate`. Depois recria o `modul-caddy` (1 a 2 s fora). O arquivo pronto é
   `deploy/caddy/caddy-go.yml` (já removida), uma sobreposição do compose do Java: o
   `/opt/modul/docker-compose.prod.yml` **não é editado**.

4. **Publicar o front** com as telas escondidas (deploy do `modul-frontend`, como sempre).
5. **Conferir** — [VPS] `bash /opt/modul-api/deploy/virada/conferir.sh` e o checklist acima, nas telas. Algo
   essencial errado (login, valores da financeira, arquivos)? Volte atrás já: cada minuto no Go é dado que não
   volta para o Java.
6. **Desligar o Java e trocar o backup** — [VPS] `bash /opt/modul-api/deploy/virada/05-desligar-java.sh`
   Para o `modul-postgres` (containers e volumes ficam intactos), tira o backup do Java do cron (guardado em
   `/root/modul-backup.cron.antes-da-virada`), instala o cron do Go (03:30 backup, domingo 05:00 teste de
   restauração) e roda já um backup e um teste de restauração.
7. **No GitHub do `modul-backend`:** Actions → "CI/CD" → `...` → *Disable workflow*. Um merge lá faria o deploy
   subir o Java e o Postgres de novo, e as rotinas do Java (avisos de vencimento, e-mails) rodariam em dobro sobre
   dados velhos.

## 6. Caddy no modul-api (depois da virada)

O Caddy sai do compose do Java e passa a ser o serviço `caddy` do
[`deploy/docker-compose.prod.yml`](../deploy/docker-compose.prod.yml) deste repositório. Para quem usa o site nada
muda: mesmo container (`modul-caddy`), mesmas portas (80, 443 e 443/udp), os mesmos quatro sites (app, `operacao.`,
`console.`, `recursos.`), o mesmo `import` dos sites de `/opt/caddy-sites`, os mesmos cabeçalhos e os **mesmos
certificados**: ele usa os volumes do Caddy do Java (`modul_caddy-data` e `modul_caddy-config`), então nada é
reemitido. A CSP e os outros cabeçalhos das páginas continuam no nginx de cada front.

**Rede.** O Caddy fica em duas redes: a `modul-api-borda`, só dele e da API (criada pelo compose do Go), e a
`modul_modul-net`, por onde ele chega aos fronts (`modul-frontend`,
`modul-operacao`, `modul-console`, que continuam no compose do Java e no deploy de cada repositório, sem mudança), ao
Beszel (`/opt/modul-recursos`) e aos sites de outros projetos. O compose do Go a usa como **externa**: nunca a cria
nem a apaga, e ela não depende do projeto do Java estar de pé (um `down` lá não a remove com o Caddy e a API nela).

**Quando.** Com a virada feita (o Caddy já manda a `/api` para o Go: `conferir.sh` mostra `go`), num horário calmo.
Os sites ficam fora por poucos segundos (no teste local, menos de 10).

1. [PC] `scp -r D:\modulai\modul-api\deploy root@SEU_IP:/opt/modul-api/` (a pasta `deploy/` desta versão)
2. [VPS] `bash /opt/modul-api/deploy/virada/01-criar-env.sh` — só acrescenta ao `.env` do Go o que falta
   (`RECURSOS_DOMAIN` e `CADDY_SITES_DIR`, se o `.env` do Java os tiver); não mexe no resto.
3. [VPS] `bash /opt/modul-api/deploy/virada/06-caddy-para-o-modul-api.sh`

O `06` primeiro confere, sem mexer em nada: o Caddy no ar é o do Java e já manda a `/api` para o Go; os volumes de
certificado e a pasta `/opt/caddy-sites` são os que ele usa; a API está saudável; o Caddyfile novo passa no `caddy
validate` e dá **exatamente** a mesma configuração do Caddy no ar (compara o `caddy adapt` dos dois; se algo
diferir, mostra o diff e para). Depois anota como cada site responde (código HTTP e certificado), para o Caddy do
Java, sobe o novo e confere que tudo responde igual. Se não responder igual em 40 s, **ele mesmo devolve o Caddy do
Java** e para: nesse caso não há nada a voltar. Termina com `ok` e a lista dos sites.

4. [VPS] `bash /opt/modul-api/deploy/virada/conferir.sh` e abrir no navegador o app, `operacao.`, `console.` e
   `recursos.`.

**Depois do passo 6:**

- Mudou o Caddyfile (em `configs: caddyfile` do compose deste repositório)? Copie a pasta `deploy/` e rode o mesmo
  [VPS] `bash /opt/modul-api/deploy/virada/06-caddy-para-o-modul-api.sh`: ele mostra o que muda, recria o Caddy e
  confere os sites antes e depois. Site de outro projeto (`/opt/caddy-sites`) continua sem recriar nada:
  [VPS] `docker exec modul-caddy caddy reload --config /etc/caddy/Caddyfile`.
- O `up -d caddy` do compose do `/opt/modul` para com "nome em uso": não use. O Caddy só se recria pelo `06`.
- `docker logs modul-caddy` continua igual. O Caddy só sobe pelo nome (perfil `caddy` no compose): um `up -d` da
  pilha Go sem nome de serviço não mexe nele.

### Três sites do operador: `operacao.`, `comercial.` e `console.`

Decisão de 25/12/2026, no lugar da de 08/12 logo abaixo: cada um é um front próprio (`modul-operacao`,
`modul-comercial`, `modul-console`), todos com esta API. O login é separado por subdomínio (o cookie é host-only). Ordem
para aplicar, porque cada passo depende do anterior:

1. DNS: `comercial.modul.ia.br` e `console.modul.ia.br` (registros A para a VPS).
2. [VPS] no `/opt/modul-api/.env`: `CONSOLE_DOMAIN=console.modul.ia.br` (era o domínio antigo).
3. [PC] publicar a API (`scripts/publicar-direto.sh`), que leva a pasta `deploy/` nova, e os dois fronts novos.
4. [VPS] `bash /opt/modul-api/deploy/virada/06-caddy-para-o-modul-api.sh`: recusa começar sem o DNS ou sem os
   containers; depois confere os três sites e o redirecionamento do `console.modulai.com.br`.
5. [PC] publicar o `modul-operacao` sem as telas que mudaram de site (ele redireciona os links antigos).

### Um subdomínio só para o operador (`console.` → `operacao./console`, sem `recursos.`)

Decisão de 08/12/2026: o operador usa só `operacao.modul.ia.br`. As telas do console técnico passam para o
`modul-operacao`, em `/console/...`, e o Caddy deste repositório muda assim:

- `operacao.` continua igual (front `modul-operacao` + `/api`).
- `console.` deixa de ter site próprio: responde só um redirecionamento permanente (308) para
  `https://<OPERACAO_DOMAIN>/console{uri}` (caminho e query vão junto; `console.../erros?x=1` →
  `operacao.../console/erros?x=1`). Sem `/api` e sem front; o certificado do `console.` continua sendo renovado.
- `recursos.` (Beszel) **sai**: nem bloco no Caddyfile nem `RECURSOS_DOMAIN`. O Beszel roda num compose à parte em
  `/opt/modul-recursos`, que o dono apaga (não é deste repositório). O `RECURSOS_DOMAIN` que sobrar no
  `/opt/modul-api/.env` não é mais lido; pode apagar a linha. O DNS de `recursos.` também pode sair.
- O CORS da API fica só com o app e a `operacao.`; o link dos e-mails de alerta do console (`MODUL_CONSOLE_URL`) passa a
  ser `https://<OPERACAO_DOMAIN>/console` (padrão do compose; obrigatório em prod).

Para aplicar (com o `modul-operacao` já servindo `/console`, senão o redirecionamento cai numa tela que não existe):

1. [PC] copiar a pasta `deploy/` desta versão para `/opt/modul-api/deploy/` (scp).
2. [VPS] `bash /opt/modul-api/deploy/virada/02-subir.sh <sha>` (a API com o CORS e o link novos).
3. [VPS] `bash /opt/modul-api/deploy/virada/06-caddy-para-o-modul-api.sh` (sem flag). Ele mostra o diff do
   `caddy adapt` (o bloco do `console.` trocado pelo `redir` e o do `recursos.` removido), a linha "sites que SAEM do
   Caddy: recursos.modulai.com.br" e a linha de como o `console.` tem de responder depois
   (`https://console.../ 308 ok -> https://operacao.../console/`). Sonda app, `/api`, `operacao.` e `console.`, recria
   o Caddy e exige que todos respondam igual a antes, **menos o `console.`**, que tem de responder o 308 para a
   `operacao./console/` com certificado válido. Não bateu em 40 s: mostra antes, esperado e agora e para com erro;
   para voltar, a pasta `deploy/` anterior e o mesmo `06`.
4. [VPS] `bash /opt/modul-api/deploy/virada/conferir.sh`: confere também o 308 do `console.`.
5. [VPS] Apagar o Beszel: `docker compose -f /opt/modul-recursos/docker-compose.yml down` e a pasta (é do dono, fora
   deste repositório).

## Como voltar atrás

Não há mais volta para o Java: ele foi apagado da VPS em 08/12/2026. Para voltar uma **versão** da API Go, rode o
[VPS] `bash /opt/modul-api/deploy/virada/02-subir.sh <sha anterior>`; para dados, o backup diário
(`deploy/backup/restaurar.sh`).

## O que muda para os usuários

- **Todos entram de novo.** As sessões (refresh token) não são copiadas; o token de acesso do Java vale no Go por
  até 15 min (mesmo `JWT_SECRET`), depois a tela de login aparece. A senha é a mesma.
- **Telas escondidas no app** (o Go ainda não tem): console de operação, atividade. (A gestão de clientes voltou: já tem módulo no Go.)
- **Erros do navegador, CSP e Web Vitals** deixam de chegar ao console (o front manda e o Go responde 404, sem efeito
  visível para o usuário).
- Ninguém percebe o resto: mesmas rotas, mesmo JSON, mesmos erros (é a regra do repo).

## O que quebra (rotas que o Go ainda não tem)

Levantado no `origin/main` do `modul-operacao` (7d8619d), do `modul-console` (c748a0a) e do `@modul/core` 0.1.134
que os dois usam, comparado com as rotas registradas no Go. O Caddy manda a `/api` dos três domínios para o Go, então
essas chamadas passam a dar 404.

**`operacao.` (Gestão do ModuLIA)** — os cadastros funcionam (empresas, administradores, usuários, licenças,
planos, plano da empresa, módulos da plataforma, catálogo de acessos, a Lia da empresa e os pacotes). Faltam:

| Rota | Tela |
|---|---|
| `GET /operacao/empresas` | Uso das empresas e o card de empresas do Resumo |
| `GET /operacao/assistente` | Gasto da Lia e o card do Resumo |

**`console.` (Console técnico)** — só o login funciona. Faltam todas as rotas de dados:

| Rota | Tela |
|---|---|
| `GET /operacao/visao-geral` | Visão geral |
| `GET /operacao/erros`, `GET /operacao/erros/{id}`, `PUT /operacao/erros/{id}/status` | Erros |
| `GET /operacao/logs`, `GET /operacao/logs/trace/{traceId}` | Logs |
| `GET /operacao/desempenho`, `GET /operacao/consultas-lentas` | Desempenho |
| `GET /operacao/seguranca` | Segurança |
| `GET /operacao/backups` | Backups |
| `GET /operacao/deploys` | Deploys |
| `GET /operacao/alertas`, `PUT /operacao/alertas`, `POST /operacao/alertas/teste`, `GET /operacao/alertas/disparos` | Alertas |
| `GET /operacao/emails`, `POST /operacao/emails/{id}/reenviar` | Fila de e-mails |
| `GET /operacao/eventos`, `POST /operacao/eventos/{id}/reprocessar` | Eventos |
| `GET /operacao/web-vitals` | Web Vitals |
| `GET /operacao/tarefas` | Tarefas agendadas |
| `GET /operacao/exclusoes-de-empresas` | Exclusões de empresas |

**Chamadas de fundo dos três fronts (`@modul/core`, nginx)** — sem tela quebrada, mas sem efeito:

| Rota | O que era |
|---|---|
| `POST /erros-front` | erros do navegador para o console |
| `POST /operacao/web-vitals` | métricas do navegador (só o app) |
| `POST /operacao/csp` | relatórios de CSP (o `report-uri` do nginx do front) |
| `GET /readyz` (e `/livez`) | sonda do "sem conexão" do front: no Go a saúde fica na porta de gestão (`/saude`, `/saude/pronto`), fora do Caddy. O 404 conta como "a API respondeu", então o aviso some do mesmo jeito. |

**Backup → Console (`BACKUP_NOTIFICAR_TOKEN`).** O backup e o teste de restauração da pilha Go mandam o resumo ao
`POST /operacao/backups` (`BACKUP_NOTIFICAR_URL` e `BACKUP_NOTIFICAR_TOKEN`, copiados do `.env` do Java pelo
`01-criar-env.sh`; rodar de novo é seguro) e também gravam o resumo em `/var/lib/modul-backup/ultimo-api.json` (e `historico-api.jsonl`; restauração em
`ultimo-restore-api.json`). Conferir: [VPS] `cat /var/lib/modul-backup/ultimo-api.json`. O `BACKUP_NOTIFICAR_*` do `.env`
do Java pode ficar como está (o cron do Java sai no passo 5).

Tudo isso está anotado em "Depois da virada" no [`ROTEIRO.md`](ROTEIRO.md) (console de operação, atividade,
`/erros-front`).

## Backup da pilha Go

`deploy/backup/backup.sh`, todo dia às 03:30 UTC, como root, no mesmo padrão do backup do Java (lê o `AGE_PUBKEY`,
`AGE_RESTORE_PUBKEY` e `BACKUP_OFFSITE` do `/opt/modul/.env`):

1. cópia **consistente** do `shared-local-instance.db` com o `.backup` do SQLite (API de backup online), num container
   auxiliar com o volume do DynamoDB montado, sem parar o banco; conferida com `PRAGMA integrity_check`;
2. exportação de todas as tabelas em JSON pelo `/exportar` da própria imagem da API (`cmd/exportar`: Scan paginado,
   uma linha `{"Item": ...}` em DynamoDB JSON por item, mais `manifesto.json` com contagem, chaves, GSIs e TTL; é
   também o formato do import do DynamoDB da AWS);
3. os objetos do bucket `modul` do Garage, pela API do S3 (rclone num container na rede interna);
4. tudo num `modul-api-AAAAMMDD-HHMM.tar.gz`, cifrado com age para as mesmas chaves do Java, copiado com rclone para
   o mesmo `offsite:` e guardado 14 dias em `/var/backups/modul-api`.

`deploy/backup/testar-restore.sh`, domingo às 05:00 UTC: baixa o mais recente, decifra com a chave de restore, sobe
uma pilha temporária numa rede sem internet (DynamoDB com o `.db` do backup, Garage vazio que recebe os arquivos, a
API em modo dev sem SMTP: nenhum e-mail da fila restaurada sai), confere o `/saude/pronto`, a contagem de cada tabela
(nenhuma some nem fica vazia) e a quantidade de arquivos, e apaga tudo.

Restaurar **na produção** (VPS perdida, banco corrompido):
[VPS] `AGE_IDENTITY=/caminho/da/chave bash /opt/modul-api/deploy/backup/restaurar.sh <arquivo.tar.gz.age> --confirmar`
(o banco atual fica guardado no volume como `shared-local-instance.db.antes-<data>`). Rode antes o
`testar-restore.sh <arquivo>` com o mesmo arquivo.

## Riscos

- **DynamoDB Local em produção** (decisão do dono, MODELAGEM.md): um processo, um arquivo SQLite, sem réplica. A
  perda do disco da VPS leva ao backup da noite (RPO de 24 h, como hoje no Java).
- **Voltar atrás perde o que foi gravado no Go.** Decida na janela; quanto mais tarde, mais caro.
- **A troca do Caddy é frágil** fora do script até o passo 6 (ver "Cuidado com o Caddy"); depois dele, o Caddy é
  deste repositório.
- **Console técnico e parte da gestão quebram** até portar as rotas `/operacao/*` (lista acima). Até lá: Beszel e
  `docker logs modul-api`.
- **O deploy automático do Java** precisa ficar desligado nos 30 dias (passo 4.7).
- **Memória** com as duas pilhas no ar durante o ensaio; olhar o Beszel.
- **A cópia (`cmd/migrar`) é de outra frente:** a virada só acontece com o VIRADA-DADOS.md pronto e ensaiado.
