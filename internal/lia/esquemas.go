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

var esquemaRegistrarConta = json.RawMessage(`{"type":"object","properties":{` +
	`"tipo":{"type":"string","minLength":1},` +
	`"valor":{"type":"number","minimum":0},` +
	`"descricao":{"type":"string","minLength":1},` +
	`"categoria":{"type":"string","minLength":1},` +
	`"dataVencimento":{"type":"string","format":"date"},` +
	`"recorrenteId":{"type":"string","format":"uuid"},` +
	`"centroDeCustoId":{"type":"string","format":"uuid","description":"Centro de custo da conta (opcional; ausente = geral da empresa; ` +
	`ao efetivar a ocorrência de um recorrente, ausente = o da regra). De outra empresa ou inexistente → 404 ` +
	`FINANCEIRO.CENTRO_DE_CUSTO_NAO_ENCONTRADO."},` +
	`"fornecedorOuClienteId":{"type":"string","format":"uuid","description":"Fornecedor ou cliente (opcional; ao efetivar um ` +
	`recorrente, ausente = o da regra). De outra empresa ou inexistente → 404 FINANCEIRO.FORNECEDOR_OU_CLIENTE_NAO_ENCONTRADO."}},` +
	`"required":["tipo","valor","descricao","categoria","dataVencimento"]}`)
