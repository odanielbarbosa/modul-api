# Modelagem no DynamoDB

Como os dados ficam guardados no DynamoDB. Vale para todo módulo novo e para cada rota portada do Java. Decidido com o dono em 07/12/2026.

**Ideia central:** modelar pelo jeito do DynamoDB, não copiar as tabelas do Postgres. Nada de junção entre tabelas. Cada tela lê os dados de que precisa com uma consulta só, na partição da empresa.

## As quatro regras

### 1. Pequeno, com limite e lido junto: fica dentro do item

Listas e objetos que têm tamanho limitado e são sempre lidos com o dono ficam dentro do mesmo item, como atributos aninhados (lista ou mapa).

Exemplos:
- os acessos do usuário;
- os dados e configurações da empresa e os módulos contratados;
- as etapas do funil de leads;
- as parcelas de uma conta parcelada (até umas dezenas);
- os itens de um contrato.

Pergunta de controle: **isso passa de algumas centenas de entradas na vida da empresa?** Se sim, não vai para dentro do item (regra 2).

Os limites que mandam aqui:
- Um item tem no máximo **400 KB**.
- A gravação é cobrada pelo tamanho do item inteiro: 1 unidade a cada 1 KB. Mudar um campo de um item de 100 KB custa 100 unidades.
- Mire em itens de **até ~10 KB**.

### 2. O que cresce sem fim: vários itens na partição da empresa

Contas, movimentações de estoque, leads, histórico, anexos, eventos e qualquer coisa que só aumenta viram **um item cada**, todos debaixo da chave da empresa. A ordem vem da SK.

```
PK = EMPRESA#<empresa>        SK = CONTA#2026-12-05#<id>
PK = EMPRESA#<empresa>        SK = CONTA#2026-12-07#<id>
PK = EMPRESA#<empresa>        SK = CATEGORIA#<id>
```

- "Contas de dezembro" é uma `Query` com `begins_with(SK, "CONTA#2026-12")`, sem junção nenhuma.
- A SK começa pelo tipo e depois pelo que ordena a lista mais usada da tela (data, nome).
- Os outros jeitos de buscar (por vencimento, por cliente, por situação) viram GSIs.
- A chave é sempre montada por `dynamo.DaEmpresa`, nunca à mão (o teste de arquitetura cobra).

### 3. Duplicar em vez de relacionar

O item guarda a **cópia** do que a tela mostra de outra entidade, não só o id. A conta leva `categoriaId` **e** `categoriaNome`; o lead leva o nome do responsável.

- Ler é o tempo todo e renomear é raro. A cópia evita a segunda leitura.
- Quando a origem muda (renomeou a categoria), o módulo publica um evento na fila e um consumidor atualiza as cópias aos poucos. A tela pode mostrar o nome antigo por alguns segundos, e tudo bem.
- Entre módulos é igual: o módulo dono publica um evento ("contrato assinado") e quem precisa guarda a sua cópia. Um módulo **nunca** lê a tabela de outro (o teste de fronteira cobra).

### 4. Totais calculados na gravação

O DynamoDB não tem `SUM`, `COUNT` nem `GROUP BY`. Todo total que a tela mostra fica num **item de resumo**, atualizado na mesma transação que grava o dado:

```
PK = EMPRESA#<empresa>        SK = RESUMO#2026-12
  receitas, despesas, porCategoria{...}, quantidade
```

- A atualização usa `ADD`, que soma de forma atômica e não perde valor com duas gravações ao mesmo tempo.
- Lançar, editar, pagar ou cancelar = gravar o item + ajustar o resumo, numa `Transacao`.
- Uma rotina noturna recalcula os resumos a partir dos itens e corrige divergências (rede de segurança).

## Filtros e relatórios

