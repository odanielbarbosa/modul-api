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

## 6. `cmd/renomear`

Idempotente (rodar duas vezes não muda nada na segunda): copia `leads` → `comercial` e `cognitivo` → `lia` (as
antigas ficam, para conferência, e saem à mão depois), reescreve as chaves e os atributos da tabela `financeiro` e o
`obraId` dos contratos, troca os códigos de módulo e de acesso nas licenças, nos planos, na cobrança e nos usuários, e
reescreve a trilha de auditoria. `--seco` só conta.
