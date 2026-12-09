# Nomes internos = nomes do produto

Em 09/12/2026 o código, a API e o banco passaram a usar os nomes com que os módulos são vendidos (a tela já usava).
Esta é a tabela de tradução. O comando `cmd/renomear` migra os dados gravados (seção 6).

## 1. Módulos

| Antes | Agora |
|---|---|
| módulo `GESTAO_FINANCEIRA`, recurso `GESTAO_FINANCEIRA`, acessos `GESTAO_FINANCEIRA_VISUALIZAR/_EDITAR` | `FINANCEIRO`, `FINANCEIRO_VISUALIZAR/_EDITAR` |
| módulo `LEADS`, recurso e acessos `LEADS_*` | `COMERCIAL`, `COMERCIAL_*` |
| módulo `COGNITIVO`, recurso e acessos `COGNITIVO_*`, `COGNITIVO_TETO` | `LIA`, `LIA_*`, `LIA_TETO` |
| `CONTRATOS`, `ESTOQUE`, `ATIVIDADE` | iguais |
| códigos de erro `GESTAO_FINANCEIRA.X`, `LEADS.X`, `COGNITIVO.X` | `FINANCEIRO.X`, `COMERCIAL.X`, `LIA.X` (com os termos da seção 2) |
| prefixos da API `/gestao-financeira`, `/gestao-contratos/contratos`, `/gestao-estoque`, `/rastreador-clientes`, `/cognitivo` | `/financeiro`, `/contratos`, `/estoque`, `/comercial`, `/lia` |
| OpenAPI `gestao-financeira.json`, `gestao-contratos.json`, `gestao-estoque.json`, `rastreador-clientes.json`, `cognitivo.json` | `financeiro.json`, `contratos.json`, `estoque.json`, `comercial.json`, `lia.json` (schemas com o prefixo do grupo novo: `Financeiro...`, `Contratos...`, `Estoque...`, `Comercial...`, `Lia...`) |
| pacotes Go `internal/leads`, `internal/cognitivo` | `internal/comercial`, `internal/lia` (o domínio do Comercial segue falando de *lead* e *interação*) |
| tabelas DynamoDB `leads`, `cognitivo` | `comercial`, `lia` |
| variáveis `MODUL_LEADS_*`, `MODUL_COGNITIVO_*` | `MODUL_COMERCIAL_*`, `MODUL_LIA_*` (o nome antigo ainda é lido quando o novo falta, com um aviso no log) |
| `AcaoCognitiva`, "ModulAI Cognitivo" | `AcaoDaLia`, "Lia" |
| front: libs `@modul/gestao-financeira`, `@modul/gestao-contratos`, `@modul/gestao-estoque`, `@modul/leads`, `@modul/core/cognitivo`; prefixos `gf-`, `gc-`, `ge-`, `ld-`; rotas `/gestao-financeira`, `/gestao-contratos`, `/gestao-estoque`, `/rastreador-clientes` | `@modul/financeiro`, `@modul/contratos`, `@modul/estoque`, `@modul/comercial`, `@modul/core/lia`; `fin-`, `ctr-`, `est-`, `com-`; `/financeiro`, `/contratos`, `/estoque`, `/comercial` (as antigas redirecionam) |

## 2. Termos do Financeiro

| Antes | Agora |
|---|---|
| lançamento (`Lancamento`, `lancamentoId`, `/lancamentos`) | conta (`Conta`, `contaId`, `/contas`) |
| lançamento recorrente (`/lancamentos-recorrentes`) | conta recorrente (`/contas-recorrentes`) |
| obra (`Obra`, `obraId`, `obraNome`, `semObra`, `/obras`) | centro de custo (`CentroDeCusto`, `centroDeCustoId`, `centroDeCustoNome`, `semCentroDeCusto`, `/centros-de-custo`) |
| contraparte (`Contraparte`, `contraparteId`, `contraparteNome`, `/contrapartes`) | fornecedor ou cliente (`FornecedorOuCliente`, `fornecedorOuClienteId`, `fornecedorOuClienteNome`, `/fornecedores-e-clientes`) |
| painel | resumo |
| erros `LANCAMENTO_*`, `OBRA_*`, `PERIODO_DA_OBRA_INVALIDO`, `CONTRAPARTE_*`, `REGISTRAR_LANCAMENTO` | `CONTA_*`, `CENTRO_DE_CUSTO_*`, `PERIODO_DO_CENTRO_DE_CUSTO_INVALIDO`, `FORNECEDOR_OU_CLIENTE_*`, `REGISTRAR_CONTA` |
| o tipo `OBRA` do centro de custo, `ESCRITORIO`, `VEICULO`, `OUTRO` | iguais (é o tipo, não a entidade) |
| conta bancária, transferência, categoria, orçamento, comprovante, parcelamento | iguais |