- **Filtros que a tela sempre oferece** (período, situação, vencimento): GSI, com a chave começando pela empresa (`EMPRESA#<e>#VENC` + data). Cada tabela aceita até 20 GSIs, mas cada GSI cobra de novo a cada gravação, então use só os necessários.
- **Filtros livres e combinados** (categoria X do cliente Y acima de R$ 1.000): o Go lê o período da partição da empresa e filtra em memória. Para empresas pequenas e médias são poucos milhares de itens, então é rápido.
- **Paginação:** sempre com cursor (`LastEvaluatedKey`), nunca com página por número.
- **BI pesado e relatório entre empresas:** fora do DynamoDB, numa exportação. Não é coisa de agora.

## Tabelas

Uma tabela por módulo, todas com `PK`/`SK` de texto, `GSI1..n` com projeção completa e TTL no atributo `expiraEm` (`dynamo.DefinicaoDeTabela`).

| Tabela | Dentro do item | Itens na partição da empresa | Resumos |
|---|---|---|---|
| `plataforma` | usuário: acessos (os da empresa de origem), `outrasEmpresas` (conjunto) e `ultimaEmpresaId`; empresa: dados, módulos, `titularId` (vazio = titular) e, na titular, `secundarias` (conjunto) | usuários (GSI1), vínculos da pessoa com outra empresa da conta (`MEMBRO#<usuário>`: acessos e situação ali, cópia do nome/login/e-mail, no GSI1 da lista de usuários), vagas da conta (na titular), sessões (globais, com TTL) | — |
| `financeiro` | categorias e centros de custo da empresa (se ficarem pequenos); parcelas; as etiquetas da conta; os filtros salvos de cada pessoa (`FILTROS#<usuário>`, até 20) | contas, fornecedores e clientes, centros de custo, comprovantes (metadados), caixa e bancos, transferências, ocorrências dos recorrentes já lançadas ou dispensadas (`OCORRENCIA#<data>#<regra>`), linhas do extrato (`EXTRATO#<banco>#<id>`), regras do extrato por palavra (`REGRAEXTRATO#<id>`, até 200; o casamento com as linhas é feito na leitura) | por mês, por centro de custo, por categoria, por caixa ou banco (saldo), somando o valor líquido (valor − desconto + acréscimo); as etiquetas já usadas pela empresa (`ETIQUETAS`, conjunto com `ADD`, só para sugerir) |
| `estoque` | itens da requisição da obra e da entrada com nota; custo médio e último custo no material; a obra do local (cópia do id e do nome do centro de custo); as contagens do inventário | materiais, locais (com a marca do nome), movimentos (a saída com a obra: cópia do nome e o valor congelado), marcas de uso, entradas com nota (`ENTRADA#`, com os ids das contas a pagar geradas no Financeiro pela porta), requisições da obra (`REQUISICAO#`, número em `SEQ#REQUISICAO`), saídas de cada obra (`SAIDA_DA_OBRA#<centro>#<data>#<movimento>`), inventários (`INVENTARIO#<data>#<criadoEm>#<id>`) | saldo por material e local (`SALDO#<material>#<local>`, na transação do movimento); o total do material soma os locais na leitura; o custo médio muda na transação da entrada; o consumo de cada obra por material (`CONSUMO#<centro>#<material>`, na transação da saída e do cancelamento) |
| `contratos` | a parte do contrato; os avisos já enviados; "como cobra" e a retenção | contratos, alterações (histórico, com a medição aprovada e cancelada), anexos (metadados), medições (`MEDICAO#<contrato>#<id>`) | quantidade de anexos por contrato; contratos da rotina (GSI esparso); resumo das medições por contrato (`MEDICOES#<contrato>`: último número, rascunhos, aprovado e o prazo lembrado) |
| `compras` | itens do pedido (até 100) e o histórico (até 100 linhas); a cópia do fornecedor; na cotação, os itens (até 50) e as propostas (até 6, com o preço de cada item) | pedidos (`PEDIDO#<id>`), cotações (`COTACAO#<id>`), os números sequenciais (`SEQ#PEDIDO`, `SEQ#COTACAO`); "gerar pedido" grava o pedido e fecha a cotação na mesma transação | — (o resumo e os fornecedores usados somam na leitura da partição); o recebimento grava a entrada com nota no Estoque pelo `estoque/api`, com o id derivado do pedido (repetir não duplica) |
| `orcamentos` | itens do orçamento e o histórico das etapas (até 100 linhas); o próximo contato e a nota; a obra (`centroDeCustoId`) e o contrato ligados; o modelo (textos padrão) num item | orçamentos (`ORCAMENTO#<id>`), o número sequencial (`SEQ#ORCAMENTO`), a marca de retorno do orçamento aberto com próximo contato (`RETORNO#<data>#<id>`, na transação do orçamento) | — (o funil e os ganhos e perdas somam na leitura da partição; o contador "para retornar" conta as marcas até hoje) |
| `comercial` | — | leads (com a marca do CNPJ), interações, uso da busca por dia (TTL), na partição da empresa do `MODUL_COMERCIAL_EMPRESA_ID` (área do operador, `/operacao/comercial`) | — (o funil conta na leitura da partição) |
| `licencas` | as licenças e o plano da empresa (`CONTRATACAO`, um item); planos e módulos desligados (globais) | contratos (`CONTRATO#<id>`), empresas extras da conta, na titular (`EMPRESA_EXTRA#<id>`: quantidade, validade, valor/cortesia, como o pacote da Lia; revogada pelo operador = `revogadaEm`, fica no histórico e para de contar) | — (o limite de empresas soma as extras vigentes na leitura) |
| `lia` | — | uso por dia (pedidos e tokens), pacotes extras da Lia | franquia gasta no mês |
| `operacao` | configuração dos alertas (um item); grupo de erro (versões, status) | erros por dia e logins falhos por hora da empresa (TTL), espelho dos grupos de erro que a afetaram; os marcos do uso (`MARCOS`) e as respostas do Início (`QUALIFICACAO`) | requisições por minuto, hora, dia e endpoint, eventos de segurança e Web Vitals por hora, batimentos por dia (somados com `ADD` na gravação em lote, com TTL) |
| `cobranca` | a assinatura da empresa: cliente do Asaas, a vigente e a pendente (um item com versão) | cobranças do Asaas (`COBRANCA#<id>`, a última notícia do webhook) | — (vínculos globais `ASAAS_CLIENTE#`, `ASAAS_ASSINATURA#`, `ASAAS_CHECKOUT#` levam o id do Asaas à empresa; `ASAAS_EVENTO#` com TTL de 90 dias faz o webhook tratar cada evento uma vez) |
| `auditoria` | as alterações do registro (`{campo: [antes, depois]}` em JSON) e a lista dos campos | registros da trilha (`REG#<uuid v7>`: a SK ordena pelo tempo; TTL de 730 dias) | — (a lista conta na leitura do período) |
| `comunicacao` | as novidades que o usuário já viu (um conjunto de ids por usuário, `NOVIDADES_VISTAS#<usuário>`, `ADD`) | sugestões de melhoria (`SUGESTAO#<id>`, com a cópia do nome da empresa e da pessoa; GSI1 global `SUGESTOES` / `<criadoEm>#<id>` para a lista do operador, que filtra situação e módulo na leitura) | — (novidades são globais: `NOVIDADE#<id>`, GSI1 `NOVIDADES` / `<publicadaEm>#<id>`) |

