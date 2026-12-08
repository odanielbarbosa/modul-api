# Virada: cópia dos dados do Java para o Go

O `cmd/migrar` copia os dados do `modul-backend` (Postgres + pasta de arquivos) para este backend (DynamoDB + S3
local), módulo a módulo. Roda uma vez, na janela da virada (fase 6 do `docs/ROTEIRO.md`), com o Java parado.

## Como funciona

1. Abre **uma transação só de leitura** no Postgres (`REPEATABLE READ`, `default_transaction_read_only=on`): tudo é
   lido do mesmo retrato. Liga o modo plataforma do RLS (`app.plataforma = on`, só na transação) para enxergar
   todas as empresas. Por isso o usuário não precisa de `BYPASSRLS`: o `modul_app` do Java serve.
2. Monta os itens com as funções dos próprios módulos (`internal/<modulo>/migracao.go`). As chaves, os índices e os
   resumos são os mesmos que a API grava.
3. Grava com `Put`, sem condição: rodar de novo regrava os mesmos itens e **não duplica nada**.
4. Copia os comprovantes e anexos do disco do Java (`<MODUL_ARQUIVOS_DIR>/<empresa>/<pasta>/<id>`) para o S3, na mesma
   chave (`<empresa>/<pasta>/<id>`). Antes confere o tamanho e o SHA-256 guardados no banco.
5. **Confere**: lê de volta do DynamoDB as partições das empresas e as chaves globais, e compara com o que o Postgres
   implica, por tabela, tipo de item e empresa. Também soma os lançamentos no Postgres (por empresa, obra, contraparte,
   tipo e situação) e compara com os lançamentos e os itens de resumo gravados. Os arquivos são relidos do S3.
6. Imprime o relatório. Sai com **0** (tudo confere), **1** (divergência) ou **2** (erro: conexão, permissão etc.).

## O que é copiado

| Módulo | De (Postgres) | Para (DynamoDB) |
|---|---|---|
| plataforma | `empresa.empresa` | cadastro da empresa + CNPJ e domínio únicos |
| | `identidadeacesso.usuario` (operadores também) | usuário + e-mail único. **O hash BCrypt vem como está: todos entram com a mesma senha** |
| | `identidadeacesso.convite` (só o ativo) | link da empresa + apontador do hash (o SHA-256 é o mesmo: links já enviados continuam valendo) |
| | `identidadeacesso.pedido_de_acesso` | pendentes (com o marcador do e-mail) e decididos há menos de 90 dias (com o TTL da decisão) |
| | — | a marca `SISTEMA / META` (`origem = "postgres"`): o `/setup` do Go não roda depois da cópia |
| licencas | `contratolicenca.licenca` + `plano_empresa` | item `CONTRATACAO` da empresa (uma licença por módulo, o plano atribuído) |
| | `contratolicenca.contrato` | `CONTRATO#` (histórico) |
| | `contratolicenca.plano` | `PLANO#` + `CODIGO#` único |
| | `contratolicenca.modulo_desligado` | `MODULOS_DESLIGADOS` |
| financeiro | categorias, contrapartes, obras | o cadastro + o nome único de cada um |
| | `orcamento_item` | um `ORCAMENTO#` por obra |
| | `lancamento` | o lançamento (com as cópias dos nomes e os índices), o apontador do id, o parcelamento, as contas do contrato |
| | `lancamento_recorrente`, `aviso_de_vencimento`, `anexo` | regra, aviso e anexo |
| | — | os **resumos** (por obra, obra e categoria de despesa, contraparte) recalculados dos lançamentos não cancelados |
| | `shared.sequencia` | `SEQ#LANC`: o número continua de onde o Java parou |
| contratos | `contratos.contrato`, `alteracao`, `anexo` | contrato, histórico de alterações, anexos e a quantidade deles, `SEQ#CONTRATO` |
| cognitivo | `cognitivo.uso`, `franquia_mes`, `pacote` | uso por dia, franquia do mês e pacotes da Lia |
| S3 | pastas `gestaofinanceira` e `contratos` | os mesmos arquivos, na mesma chave |

Ajustes que aparecem como **aviso** no relatório (copiam, não impedem):
- **Licenças repetidas**: o Java guarda várias por módulo e empresa (uma por contrato); o Go, uma. Fica a vigente; entre
  vigentes, a de validade mais longa (sem validade = para sempre); sem vigente, a mais recente. Os contratos continuam
  todos no histórico.