O Contratos também troca `obraId` por `centroDeCustoId` e `/contratos/{id}/lancamentos` por `/contratos/{id}/contas`.

## 3. Chaves e atributos do DynamoDB (tabela `financeiro`)

| Antes | Agora |
|---|---|
| `LANC#`, `LANCID#`, `CONTRATOLANC#` | `CONTA#`, `CONTAID#`, `CONTRATOCONTA#` |
| `OBRA#`, `OBRANOME#` | `CENTRO#`, `CENTRONOME#` |
| `CONTRAPARTE#`, `CONTRAPARTENOME#` | `FORNECEDORCLIENTE#`, `FORNECEDORCLIENTENOME#` |
| `RESUMO#CONTA#` (saldo da conta bancária) | `RESUMO#CONTABANCARIA#` (o `RESUMO#CONTA...` ficaria ambíguo com a conta) |
| atributos `obraId`, `obraNome`, `contraparteId`, `contraparteNome`, `lancamentoId` | `centroDeCustoId`, `centroDeCustoNome`, `fornecedorOuClienteId`, `fornecedorOuClienteNome`, `contaId` |
| a mesma troca dentro das chaves dos GSIs | idem |

As demais chaves (`CATEGORIA#`, `CONTABANCARIA#`, `TRANSF#`, `ORCAMENTO#`, `RECORRENTE#`, `PARCELAMENTO#`, `ANEXO#`,
`AVISO#`, `SEQ#`, os outros `RESUMO#`) ficam iguais, salvo onde levam um dos termos acima.

## 4. Auditoria

As entidades e os campos gravados na trilha seguem os nomes novos; a migração reescreve os registros antigos
(módulo, entidade e nomes de campo), para a Atividade mostrar o histórico inteiro com os rótulos de hoje.

## 5. Ordem do deploy

Corte único (quebra de contrato), com o sistema parado poucos minutos: backup das tabelas, parar a API,
`renomear --seco` (mostra o que muda), `renomear` (grava), subir a API, o front e o app de gestão novos.

### Como rodar na VPS

Um comando por linha, cada um digitado sozinho (nada de colar bloco). `<sha>` é o SHA completo (40 caracteres) do
commit da versão nova, com a imagem já publicada pelo CI. [PC] = PowerShell do computador, FORA da sessão SSH (dê
`exit` antes); [VPS] = na sessão SSH, como root.

1. [PC] Levar a pasta `deploy/` nova (traz o `deploy/renomear.sh`):
   `scp -r D:\modulai\modul-api\deploy root@SEU_IP:/opt/modul-api/`
2. [VPS] Backup das tabelas (o mesmo do cron: cópia do SQLite do DynamoDB, JSON das tabelas e arquivos, cifrado e
   offsite), com a API ainda no ar: `bash /opt/modul-api/deploy/backup/backup.sh` — tem de terminar com "ok".
3. [VPS] Parar a API (o DynamoDB continua no ar): `docker stop modul-api`
4. [VPS] Simular: `bash /opt/modul-api/deploy/renomear.sh <sha> --seco` — mostra, por tabela, quantos itens mudam e
   de que jeito, e termina com `total: N itens a gravar, 0 conflito(s)`.
5. [VPS] Gravar: `bash /opt/modul-api/deploy/renomear.sh <sha>` — o mesmo resumo, com "gravados". Rodar de novo não
   muda nada (`total: 0 itens gravados`; as cópias de `leads` e `cognitivo` aparecem como "já copiados antes").
6. [VPS] Subir a versão nova: `bash /opt/modul-api/deploy/virada/02-subir.sh <sha>`, depois o front e o app de gestão.
7. [VPS] Conferir: `bash /opt/modul-api/deploy/virada/conferir.sh`