**Multiempresa (plataforma e licencas).** Uma conta = a empresa titular e as secundárias (`titularId`). Os dados de
cada empresa continuam na partição dela e a empresa vem sempre do token (`POST /auth/trocar-empresa` emite outro). A
pessoa tem a empresa de ORIGEM no próprio cadastro e, em cada outra empresa da conta, um item `MEMBRO#<usuário>` na
partição dela (o que não existe = o caso de antes do multiempresa: nada a migrar). O plano e as licenças da
secundária são os da titular (licencas resolve a titular pela porta da plataforma); o limite de empresas é o do plano
(`limiteDeEmpresas`, nulo = 1) mais as empresas extras vigentes e não revogadas (`EMPRESA_EXTRA#`, na titular); o de usuários conta
as pessoas de origem de todas as empresas da conta (o vínculo não ocupa vaga) e é também o número de Uso e plano. A senha e o
e-mail valem em todas as empresas da pessoa: só mudam pela de origem, por quem tem os acessos dela também nas outras
(ou administra a titular). Inativar, editar acessos e remover vínculo nunca deixam a empresa sem ninguém ativo com
`USUARIOS_EDITAR`: a transação confere a `versao` do outro que fica.

**Quem me deve (financeiro, `devedores.go`).** Lê o índice das contas em aberto (GSI3, `PENDENTE`, por
vencimento) e as ocorrências vencidas dos recorrentes, fica com as receitas vencidas antes de hoje e agrupa por cliente na memória; o nome, o telefone e o e-mail
vêm do cadastro do cliente (um `GetItem` por cliente). Nada de varrer as pagas nem de item de resumo novo.

