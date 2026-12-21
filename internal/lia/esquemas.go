package lia

import "encoding/json"

// Esquemas JSON dos Commands das ações, como o EsquemaPeloOpenApi do Java entrega ao modelo: tipos, formatos,
// obrigatórios e tamanhos do Bean Validation, objeto aninhado resolvido no lugar e sem os campos de controle
// (versao). Copiados dos snapshots docs/openapi do Java (MovimentoPeloAssistente não é corpo de rota: copiado do
// record). Ao mudar o Command no módulo dono, mude aqui também.

var esquemaCriarContrato = json.RawMessage(`{"type":"object","properties":{` +
	`"tipo":{"type":"string","minLength":1},` +
	`"titulo":{"type":"string","maxLength":200,"minLength":0},` +
	`"parte":{"type":"object","properties":{` +
	`"nome":{"type":"string","maxLength":200,"minLength":0},` +
	`"documento":{"type":"string","maxLength":20,"minLength":0},` +
	`"email":{"type":"string","maxLength":254,"minLength":0}},"required":["nome"]},` +
	`"valor":{"type":"number","minimum":0},` +
	`"periodicidade":{"type":"string"},` +
	`"dataInicio":{"type":"string","format":"date"},` +
	`"dataFim":{"type":"string","format":"date"},` +
	`"renovacaoAutomatica":{"type":"boolean"},` +
	`"mesesDeRenovacao":{"type":"integer","format":"int32"},` +
	`"indiceDeReajuste":{"type":"string"},` +
	`"diasDeAviso":{"type":"integer","format":"int32","maximum":365,"minimum":0},` +
	`"emailDeAviso":{"type":"string","maxLength":254,"minLength":0},` +
	`"observacoes":{"type":"string","maxLength":2000,"minLength":0},` +
	`"centroDeCustoId":{"type":"string","format":"uuid","description":"Centro de custo (do Financeiro) do contrato ` +
	`(opcional; exige o módulo Financeiro). De outra empresa ou inexistente → 404 CONTRATOS.CENTRO_DE_CUSTO_NAO_ENCONTRADO."}},` +
	`"required":["tipo","titulo","parte","dataInicio"]}`)

var esquemaMovimentoPeloAssistente = json.RawMessage(`{"type":"object","properties":{` +
	`"tipo":{"type":"string","description":"ENTRADA (o material chega), SAIDA (sai: uso, perda, venda), TRANSFERENCIA ` +
	`(de um local para outro) ou AJUSTE (contagem: quanto há no local).","enum":["ENTRADA","SAIDA","TRANSFERENCIA","AJUSTE"],"minLength":1},` +
	`"material":{"type":"string","description":"Nome do material, como a pessoa falou (ex.: Cimento).","minLength":1},` +
	`"local":{"type":"string","description":"Nome do local da entrada, da saída ou do ajuste (ex.: Depósito)."},` +
	`"localOrigem":{"type":"string","description":"Só na transferência: o local de onde sai."},` +
	`"localDestino":{"type":"string","description":"Só na transferência: o local para onde vai."},` +
	`"quantidade":{"type":"number","description":"Quantidade na unidade do material (entrada, saída e transferência)."},` +
	`"saldoContado":{"type":"number","description":"Só no ajuste: quanto há no local depois da contagem."},` +
	`"custoUnitario":{"type":"number","description":"Só na entrada: custo de cada unidade (opcional)."},` +
	`"data":{"type":"string","format":"date","description":"Data do movimento; não pode ser depois de hoje."},` +
	`"observacao":{"type":"string","maxLength":500,"minLength":0}},` +
	`"required":["tipo","material","data"]}`)

var esquemaCriarMaterial = json.RawMessage(`{"type":"object","properties":{` +
	`"nome":{"type":"string","maxLength":120,"minLength":0},` +
	`"codigo":{"type":"string","description":"Código interno ou do fornecedor (opcional).","maxLength":40,"minLength":0},` +
	`"unidade":{"type":"string","description":"UNIDADE, PECA, CAIXA, PACOTE, SACO, ROLO, BARRA, LATA, GALAO, PAR, ` +
	`CONJUNTO, METRO, METRO_QUADRADO, METRO_CUBICO, QUILO, TONELADA ou LITRO.","minLength":1},` +
	`"estoqueMinimo":{"type":"number","description":"Abaixo disso (somando todos os locais) o material aparece como ` +
	`\"abaixo do mínimo\" (opcional)."},` +
	`"observacao":{"type":"string","maxLength":500,"minLength":0}},` +
	`"required":["nome","unidade"]}`)

// esquemaRegistrarConta reúne os campos das três gravações do "Novo lançamento" (conta avulsa, recorrente e parcelada).
// Centro de custo e fornecedor ou cliente vão pelo NOME: quem acha no cadastro é o front, como no movimento de estoque.
var esquemaRegistrarConta = json.RawMessage(`{"type":"object","properties":{` +
	`"tipo":{"type":"string","enum":["DESPESA","RECEITA"]},` +
	`"valor":{"type":"number","minimum":0},` +
	`"descricao":{"type":"string","minLength":1},` +
	`"categoria":{"type":"string","minLength":1,"maxLength":100},` +
	`"dataVencimento":{"type":"string","format":"date","description":"Vencimento; na recorrente e na parcelada, o da primeira."},` +
	`"jaPago":{"type":"boolean","description":"true só se a pessoa disse que JÁ pagou ou JÁ recebeu; a data é a do pagamento."},` +
	`"repeticao":{"type":"string","description":"NAO (uma vez só), RECORRENTE (repete sem fim marcado) ou PARCELADO ` +
	`(número certo de parcelas).","enum":["NAO","RECORRENTE","PARCELADO"]},` +
	`"periodicidade":{"type":"string","description":"Só na recorrente: MENSAL, ANUAL ou, em qualquer outro intervalo, o que a pessoa disse (ex.: SEMANAL)."},` +
	`"diaDoMes":{"type":"integer","description":"Só se a pessoa disse o dia em que repete (\"todo dia 10\" → 10).","minimum":1,"maximum":31},` +
	`"repeteAte":{"type":"string","format":"date","description":"Só na recorrente: último dia, se a pessoa disse até quando."},` +
	`"parcelas":{"type":"integer","description":"Só na parcelada: quantas.","minimum":2,"maximum":120},` +
	`"valorEhDaParcela":{"type":"boolean","description":"Só na parcelada: true = valor é o de cada parcela; false = é o total."},` +
	`"centroDeCusto":{"type":"string","description":"Nome da obra, do veículo ou do centro de custo, como a pessoa disse."},` +
	`"fornecedorOuCliente":{"type":"string","description":"Nome da pessoa ou empresa que recebe ou paga, como a pessoa disse."},` +
	`"formaDePagamento":{"type":"string","enum":["PIX","BOLETO","DINHEIRO","CARTAO_CREDITO","CARTAO_DEBITO","TRANSFERENCIA","CHEQUE","OUTRA"]},` +
	`"competencia":{"type":"string","description":"Mês de competência (AAAA-MM), só se a pessoa disse."},` +
	`"desconto":{"type":"number","minimum":0},` +
	`"acrescimo":{"type":"number","description":"Juros ou multa.","minimum":0},` +
	`"etiquetas":{"type":"array","items":{"type":"string","maxLength":30},"maxItems":10}},` +
	`"required":["tipo","valor","descricao","categoria","dataVencimento"]}`)