- **Categoria só no texto**: no Java a categoria do lançamento é texto livre. Se o texto não está no cadastro, a cópia
  cadastra a categoria (id derivado do nome, o mesmo a cada execução).
- **Uso da Lia antigo**: dias com só o total de tokens (antes da divisão entrada/saída) têm a diferença contada como
  entrada.
- **Pedidos de acesso decididos há mais de 90 dias**: não são copiados (no Go já teriam vencido pelo TTL).

## O que não é copiado (e por quê)

- **Sessões e refresh tokens**: depois da virada **todos entram de novo** (com a mesma senha). Avisar os clientes.
- Links de redefinição de senha e de confirmação de e-mail em aberto: quem estava no meio pede de novo.
- Filas (`shared.email_pendente`, `evento_pendente`, `evento_entrega`), idempotência (`requisicao_idempotente`),
  `recurso_conhecido`: estado de processamento, efêmero.
- Convites inativos (só o link ativo vale).
- `inicio_do_aviso` do contrato: é derivado, o Go calcula.
- Estoque, operação (métricas, erros, alertas, eventos de segurança) e auditoria: ainda não há módulo no Go (ver "Depois da virada" no ROTEIRO).
- Leads (Gestão de Clientes): módulo no Go veio depois da virada; a cópia é só dele, com `migrar.sh producao --modulo leads` (precisa do Postgres de pé).
  Os dados ficam no Postgres, que fica parado e guardado.

## Como rodar em produção

### Variáveis

| Variável | O quê |
|---|---|
| `DATABASE_URL` | o Postgres do Java, p.ex. `postgres://modul_app:<senha>@postgres:5432/modul?sslmode=disable`. Basta `SELECT` (o `modul_app` tem); a cópia nunca escreve no Postgres |
| `MODUL_ARQUIVOS_DIR` (ou `--arquivos`) | a pasta dos arquivos do Java (o volume `modul-arquivos`, montado só leitura) |
| `DYNAMODB_ENDPOINT`, `AWS_REGION`, `MODUL_TABELA_PREFIXO` | as mesmas da API do Go |
| `MODUL_S3_ENDPOINT`, `MODUL_S3_BUCKET`, `MODUL_S3_CHAVE`, `MODUL_S3_SEGREDO`, `MODUL_S3_REGIAO` | as mesmas da API do Go |

`--modulo plataforma,licencas,...` limita os módulos. `--empresa <uuid>` copia só uma empresa (sem operadores,
planos e módulos desligados, que não são de empresa). `--seco` lê, monta e confere sem gravar nada (não precisa do
DynamoDB nem do S3; precisa da pasta dos arquivos).

### Ordem

1. **Ensaio** numa cópia do banco de produção: `deploy/virada/ensaio-copia-do-postgres.sh` restaura o último dump
   no banco descartável `modul_ensaio_go`, e `deploy/virada/migrar.sh ensaio` copia dele. Conferir o relatório e
   anotar o tempo.
2. Na janela: **congelar o Java** (`deploy/virada/03-congelar-java.sh`), para ninguém escrever durante a cópia. O
   Postgres fica de pé.
3. Backup do Postgres e da pasta de arquivos (o `03-congelar-java.sh` já faz).
4. `bash /opt/modul-api/deploy/virada/migrar.sh producao --seco`: tem de sair com 0. Ler os avisos.
5. A pilha Go de pé **com as tabelas vazias** (`02-subir.sh`, a API ainda fora do Caddy; não rodar o `/setup`). Se o
   ensaio gravou nela, `zerar-dados-go.sh` antes.
6. `bash /opt/modul-api/deploy/virada/migrar.sh producao`: tem de sair com 0. O relatório fica em
   `/var/lib/modul-backup/migrar-<data>.txt`.
7. Entrar com um usuário de verdade e conferir uma obra e um contrato. Trocar o `/api/*` no Caddy
   (`04-caddy-para-o-go.sh`).

O `/migrar` vem na imagem da API (não há binário para compilar e levar). O `migrar.sh` sobe um container de
passagem com ele, ligado à rede interna do Go (DynamoDB e S3) e à do Java (Postgres), com o volume `modul-arquivos`
só leitura. Monta o `DATABASE_URL` com o usuário e a senha do `.env` do Java num arquivo 600 apagado no fim (a senha
não aparece no log) e repassa os outros argumentos (`--modulo`, `--empresa`). Sai com o código do `/migrar`.