**DRE por competência (financeiro, `dre.go`).** De 1 a 12 meses, calculada na leitura: as contas da empresa com a
competência no intervalo (a data de vencimento pode estar em qualquer mês, então a consulta não limita a faixa de
datas, como a lista com "Período pelo: Competência") e as ocorrências em aberto dos recorrentes (as vencidas também), somadas por tipo, categoria e
mês. Fatura do cartão e conta cancelada ficam fora. Sem item de resumo novo: se a partição crescer demais, o próximo
passo é um resumo por competência e categoria gravado na transação da conta.

**Ocorrências dos recorrentes (financeiro, `ocorrencias.go`).** A regra não gera contas: as ocorrências são calculadas na leitura, do maior entre a vigência e o dia 1 do mês (de São Paulo) em que a regra foi criada até o fim pedido, e a vencida continua `PENDENTE` (atrasada) até ser paga ou dispensada. Lançar (`POST /contas` com `recorrenteId`) ou dispensar (`POST /contas-recorrentes/{id}/dispensar`, que grava a conta já `CANCELADO`) guarda na conta a data original (`ocorrencia`) e grava, na mesma transação e com `attribute_not_exists`, a marca `OCORRENCIA#<data original>#<regra>` (409 `OCORRENCIA_JA_LANCADA`): mudar o vencimento depois não traz a ocorrência de volta. A conta de antes do campo vale pelo vencimento e ganha data e marca ao ser editada. Custo: só com ocorrência candidata no período, uma consulta às marcas e outra às `CONTA#` daquelas datas (filtro `attribute_exists(recorrenteId)` no banco). Entram na lista, no Resumo, na DRE, no Quem me deve, no aviso e nos relatórios por e-mail; a régua de cobrança só vê contas lançadas, porque a trava dela é por conta.

**Estorno (financeiro, `estorno.go`).** `POST /contas/{id}/estornar` volta a conta `PAGO` a `PENDENTE` pela mesma troca de conta da baixa (resumos, rateio, saldo do banco e do cartão) e, na mesma transação, devolve a `PENDENTE` a linha do extrato ligada. A baixa guarda em `antesDaBaixa` o desconto, o acréscimo e a forma de antes, para o estorno devolver; a conta paga antes do campo fica com os atuais. A conta criada pelo "Lançar" do extrato também volta a `PENDENTE` e a linha passa a sugeri-la. Compra no cartão não se estorna (a fatura, sim).