Os resumos ficam em `/var/lib/modul-backup/renomear-<data>.txt`. Deu erro ou CONFLITO no passo 4 ou 5: não suba a
versão nova; a antiga volta com `docker start modul-api` (o que já foi migrado fica migrado e a versão antiga não o
lê: para desfazer, o backup do passo 2, `deploy/backup/restaurar.sh`).

A versão do cadastro de quem tinha acesso a Financeiro, Comercial ou Lia sobe (os acessos mudaram de nome): o token
de acesso antigo deixa de valer, como quando o administrador troca os acessos de alguém, e a sessão renova pelo
refresh com os acessos novos.

## 6. `cmd/renomear`

Idempotente (rodar duas vezes não muda nada na segunda): copia `leads` → `comercial` e `cognitivo` → `lia` (as
antigas ficam, para conferência, e saem à mão depois), reescreve as chaves e os atributos da tabela `financeiro` e o
`obraId` dos contratos, troca os códigos de módulo e de acesso nas licenças, nos planos e nos usuários, e reescreve a
trilha de auditoria. `--seco` só conta. Lê `DYNAMODB_ENDPOINT`, `AWS_REGION` e `MODUL_TABELA_PREFIXO`, como a API.

Item com chave nova: o novo é gravado e o antigo apagado na mesma transação (uma queda no meio não perde item). Item
cujo formato novo já existe ao lado do antigo não é sobrescrito: aparece como CONFLITO no resumo, o resto migra e o
comando termina com erro.

| Tabela | O que muda |
|---|---|
| `leads` → `comercial` | cópia igual |
| `cognitivo` → `lia` | cópia igual, menos o teto do dia: `COGNITIVO_TETO#<dia>` / `COGNITIVO_TETO` → `LIA_TETO#<dia>` / `LIA_TETO` |
| `financeiro` | as SKs da seção 3 (`SEQ#LANC` → `SEQ#CONTA`, `RESUMO#OBRA#<id>[#CAT#<cat>]` → `RESUMO#CENTRO#...` etc.); `GSI1PK` `...#OBRA#<id>` → `...#CENTRO#<id>`, `GSI2PK` `...#CONTRAPARTE#<id>` → `...#FORNECEDORCLIENTE#<id>`; `GSI1SK`/`GSI2SK`/`GSI4SK` (a SK da conta) e `GSI5SK` (`<empresa>#<SK do resumo>`); o ponteiro `onde` do `CONTAID#`; os atributos da seção 3 nas contas, regras recorrentes, orçamentos e anexos |
| `contratos` | `obraId` → `centroDeCustoId` |
| `licencas` | o mapa `licencas` da `CONTRATACAO` (chave e `modulo`), os `modulos` dos planos e os módulos desligados (`MODULOS_DESLIGADOS` / `<código>`) |
| `plataforma` | os `acessos` de cada usuário (e a `versao` do cadastro sobe) |
| `auditoria` | `modulo` (`gestaofinanceira` → `financeiro`, `leads` → `comercial`), `entidade` do Financeiro (`lancamento` → `conta`, `lancamento_recorrente` → `conta_recorrente`, `obra` → `centro_de_custo`, `contraparte` → `fornecedor_ou_cliente`), o `entidadeId` da licença (o código do módulo), os nomes em `campos` e em `alteracoes`, e os valores dos campos `modulo` (licença) e `acessos` (usuário) |
| `operacao` | o módulo no fim da SK de `REQMIN#`, `REQHORA#`, `REQDIA#` e `ERRODIA#`, e o atributo `modulo` (medidas, grupos de erro, logs) |
| `comum` (fila) | o `tipo` das mensagens `FINANCEIRO.OBRA_RENOMEADA` → `FINANCEIRO.CENTRO_DE_CUSTO_RENOMEADO` e `FINANCEIRO.CONTRAPARTE_RENOMEADA` → `FINANCEIRO.FORNECEDOR_OU_CLIENTE_RENOMEADO` (o corpo não mudou) |

Ficam como estão: a idempotência (24 h), a pasta `gestaofinanceira` do S3, a `rota` gravada nas medidas por endpoint
e o `codigo`/mensagem dos grupos de erro do Console (históricos, com o nome da época), a cobrança (não guarda código
de módulo) e as `ANEXO#<conta>#<id>` (já levavam só o id).