### Tempo estimado

A leitura é uma consulta por tabela. A gravação vai em 8 em paralelo, com nova tentativa quando o DynamoDB pede
calma. No teste, 73 itens e 2 arquivos levam ~2 s. A base de hoje (poucas empresas, milhares de lançamentos) deve
levar **poucos minutos**, quase tudo na gravação e na cópia dos arquivos. O ensaio dá o número real: reservar o dobro
dele na janela.

### Rodar de novo

Pode rodar quantas vezes quiser **antes** de abrir o Go para os usuários: o `Put` regrava os mesmos itens, iguais.
**Depois** que o Go recebeu escritas, não rode: a cópia sobrescreveria com o retrato do Postgres o que foi mudado
no Go (lançamentos, resumos, sequências).

A cópia se recusa a rodar se o DynamoDB já tem a marca `SISTEMA / META` sem `origem = "postgres"` (alguém rodou o
`/setup` do Go): nesse caso, apagar as tabelas e começar do zero.

## Como ler o relatório

```
Cópia Postgres → DynamoDB: cópia; módulos plataforma, ...; todas as empresas (2); 73 itens gravados em 2s

TABELA      TIPO              POSTGRES  DYNAMODB       ORIGEM
plataforma  EMAIL (global)    3         3         ok   identidadeacesso.usuario
financeiro  LANC              7         7         ok   gestaofinanceira.lancamento
financeiro  RESUMO            5         5         ok   gestaofinanceira.lancamento não cancelado (...)
s3          gestaofinanceira  1         1         ok   arquivos do disco do Java (financeiro)
...
Totais do financeiro: 2 empresa(s), ...: lançamentos por tipo e situação e resumos conferidos com as somas do Postgres.

Avisos (4, não impedem):
  - ...

Resultado: OK
```

- **TABELA / TIPO**: a tabela do Go e o tipo do item (o começo da SK na partição da empresa; `(global)` para os itens
  de chave própria, como o e-mail único). `s3` são os arquivos.
- **POSTGRES**: quantos itens o Postgres implica (linhas da tabela de origem ou uma contagem SQL, como "um por obra
  com orçamento"). **DYNAMODB**: quantos foram lidos de volta (no `--seco`, a coluna chama `A GRAVAR` e conta o que
  seria gravado). A conferência é por empresa: o total da linha pode bater e ainda haver divergência numa empresa,
  que aparece na lista de divergências.
- **ORIGEM**: de onde vem a contagem. `(nada no Postgres)` é um tipo que só existe no DynamoDB: sobra de uma cópia
  anterior ou de escrita pelo Go. É divergência (a cópia não apaga nada).
- **Avisos**: ajustes feitos na cópia (ver acima). Não mudam a saída.
- **Divergências**: contagem diferente, soma diferente (lançamentos ou resumos × Postgres), arquivo que falta no disco,
  com tamanho ou SHA-256 diferentes, ou que não voltou do S3, ou dois itens com a mesma chave. Qualquer uma faz o
  comando sair com 1: **não abrir o Go**. Corrigir a origem (ou o código) e rodar de novo.

## Os testes

`cmd/migrar/migrar_test.go` sobe um Postgres com o schema das migrações Flyway do Java, popula duas empresas, copia
para o DynamoDB Local e o Garage e confere pela API do Go: login com a senha original, lançamentos, resumos,
orçamento, contrato e alterações como o Java mostraria, comprovante e anexo baixáveis, isolamento entre as empresas.
Depois roda a cópia de novo e confere que nada duplicou.

As migrações ficam em `cmd/migrar/testdata/flyway`, extraídas do `origin/main` do `modul-backend`. Se o Java ganhar
migração nova antes da virada, atualizar (no Git Bash):

```
J=../modul-backend; git -C $J fetch; for f in $(git -C $J ls-tree -r --name-only origin/main src/main/resources/db/migration | grep '\.sql$'); do git -C $J show "origin/main:$f" > "cmd/migrar/testdata/flyway/$(basename "$f")"; done
```

(da raiz deste repositório; `J` é o clone do `modul-backend`; as subpastas por módulo do Java viram uma pasta só,
os nomes `V<versão>__` não se repetem). Depois rodar o teste e ver se a tabela nova ou a coluna nova precisa entrar na cópia.