**Extrato depois da baixa à mão (financeiro, `conciliar_pagas.go`).** A linha pendente também sugere contas já pagas: com linhas pendentes, uma consulta às `CONTA#` com vencimento até 180 dias delas, filtrada no banco por `PAGO` e pagamento até 10 dias (não há índice por data de pagamento; a paga fora dessa janela não é sugerida). `POST .../ligar` só concilia a linha; a conta sem caixa ou banco recebe o do extrato, e a versão sobe sempre, para duas linhas não ligarem a mesma conta.

**Rateio entre centros de custo (financeiro, `rateio.go`).** A conta avulsa pode se dividir entre 2 e 10 centros, por valor ou por percentual (todas as partes do mesmo jeito; a soma tem de dar o valor final ou 100%, senão 422 `RATEIO_INVALIDO`). As partes ficam DENTRO da conta (`rateio`, em centavos). O centro principal (`centroDeCustoId`) é o da maior parte (empate: a primeira) e segue no GSI1 da própria conta; cada outro centro ganha um item ponteiro `RATEIO#<conta>#<centro>` só com o GSI1 daquele centro (SK = a da conta) e `onde` (a SK da conta), gravado e apagado na mesma transação da conta. A lista por centro lê o GSI1 e troca o ponteiro pela conta (um `GetItem` por ponteiro). Os resumos por centro e por centro e categoria somam a parte de cada centro (o mesmo `somar` da conferência noturna); desconto ou juros na baixa refazem as partes na proporção (maior resto). Fluxo de caixa, por categoria e DRE filtrados por centro contam só a parte do centro. Renomear o centro acerta o nome nas partes. O parcelado e o recorrente não rateiam.

**Funcionários (financeiro, `funcionarios.go`).** O funcionário é um `FORNECEDORCLIENTE#` do tipo `FUNCIONARIO`, com função, chave Pix, salário e diária no próprio item: é o favorecido (`fornecedorOuClienteId`) das contas a pagar de salário, diária e adiantamento, então o GSI2, o resumo por fornecedor e o filtro das contas valem sem item novo. "Quanto paguei a cada funcionário" soma na leitura: os funcionários da partição e, de cada um, as contas do GSI2 pagas no período (pela data do pagamento). A lista sem tipo traz os funcionários (sugestões da conta); `tipo` CLIENTE/FORNECEDOR/AMBOS não; `funcionarios=false` os tira.

**Régua de cobrança (financeiro, `regua.go`).** A configuração da empresa é um item `REGUA` (dias antes, no dia, dias depois, assunto, texto com variáveis e "Como pagar"); ligada, entra no GSI5 (`FINANCEIRO#REGUA`) para a rotina diária das 8h achar as empresas. A rotina lê as pendentes do GSI3 na janela dos passos e, para cada conta a receber com cliente com e-mail e sem `semRegua` (atributo da conta), escolhe o passo devido (o mais recente cujo dia chegou) e grava `COBRANCA#<conta>#<passo>` com `attribute_not_exists` ANTES de mandar o e-mail: o item é o histórico e a trava (cada passo sai uma vez; se o e-mail falhar, não se repete). Até 200 e-mails por empresa por dia. Conta paga ou cancelada sai do GSI3 e não recebe nada.

**Relatórios por e-mail (financeiro, `relatorios.go`).** A escolha de cada pessoa é um item `RELATORIOS#<usuário>` (modelos, frequência, até 5 destinatários, CSV); com relatório e destinatário entra no GSI5 (`FINANCEIRO#RELATORIOS`, SK `empresa#usuário`), como o aviso de vencimento. A rotina das 7h20 (segunda: semanais; dia 1: mensais) grava `ultimoEnvio` com condição antes de mandar, para não repetir no dia. O conteúdo sai das consultas que já existem (DRE por competência, pendentes do GSI3 com as ocorrências em aberto dos recorrentes, quem me deve). "Enviar agora" conta os envios do dia num item `RELATORIOS_AGORA#<usuário>#<dia>` com `expiraEm` (até 10). O CSV vai anexo na mensagem da fila (até 200 KB).

**Contador "A conciliar" (financeiro, `contadores.go`).** Um item `CONTADOR#EXTRATO` com `pendentes`, somado (`ADD`) na mesma transação de cada mudança de linha do extrato (importar +1; conciliar, lançar ou ignorar -1; desfazer +1; excluir o caixa ou banco, menos as pendentes dele). Só vale depois de uma recontagem (`recontado`): na primeira leitura conta as linhas `EXTRATO#` e grava com condição de que o contador não tenha mudado no meio. `GET /extrato/a-conciliar` lê um item só.

**Cartão de crédito (financeiro, `cartoes.go`).** O cartão é um "caixa e banco" do tipo `CARTAO_CREDITO`, com o dia
de fechamento e o de vencimento. A compra é uma conta de despesa já paga pelo cartão (`cartaoId`, `fatura` = o mês do
vencimento da fatura em que caiu; parcelada, uma parcela por fatura). A fatura é UMA conta a pagar por cartão e mês,
com id fixo (UUID v5 do cartão com o mês), criada com a primeira compra e somada a cada compra na mesma transação; as
compras de uma fatura são lidas pela faixa de datas (dois meses antes do vencimento até ele) filtrando `fatura`.
**Sem contar duas vezes:** a compra é a despesa (entra nos resumos de centro, categoria e fornecedor, no fluxo de caixa
e no "por categoria", e tira do saldo do cartão); a fatura (`faturaDe`) fica FORA dos totais de resultado (fluxo de
caixa e "por categoria" a pulam; não tem centro nem fornecedor) e, paga, só mexe nos saldos: sai do banco e entra no
cartão, como uma transferência. A fatura e a compra não se editam nem se cancelam pelas Contas
(`CONTA_DO_CARTAO`); o cartão não paga conta nem entra em transferência (`CARTAO_NAO_PAGA_CONTA`).

**Próximo contato e obra do orçamento (orcamentos).** O orçamento guarda `proximoContato` (data) e a nota dentro do
item. O aberto (nem ganho nem perdido) com contato tem também um item `RETORNO#<data>#<id>` (o atributo
`marcaDeRetorno` do orçamento diz qual), trocado ou apagado na MESMA transação que grava o orçamento (salvar,
criar, duplicar, mudar de etapa, excluir): o contador do Início (`GET /orcamentos/para-retornar`) é uma `Query` com
`SK BETWEEN "RETORNO#" AND "RETORNO#<hoje>#~"` e `Select COUNT`, sem varrer os orçamentos nem criar GSI (a tabela não
tem índice e o `GarantirTabelas` não acrescenta GSI em tabela existente). A lista e o funil já leem a partição e
filtram `contato=RETORNAR` na memória. Ganhou: "Criar contrato" com `abrirObra` (e o Financeiro na empresa) abre a
obra no Financeiro pela porta `ObrasDoOrcamento` com um id fixo (UUID v5 do orçamento: repetir devolve a mesma obra,
nunca duas) e cria o contrato já com o `centroDeCustoId`; o orçamento guarda o id da obra. "Abrir a obra" depois do
contrato liga o contrato pela porta dos Contratos (`LigarCentroDeCusto`, só se ele ainda não tem centro).
O orçamento que já virou contrato ou abriu a obra não é excluído nem muda de etapa ou de valor; a exclusão confere a
`versao` lida (ele pode ter virado contrato no meio).

**Parcelas do contrato (contratos, `parcelas_lancadas.go`).** Nada novo é gravado: o que falta lançar sai das contas
vivas do contrato no Financeiro (`CONTRATOCONTA#`, porta `VencimentosDosContratos`). Continua da parcela seguinte à
última e recusa vencimento repetido. No contrato por medição, mudar o valor confere o `aprovado` de `MEDICOES#` na
mesma transação, e aprovar uma medição confere a `versao` do contrato: o valor nunca fica abaixo do medido.

**Cancelar a entrada inteira (estoque, `entradas_cancelar.go`).** Uma transação marca os movimentos da nota que ainda
valem, tira o saldo deles (condicionado), põe `canceladoEm` na `ENTRADA#` e cancela as contas a pagar pendentes (as
gravações vêm prontas da porta `CancelamentoDoEstoque` do Financeiro, com a versão lida). Se não couber em 100 itens
(muitas parcelas), o estoque vai primeiro e as contas em seguida; chamar de novo termina o que faltou. Conta já paga
recusa tudo.

**Material na obra (estoque, `obra.go`).** A saída pode levar a obra (um centro de custo do Financeiro, conferido
pela porta `NomeDoCentroDeCusto`; cópia do nome) e grava o valor congelado: quantidade × custo médio do material
naquele momento (o médio muda depois; a saída já gravada não). Com a obra, a mesma transação grava a cópia da saída
em `SAIDA_DA_OBRA#<centro>#<data>#<movimento>` (o consumo de um período é uma `Query` pela faixa de datas) e soma
(`ADD`) quantidade, valor e saídas em `CONSUMO#<centro>#<material>`; cancelar apaga a cópia e subtrai do resumo.
`GET /estoque/consumo` lê o resumo (sem período) ou as saídas do período, e as 50 mais recentes. **Sem contar duas
vezes:** esse consumo é só informativo; o Financeiro não o soma em nada (DRE, Resumo, resumos do centro), porque a
compra já é a despesa pela conta a pagar da entrada com nota. O local pode ser a obra (`centroDeCustoId` no local);
a saída de lá já vem com ela (o front escolhe; o servidor grava o que vier). Renomear o centro não atualiza as
cópias por enquanto (sem evento do Financeiro para isso).

**Ficha do material e inventário (estoque, `ficha.go` e `inventario.go`).** A ficha (kardex) lê os movimentos da
partição (como a lista de movimentações), fica com os do material e soma em ordem (data, `criadoEm`) o saldo depois
de cada um, por local ou no total; paginada só em ordem cronológica, com o saldo de abertura da página. O inventário
grava um AJUSTE por material com diferença, em transações de até 20 materiais (4 itens cada, mais o local), e o
registro `INVENTARIO#` (com as contagens dentro do item, até 1000) na última; o id do inventário e dos ajustes é
derivado da `Idempotency-Key`, então um pedido que roda de novo depois de falhar no meio não repete o que já gravou.
A lista dos inventários é a `Query` do prefixo ao contrário (as 20 mais recentes), sem trazer as contagens.

**Medições do contrato (contratos, `medicoes.go`).** O contrato que cobra por medição (`comoCobra` = `MEDICAO`;
vazio no item = `PARCELAS`) registra o que foi executado em cada período, em % do valor atual ou em reais (o outro sai
pela conta do meio para cima), com a retenção (caução, 0 a 30%) do contrato. Cada medição é um item
`MEDICAO#<contrato>#<id>` (poucas dezenas por contrato: a lista ordena pelo número na leitura) e o contrato tem um
item de resumo `MEDICOES#<contrato>` (último número, quantas em rascunho, o bruto aprovado em centavos e o último
prazo de pagamento), somado com `ADD` na mesma transação de cada criação, exclusão, aprovação e cancelamento — fora do
item do contrato para não brigar com a versão dele. O aprovado mais a medição não passa do valor atual
(`MEDICAO_ACIMA_DO_CONTRATO`); as aprovações do mesmo contrato passam uma de cada vez (trava) e o resumo só soma se o
aprovado ainda é o lido. Aprovada, vira UMA conta no Financeiro pela porta `ContasDasMedicoes` (o id da conta é o
UUID v5 da medição: repetir não duplica), listada nas contas do contrato como as parcelas. Cancelar cancela a conta
pendente (paga → `MEDICAO_PAGA`).

**Visão geral dos contratos (contratos, `visao_geral.go`).** Calculada na leitura, sem item de resumo novo: os
contratos da partição (a mesma consulta da lista, centenas por empresa) e os resumos `MEDICOES#` (um por contrato
que mede). O mensal leva cada valor ao mês pela periodicidade (trimestral ÷ 3, semestral ÷ 6, anual ÷ 12; o único e
os por medição ficam fora), somado em doze avos e arredondado uma vez. Os mesmos critérios viram filtros da lista
(`ativos`, `venceEmDias`, `reajusteParaAplicar`, `medicoesEmRascunho`, `comoCobra`). Se a partição crescer demais, o
próximo passo é um resumo por empresa gravado na transação do contrato.

**Campanhas (operacao, `campanhas.go`, `visitas.go`, `marcos.go`, `custos.go`).** O funil dos anúncios. O site manda o
que o visitante faz (`POST /site/eventos`, lista fechada de eventos) e a rotina grava em lote
`VISITAS#<mês>` / `<dia>#<id do evento>` por 13 meses, sem IP; pessoa = o visitante dos cookies (só com o aceite) ou a
sessão. O primeiro e o último link ficam em cookies do servidor por 90 dias (`comum/visita`) e vão para a empresa no
cadastro (`primeiraOrigem`, `origem`). A 1ª obra, a 1ª mensagem e o 1º lançamento da LIA e os dias de uso saem das
requisições que deram certo (`Medir`) para o item `MARCOS` da empresa; ativada = obra e lançamento da LIA. O gasto é
digitado (`CAMPANHA#CUSTOS`). A tela soma na leitura: poucas empresas e poucos milhares de visitas por mês; se crescer
demais, o próximo passo é um resumo por dia e link.

**Trilha de auditoria.** Quem muda uma entidade auditável (as que o Java auditava) põe o registro na mesma transação
da mudança, pela `internal/auditoria/api` (`Trilha.Itens`). A tela (`/atividade/auditoria`) lê o período pela SK e
filtra usuário, entidade e ação no DynamoDB, sem trazer as alterações (só o detalhe as lê). O módulo `atividade` não
tem tabela: lê a trilha, os usuários, as licenças e os agregados do Console pelas portas.

Os arquivos (comprovantes, anexos, o logo da empresa) ficam no S3 local. O DynamoDB guarda só o caminho e os metadados (o logo: `logoTipo` e `logoAtualizadoEm` no cadastro da empresa, arquivo em `<empresa>/plataforma/logo`).

## Antes de portar uma tela, responda

1. Quais consultas a tela faz? Cada uma tem que ser uma `GetItem` ou uma `Query` (na tabela ou num GSI). `Scan` só em rotina de manutenção.
2. O que fica dentro do item, e o que vira item próprio? (Regras 1 e 2.)
3. Que nomes de outra entidade a tela mostra? Copie-os. (Regra 3.)
4. Que totais a tela mostra? Crie o item de resumo. (Regra 4.)
5. Teste de isolamento: a empresa A pedindo o id da empresa B recebe 404.

## DynamoDB Local em produção

O dono decidiu usar o DynamoDB Local na VPS também em produção, por enquanto, sem contratar a AWS. Cuidados que isso exige:

- **Ele não é feito para produção:** é um processo só e grava num arquivo SQLite (`shared-local-instance.db`, no volume `dynamodb_data`). Não tem backup nativo nem réplica.
- **Backup:** cópia consistente do arquivo SQLite (`sqlite3 ... ".backup"` num container auxiliar, sem parar o banco) no cron de backup da VPS, mais uma exportação em JSON das tabelas pelo próprio Go, que serve também para uma futura ida para a AWS. Testar a restauração.
- **Memória:** limitar o Java dele (`-Xmx`) e o container. O volume de dados de hoje cabe com folga.
- **Ir para a AWS depois** não muda o código: basta esvaziar `DYNAMODB_ENDPOINT` e importar a exportação. Esta modelagem já é a que sai barata lá.
