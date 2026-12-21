package lia

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Bateria com o modelo DE VERDADE: comandos completos e picados, do jeito que se fala, com o lançamento esperado campo a
// campo. Gasta tokens, então só roda pedida (nunca no CI), com a DEEPSEEK_API_KEY no ambiente:
//
//	MODUL_TESTE_IA_REAL=1 go test ./internal/lia -run TestIAReal -count=1 -v
//
// Só frases inventadas, nunca dado de cliente. Rode antes de publicar mudança na instrução, no esquema ou no modelo.

// esperado: os campos do lançamento. O que não está aqui e aparecer foi inventado (menos a categoria, que é deduzida).
type esperado map[string]any

// fala é uma mensagem da pessoa e como o lançamento fica depois dela.
type fala struct {
	texto string
	// quer é o lançamento inteiro depois desta fala; nil = não confere.
	quer esperado
	// resto = o que a frase ainda pede ("…e 120 do mercado"): cada pedaço tem de estar lá; vazio = não pode ter resto.
	resto []string
	// novo = tem de ser outro lançamento; senão, da 2ª fala em diante, tem de completar ou corrigir o anterior.
	novo bool
	// tipo da resposta, quando não é ACAO ("*" = qualquer uma, desde que não perca o pedido).
	tipo string
}

var completos = []fala{
	{texto: "adicione uma despesa para padaria no valor de R$ 75 e é recorrente, na categoria Alimentação",
		quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "repeticao": "RECORRENTE"}},
	{texto: "eu quero que adicione uma despesa para padaria no valor de R$ 75 reais e ela é recorrente e a categoria é marketing",
		quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Marketing", "repeticao": "RECORRENTE"}},
	{texto: "oi lia tudo bem eu queria que você lançasse pra mim uma despesa de setenta e cinco reais da padaria",
		quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
	{texto: "bota aí duzentos conto de gasolina que paguei ontem no débito",
		quer: esperado{"jaPago": true, "tipo": "DESPESA", "valor": 200, "descricao": "gasolina", "categoria": "Combustível", "dataVencimento": "2026-12-15", "formaDePagamento": "CARTAO_DEBITO"}},
	{texto: "lança uma conta de luz de 320,50 vencendo dia 22 na categoria água e luz",
		quer: esperado{"tipo": "DESPESA", "valor": 320.5, "descricao": "luz", "categoria": "Água e luz", "dataVencimento": "2026-12-22"}},
	{texto: "cadastra uma despesa recorrente de aluguel de 2 mil reais todo dia 10 para o fornecedor Imobiliária Sol no boleto",
		quer: esperado{"tipo": "DESPESA", "valor": 2000, "descricao": "aluguel", "categoria": "Aluguel", "dataVencimento": "2027-01-10", "repeticao": "RECORRENTE", "fornecedorOuCliente": "Imobiliária Sol", "formaDePagamento": "BOLETO"}},
	{texto: "despesa parcelada em 12 vezes de 350 reais do notebook no cartão de crédito começando dia 20",
		quer: esperado{"tipo": "DESPESA", "valor": 350, "descricao": "notebook", "dataVencimento": "2026-12-20", "repeticao": "PARCELADO", "parcelas": 12, "valorEhDaParcela": true, "formaDePagamento": "CARTAO_CREDITO"}},
	{texto: "comprei seis mil reais de ferro parcelado em 4 vezes pra obra do Marcos",
		quer: esperado{"tipo": "DESPESA", "valor": 6000, "descricao": "ferro", "categoria": "Material", "repeticao": "PARCELADO", "parcelas": 4, "valorEhDaParcela": false, "centroDeCusto": "Marcos"}},
	{texto: "recebi mil e quinhentos do cliente Pedro Alves no pix hoje pela pintura",
		quer: esperado{"jaPago": true, "tipo": "RECEITA", "valor": 1500, "descricao": "pintura", "dataVencimento": "2026-12-16", "fornecedorOuCliente": "Pedro Alves", "formaDePagamento": "PIX"}},
	{texto: "lança uma receita mensal de 4 mil do cliente Acme, contrato de manutenção, todo dia 5 até dezembro de 2027",
		quer: esperado{"tipo": "RECEITA", "valor": 4000, "descricao": "manutenção", "dataVencimento": "2027-01-05", "repeticao": "RECORRENTE", "repeteAte": "2027-12", "fornecedorOuCliente": "Acme"}},
	{texto: "ipva de 1.850 todo ano dia 20 de janeiro categoria impostos",
		quer: esperado{"tipo": "DESPESA", "valor": 1850, "descricao": "ipva", "categoria": "Impostos", "dataVencimento": "2027-01-20", "repeticao": "RECORRENTE", "periodicidade": "ANUAL"}},
	{texto: "despesa de frete 500 com desconto de 50 competência de novembro com a etiqueta urgente",
		quer: esperado{"tipo": "DESPESA", "valor": 500, "descricao": "frete", "desconto": 50, "competencia": "2026-11", "etiquetas": "urgente"}},
	{texto: "paguei a internet atrasada 120 reais mais 8 de multa no pix",
		quer: esperado{"jaPago": true, "tipo": "DESPESA", "valor": 120, "descricao": "internet", "acrescimo": 8, "formaDePagamento": "PIX"}},
	{texto: "salário da Ana 2.350,75 todo mês dia 5 por transferência",
		quer: esperado{"tipo": "DESPESA", "valor": 2350.75, "descricao": "salário", "categoria": "Salários", "dataVencimento": "2027-01-05", "repeticao": "RECORRENTE", "fornecedorOuCliente": "Ana", "formaDePagamento": "TRANSFERENCIA"}},
	{texto: "coloca pra mim uma despesa de cento e vinte reais de mercado, não, cento e trinta, no dinheiro",
		quer: esperado{"tipo": "DESPESA", "valor": 130, "descricao": "mercado", "categoria": "Alimentação", "formaDePagamento": "DINHEIRO"}},
	{texto: "anota que eu tenho que pagar 900 do seguro do carro na sexta",
		quer: esperado{"tipo": "DESPESA", "valor": 900, "descricao": "seguro", "dataVencimento": "2026-12-18"}},
	{texto: "academia 99,90 por mês",
		quer: esperado{"tipo": "DESPESA", "valor": 99.9, "descricao": "academia", "repeticao": "RECORRENTE"}},
	{texto: "parcela do caminhão 48 vezes de 3 mil todo dia 15 categoria financiamento",
		quer: esperado{"tipo": "DESPESA", "valor": 3000, "descricao": "caminhão", "categoria": "Financiamentos", "dataVencimento": "2027-01-15", "repeticao": "PARCELADO", "parcelas": 48, "valorEhDaParcela": true}},
	{texto: "vendi um portão por 2.800 em duas vezes pro seu Jorge",
		quer: esperado{"tipo": "RECEITA", "valor": 2800, "descricao": "portão", "repeticao": "PARCELADO", "parcelas": 2, "valorEhDaParcela": false, "fornecedorOuCliente": "Jorge"}},
	{texto: "despesa de 45 reais de estacionamento no centro de custo Escritório",
		quer: esperado{"tipo": "DESPESA", "valor": 45, "descricao": "estacionamento", "centroDeCusto": "Escritório"}},
	{texto: "gastei 60 com uber amanhã eu pago",
		quer: esperado{"tipo": "DESPESA", "valor": 60, "descricao": "uber", "dataVencimento": "2026-12-17"}},
	{texto: "despesa fixa de contador 450 reais vencimento todo dia 8 na categoria serviços contábeis",
		quer: esperado{"tipo": "DESPESA", "valor": 450, "descricao": "contador", "categoria": "Serviços contábeis", "dataVencimento": "2027-01-08", "repeticao": "RECORRENTE"}},
	{texto: "uma despesa de padaria de 75 e não é recorrente",
		quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
	{texto: "despesa um milhão duzentos e cinquenta mil reais terreno",
		quer: esperado{"tipo": "DESPESA", "valor": 1250000, "descricao": "terreno"}},
	{texto: "recorrente categoria alimentação setenta e cinco reais padaria despesa",
		quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "repeticao": "RECORRENTE"}},
	{texto: "é o seguinte eu tive um gasto ali né na oficina do Beto trocou o óleo do carro deu duzentos e oitenta reais passei no crédito",
		quer: esperado{"jaPago": true, "tipo": "DESPESA", "valor": 280, "descricao": "óleo", "fornecedorOuCliente": "Beto", "formaDePagamento": "CARTAO_CREDITO"}},
	{texto: "conta de agua 180 todo mes vence dia 7 categoria agua e luz obra do joao",
		quer: esperado{"tipo": "DESPESA", "valor": 180, "descricao": "agua", "categoria": "Água e luz", "dataVencimento": "2027-01-07", "repeticao": "RECORRENTE", "centroDeCusto": "joao"}},
	{texto: "despesa padaria setenta e cinco recorente todo mez",
		quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "repeticao": "RECORRENTE"}},
	{texto: "diária do pedreiro Zé 220 paguei hoje em dinheiro na obra da Vila Nova",
		quer: esperado{"jaPago": true, "tipo": "DESPESA", "valor": 220, "descricao": "diária", "fornecedorOuCliente": "Zé", "formaDePagamento": "DINHEIRO", "centroDeCusto": "Vila Nova"}},
	{texto: "recebi o aluguel da casa 1.300 do inquilino Marcelo todo dia 5",
		quer: esperado{"jaPago": true, "tipo": "RECEITA", "valor": 1300, "descricao": "aluguel", "fornecedorOuCliente": "Marcelo", "dataVencimento": "2027-01-05", "repeticao": "RECORRENTE"}},
	{texto: "tenho que receber 5 mil da construtora Horizonte dia 30",
		quer: esperado{"tipo": "RECEITA", "valor": 5000, "descricao": "Horizonte", "fornecedorOuCliente": "Horizonte", "dataVencimento": "2026-12-30"}},
	{texto: "lança 75 da padaria e 120 do mercado", resto: []string{"120", "mercado"},
		quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
	{texto: "paguei ontem no pix 200 de gasolina, 35 de pedágio e 60 de almoço", resto: []string{"35", "pedágio", "60", "almoço", "ontem", "pix"},
		quer: esperado{"jaPago": true, "tipo": "DESPESA", "valor": 200, "descricao": "gasolina", "categoria": "Combustível", "dataVencimento": "2026-12-15", "formaDePagamento": "PIX"}},
	{texto: "duas despesas recorrentes: aluguel 2000 e internet 110", resto: []string{"110", "internet", "recorrente"},
		quer: esperado{"tipo": "DESPESA", "valor": 2000, "descricao": "aluguel", "categoria": "Aluguel", "repeticao": "RECORRENTE"}},
	{texto: "despesa de 500 de areia e cimento", quer: esperado{"tipo": "DESPESA", "valor": 500, "descricao": "areia", "categoria": "Material"}},
	{texto: "paguei 1.200 de areia ontem",
		quer: esperado{"tipo": "DESPESA", "valor": 1200, "descricao": "areia", "categoria": "Material", "dataVencimento": "2026-12-15", "jaPago": true}},
	{texto: "tenho que pagar 1.200 de areia amanhã",
		quer: esperado{"tipo": "DESPESA", "valor": 1200, "descricao": "areia", "categoria": "Material", "dataVencimento": "2026-12-17"}},
	{texto: "oi", tipo: TipoAjuda},
	{texto: "bom dia lia", tipo: TipoAjuda},
	{texto: "me conta uma piada", tipo: TipoForaDoEscopo},
	{texto: "comprei 10 sacos de cimento por 380 reais, despesa",
		quer: esperado{"tipo": "DESPESA", "valor": 380, "descricao": "cimento", "categoria": "Material"}},
}

var picados = [][]fala{
	{{texto: "eu quero adicionar uma despesa", quer: esperado{"tipo": "DESPESA"}},
		{texto: "75 reais", quer: esperado{"tipo": "DESPESA", "valor": 75}},
		{texto: "padaria", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "a categoria é marketing", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Marketing"}},
		{texto: "ela é recorrente", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Marketing", "repeticao": "RECORRENTE"}}},
	{{texto: "adiciona uma despesa", quer: esperado{"tipo": "DESPESA"}},
		{texto: "o nome é conserto do telhado", quer: esperado{"tipo": "DESPESA", "descricao": "conserto do telhado"}},
		{texto: "o valor é mil e duzentos", quer: esperado{"tipo": "DESPESA", "descricao": "conserto do telhado", "valor": 1200}},
		{texto: "divide em 3 vezes", quer: esperado{"tipo": "DESPESA", "descricao": "conserto do telhado", "valor": 1200, "repeticao": "PARCELADO", "parcelas": 3, "valorEhDaParcela": false}},
		{texto: "no cartão de crédito", quer: esperado{"tipo": "DESPESA", "descricao": "conserto do telhado", "valor": 1200, "repeticao": "PARCELADO", "parcelas": 3, "valorEhDaParcela": false, "formaDePagamento": "CARTAO_CREDITO"}}},
	{{texto: "quero lançar uma coisa", tipo: "*"}, {texto: "despesa", quer: esperado{"tipo": "DESPESA"}},
		{texto: "gasolina", quer: esperado{"tipo": "DESPESA", "descricao": "gasolina", "categoria": "Combustível"}},
		{texto: "cento e cinquenta", quer: esperado{"tipo": "DESPESA", "descricao": "gasolina", "categoria": "Combustível", "valor": 150}},
		{texto: "foi ontem", quer: esperado{"tipo": "DESPESA", "descricao": "gasolina", "categoria": "Combustível", "valor": 150, "dataVencimento": "2026-12-15"}},
		{texto: "e foi no pix", quer: esperado{"tipo": "DESPESA", "descricao": "gasolina", "categoria": "Combustível", "valor": 150, "dataVencimento": "2026-12-15", "formaDePagamento": "PIX"}}},
	{{texto: "recebi um dinheiro", quer: esperado{"jaPago": true, "tipo": "RECEITA"}},
		{texto: "800", quer: esperado{"jaPago": true, "tipo": "RECEITA", "valor": 800}},
		{texto: "foi da venda de uma mesa", quer: esperado{"jaPago": true, "tipo": "RECEITA", "valor": 800, "descricao": "mesa", "categoria": "Vendas"}},
		{texto: "do cliente Carlos", quer: esperado{"jaPago": true, "tipo": "RECEITA", "valor": 800, "descricao": "mesa", "categoria": "Vendas", "fornecedorOuCliente": "Carlos"}}},
	{{texto: "despesa de aluguel", quer: esperado{"tipo": "DESPESA", "descricao": "aluguel", "categoria": "Aluguel"}},
		{texto: "dois mil", quer: esperado{"tipo": "DESPESA", "descricao": "aluguel", "categoria": "Aluguel", "valor": 2000}},
		{texto: "todo dia 10", quer: esperado{"tipo": "DESPESA", "descricao": "aluguel", "categoria": "Aluguel", "valor": 2000, "dataVencimento": "2027-01-10", "repeticao": "RECORRENTE"}},
		{texto: "muda pra dia 12", quer: esperado{"tipo": "DESPESA", "descricao": "aluguel", "categoria": "Aluguel", "valor": 2000, "dataVencimento": "2027-01-12", "repeticao": "RECORRENTE"}},
		{texto: "até junho", quer: esperado{"tipo": "DESPESA", "descricao": "aluguel", "categoria": "Aluguel", "valor": 2000, "dataVencimento": "2027-01-12", "repeticao": "RECORRENTE", "repeteAte": "2027-06"}}},
	{{texto: "despesa da padaria de 75", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "despesa do mercado de 120", novo: true, quer: esperado{"tipo": "DESPESA", "valor": 120, "descricao": "mercado", "categoria": "Alimentação"}},
		{texto: "essa do mercado foi 130", quer: esperado{"tipo": "DESPESA", "valor": 130, "descricao": "mercado", "categoria": "Alimentação"}},
		{texto: "agora uma de 50 de farmácia", novo: true, quer: esperado{"tipo": "DESPESA", "valor": 50, "descricao": "farmácia"}}},
	{{texto: "quero cadastrar uma despesa recorrente", quer: esperado{"tipo": "DESPESA", "repeticao": "RECORRENTE"}},
		{texto: "internet", quer: esperado{"tipo": "DESPESA", "repeticao": "RECORRENTE", "descricao": "internet"}},
		{texto: "cento e dez reais", quer: esperado{"tipo": "DESPESA", "repeticao": "RECORRENTE", "descricao": "internet", "valor": 110}},
		{texto: "vence todo dia 20", quer: esperado{"tipo": "DESPESA", "repeticao": "RECORRENTE", "descricao": "internet", "valor": 110, "dataVencimento": "2026-12-20"}},
		{texto: "na verdade não é recorrente não", quer: esperado{"tipo": "DESPESA", "descricao": "internet", "valor": 110, "dataVencimento": "2026-12-20"}}},
	{{texto: "lança uma despesa parcelada", quer: esperado{"tipo": "DESPESA", "repeticao": "PARCELADO"}},
		{texto: "geladeira", quer: esperado{"tipo": "DESPESA", "repeticao": "PARCELADO", "descricao": "geladeira"}},
		{texto: "10 vezes de 320", quer: esperado{"tipo": "DESPESA", "repeticao": "PARCELADO", "descricao": "geladeira", "parcelas": 10, "valor": 320, "valorEhDaParcela": true}},
		{texto: "a primeira é dia 5 de janeiro", quer: esperado{"tipo": "DESPESA", "repeticao": "PARCELADO", "descricao": "geladeira", "parcelas": 10, "valor": 320, "valorEhDaParcela": true, "dataVencimento": "2027-01-05"}}},
	{{texto: "uma despesa de 400", quer: esperado{"tipo": "DESPESA", "valor": 400}},
		{texto: "areia", quer: esperado{"tipo": "DESPESA", "valor": 400, "descricao": "areia", "categoria": "Material"}},
		{texto: "é pra obra do João", quer: esperado{"tipo": "DESPESA", "valor": 400, "descricao": "areia", "categoria": "Material", "centroDeCusto": "João"}},
		{texto: "fornecedor Casa do Cimento", quer: esperado{"tipo": "DESPESA", "valor": 400, "descricao": "areia", "categoria": "Material", "centroDeCusto": "João", "fornecedorOuCliente": "Casa do Cimento"}},
		{texto: "coloca 20 de desconto", quer: esperado{"tipo": "DESPESA", "valor": 400, "descricao": "areia", "categoria": "Material", "centroDeCusto": "João", "fornecedorOuCliente": "Casa do Cimento", "desconto": 20}}},
	{{texto: "quero lançar uma despesa", quer: esperado{"tipo": "DESPESA"}},
		{texto: "como eu vejo minhas contas atrasadas?", tipo: TipoAjuda},
		{texto: "tá, é de 90 reais da farmácia", quer: esperado{"tipo": "DESPESA", "valor": 90, "descricao": "farmácia"}}},
	{{texto: "adiciona uma despesa", quer: esperado{"tipo": "DESPESA"}},
		{texto: "não, é receita", quer: esperado{"tipo": "RECEITA"}},
		{texto: "350 de frete que eu fiz", quer: esperado{"tipo": "RECEITA", "valor": 350, "descricao": "frete"}}},
	{{texto: "faxina 150", quer: esperado{"tipo": "DESPESA", "valor": 150, "descricao": "faxina"}},
		{texto: "toda semana", quer: esperado{"tipo": "DESPESA", "valor": 150, "descricao": "faxina", "repeticao": "RECORRENTE", "periodicidade": "SEMANAL"}},
		{texto: "pode ser todo mês então", quer: esperado{"tipo": "DESPESA", "valor": 150, "descricao": "faxina", "repeticao": "RECORRENTE"}}},
	{{texto: "despesa da padaria de 75", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "o nome tá errado, é Padaria do Zé", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "Padaria do Zé", "categoria": "Alimentação"}},
		{texto: "e coloca a etiqueta lanche", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "Padaria do Zé", "categoria": "Alimentação", "etiquetas": "lanche"}},
		{texto: "lança outra igual", novo: true, quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "Padaria do Zé", "categoria": "Alimentação", "etiquetas": "lanche"}}},
	// Começa um, desiste e faz outro.
	{{texto: "despesa da padaria", quer: esperado{"tipo": "DESPESA", "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "deixa, lança uma receita de 500 de venda de sucata", quer: esperado{"tipo": "RECEITA", "valor": 500, "descricao": "sucata", "categoria": "Vendas"}}},
	// Tudo fora de ordem, e duas informações numa resposta só.
	{{texto: "é recorrente", tipo: "*"}, {texto: "uma despesa", quer: esperado{"tipo": "DESPESA", "repeticao": "RECORRENTE"}},
		{texto: "streaming, 55 reais e 90 centavos", quer: esperado{"tipo": "DESPESA", "repeticao": "RECORRENTE", "descricao": "streaming", "valor": 55.9}},
		{texto: "todo ano", quer: esperado{"tipo": "DESPESA", "repeticao": "RECORRENTE", "descricao": "streaming", "valor": 55.9, "periodicidade": "ANUAL"}}},
	// Muda de ideia várias vezes.
	{{texto: "despesa de 75 da padaria", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "recorrente", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "repeticao": "RECORRENTE"}},
		{texto: "melhor, parcela em 3", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "repeticao": "PARCELADO", "parcelas": 3, "valorEhDaParcela": false}},
		{texto: "não, deixa uma vez só", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "muda o vencimento pra sexta", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "dataVencimento": "2026-12-18"}},
		{texto: "e o valor pra 80", quer: esperado{"tipo": "DESPESA", "valor": 80, "descricao": "padaria", "categoria": "Alimentação", "dataVencimento": "2026-12-18"}}},
	// Tira o que tinha posto.
	{{texto: "despesa de 75 da padaria no pix na obra do João", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "formaDePagamento": "PIX", "centroDeCusto": "João"}},
		{texto: "tira a obra", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "formaDePagamento": "PIX"}},
		{texto: "não foi no pix, foi em dinheiro", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "formaDePagamento": "DINHEIRO"}}},
	// Conversa fiada no meio não perde o pedido.
	{{texto: "quero lançar uma despesa", quer: esperado{"tipo": "DESPESA"}}, {texto: "peraí deixa eu lembrar", tipo: "*"},
		{texto: "foi 75 na padaria", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}}, {texto: "obrigado", tipo: "*"},
		{texto: "ah, essa é recorrente", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação", "repeticao": "RECORRENTE"}}},
	// Vários lançamentos seguidos: nenhum troca o outro.
	{{texto: "75 de padaria", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "200 de gasolina", novo: true, quer: esperado{"tipo": "DESPESA", "valor": 200, "descricao": "gasolina", "categoria": "Combustível"}},
		{texto: "e 50 de pedágio", novo: true, quer: esperado{"tipo": "DESPESA", "valor": 50, "descricao": "pedágio"}},
		{texto: "e mais 75 de padaria", novo: true, quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}}},
	// Sozinho na frase, nome e valor juntos na resposta.
	{{texto: "adicionar despesa", quer: esperado{"tipo": "DESPESA"}}, {texto: "padaria 75", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "sim é recorrente, categoria marketing", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Marketing", "repeticao": "RECORRENTE"}}},
	// Desiste.
	{{texto: "despesa da padaria de 75", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "cancela essa", tipo: TipoDesfazer},
		{texto: "despesa do mercado de 80", quer: esperado{"tipo": "DESPESA", "valor": 80, "descricao": "mercado", "categoria": "Alimentação"}},
		{texto: "apaga isso que eu lancei", tipo: TipoDesfazer}},
	{{texto: "despesa da padaria", quer: esperado{"tipo": "DESPESA", "descricao": "padaria", "categoria": "Alimentação"}}, {texto: "esquece, não quero mais", tipo: TipoDesfazer}},
	{{texto: "aluguel 2000 todo mês", quer: esperado{"tipo": "DESPESA", "valor": 2000, "descricao": "aluguel", "categoria": "Aluguel", "repeticao": "RECORRENTE"}},
		{texto: "cancela a recorrência", quer: esperado{"tipo": "DESPESA", "valor": 2000, "descricao": "aluguel", "categoria": "Aluguel"}},
		{texto: "valeu lia", tipo: TipoAjuda}, {texto: "desfaz", tipo: TipoDesfazer}},
	// Corrige e já pede outra.
	{{texto: "despesa da padaria de 75", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}},
		{texto: "era 80, e lança também 120 de mercado", resto: []string{"120", "mercado"},
			quer: esperado{"tipo": "DESPESA", "valor": 80, "descricao": "padaria", "categoria": "Alimentação"}}},
	// Não sabe a resposta.
	{{texto: "despesa da padaria", quer: esperado{"tipo": "DESPESA", "descricao": "padaria", "categoria": "Alimentação"}}, {texto: "não sei o valor ainda", tipo: "*"},
		{texto: "achei, 75", quer: esperado{"tipo": "DESPESA", "valor": 75, "descricao": "padaria", "categoria": "Alimentação"}}},
}

var hojeDaBateria = time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC) // quarta-feira

func repertorioDaBateria() Repertorio {
	r := Repertorio{Licenciado: true, ModoAcao: true, Acoes: acoes}
	for _, a := range ajudasOrdenadas {
		r.Topicos = append(r.Topicos, Topico{Codigo: a.Codigo, Titulo: a.Titulo, Caminho: a.Caminho, Texto: a.Texto})
	}
	for _, c := range []string{"Alimentação", "Água e luz", "Aluguel", "Combustível", "Financiamentos", "Impostos", "Marketing",
		"Material", "Salários", "Veículos"} {
		r.Categorias = append(r.Categorias, Categoria{c, "DESPESA"})
	}
	r.Categorias = append(r.Categorias, Categoria{"Serviços prestados", "RECEITA"}, Categoria{"Vendas", "RECEITA"}, Categoria{"Outros", ""})
	return r
}

// comoOFront lê a proposta como o conta-pelo-assistente.ts: sem data = hoje, "todo dia 10" que já passou = o próximo,
// mensal sem dizer, e o que falta para gravar.
func comoOFront(v Valores) (map[string]any, []string) {
	lido := map[string]any{}
	for _, c := range v {
		var x any
		_ = json.Unmarshal(c.Valor, &x)
		lido[c.Nome] = x
	}
	data, _ := lido["dataVencimento"].(string)
	hoje := hojeDaBateria.Format(formatoDeDia)
	if dia, ok := lido["diaDoMes"].(float64); ok && data < hoje {
		d := time.Date(2026, 12, int(dia), 0, 0, 0, 0, time.UTC)
		if d.Before(hojeDaBateria) {
			d = d.AddDate(0, 1, 0)
		}
		data = d.Format(formatoDeDia)
	}
	delete(lido, "diaDoMes")
	if data == "" {
		data = hoje
	}
	lido["dataVencimento"] = data
	if lido["repeticao"] == "NAO" || lido["repeticao"] == nil {
		for _, c := range []string{"repeticao", "periodicidade", "parcelas", "valorEhDaParcela", "repeteAte"} {
			delete(lido, c)
		}
	}
	falta := []string{}
	if lido["tipo"] == nil {
		falta = append(falta, "se é despesa ou receita")
	}
	if lido["valor"] == nil {
		falta = append(falta, "o valor")
	}
	if lido["descricao"] == nil && lido["categoria"] == nil {
		falta = append(falta, "o que foi (ex.: padaria)")
	}
	switch lido["repeticao"] {
	case "RECORRENTE":
		if lido["periodicidade"] == nil {
			lido["periodicidade"] = "MENSAL"
		}
		if p := lido["periodicidade"]; p != "MENSAL" && p != "ANUAL" {
			falta = append(falta, "se repete todo mês ou todo ano (são as opções que existem)")
		}
		delete(lido, "parcelas")
		delete(lido, "valorEhDaParcela")
	case "PARCELADO":
		if lido["parcelas"] == nil {
			falta = append(falta, "em quantas parcelas (de 2 a 120)")
		} else if lido["valorEhDaParcela"] == nil {
			lido["valorEhDaParcela"] = false
		}
		delete(lido, "periodicidade")
		delete(lido, "repeteAte")
	}
	for k, x := range lido { // zero, falso e lista vazia = não dito (menos o "é o total")
		if l, ok := x.([]any); x == float64(0) || (ok && len(l) == 0) {
			delete(lido, k)
		}
	}
	return lido, falta
}

var semAcento = strings.NewReplacer("á", "a", "ã", "a", "â", "a", "é", "e", "ê", "e", "í", "i", "ó", "o", "ô", "o", "õ", "o", "ú", "u", "ç", "c")

func dobrar(x any) string { return semAcento.Replace(strings.ToLower(fmt.Sprint(x))) }

// conferirLancamento compara campo a campo; devolve as diferenças.
func conferirLancamento(quer esperado, v Valores) []string {
	tem, _ := comoOFront(v)
	erros := []string{}
	completo := esperado{"dataVencimento": hojeDaBateria.Format(formatoDeDia)}
	for k, x := range quer {
		completo[k] = x
	}
	if completo["repeticao"] == "RECORRENTE" && completo["periodicidade"] == nil {
		completo["periodicidade"] = "MENSAL"
	}
	for k, x := range completo {
		certo := false
		switch k {
		case "valor", "parcelas", "desconto", "acrescimo":
			n, _ := strconv.ParseFloat(fmt.Sprint(x), 64)
			certo = tem[k] == n
		case "descricao", "centroDeCusto", "fornecedorOuCliente", "etiquetas", "repeteAte":
			certo = tem[k] != nil && strings.Contains(dobrar(tem[k]), dobrar(x))
		default:
			certo = tem[k] != nil && dobrar(tem[k]) == dobrar(x)
		}
		if !certo {
			erros = append(erros, fmt.Sprintf("%s: queria %v, veio %v", k, x, tem[k]))
		}
	}
	for k, x := range tem {
		if _, ok := completo[k]; !ok && k != "categoria" && ((k != "valorEhDaParcela" && k != "jaPago") || x != false) {
			erros = append(erros, fmt.Sprintf("%s: inventou %v", k, x))
		}
	}
	slices.Sort(erros)
	return erros
}

func TestIAReal(t *testing.T) {
	if os.Getenv("MODUL_TESTE_IA_REAL") != "1" {
		t.Skip("gasta tokens: só com MODUL_TESTE_IA_REAL=1")
	}
	ia := NovoDeepSeek(ConfigDeepSeek{Chave: os.Getenv("DEEPSEEK_API_KEY"), Modelo: "deepseek-chat",
		URL: "https://api.deepseek.com", Tempo: time.Minute})
	conversas := slices.Clone(picados)
	for _, c := range completos {
		conversas = append(conversas, []fala{c})
	}
	var espera sync.WaitGroup
	var mu sync.Mutex
	falas, certas := 0, 0
	vagas := make(chan struct{}, 8)
	for _, conversa := range conversas {
		espera.Add(1)
		go func() {
			defer espera.Done()
			vagas <- struct{}{}
			defer func() { <-vagas }()
			relato, boas := conversar(ia, conversa)
			mu.Lock()
			defer mu.Unlock()
			falas, certas = falas+len(conversa), certas+boas
			if boas < len(conversa) {
				t.Errorf("\n%s", relato)
			}
		}()
	}
	espera.Wait()
	t.Logf("%d de %d falas certas (%d comandos completos, %d conversas picadas)", certas, falas, len(completos), len(picados))
}

// conversar faz a conversa como o chat do front e confere cada fala.
func conversar(ia Interpretador, conversa []fala) (string, int) {
	r := repertorioDaBateria()
	var ctx Contexto
	var relato strings.Builder
	certas := 0
	for i, f := range conversa {
		r.Contexto = ctx.limpar(r)
		m, err := ia.Interpretar(context.Background(), f.texto, hojeDaBateria, r)
		if err != nil {
			fmt.Fprintf(&relato, "> %s\n  ERRO %v\n", f.texto, err)
			return relato.String(), certas
		}
		p := propostaDe(m, r)
		j, _ := p.Valores.MarshalJSON()
		fmt.Fprintf(&relato, "> %s\n  %s continua=%v %s\n", f.texto, p.Tipo, p.Continua, j)
		erros := []string{}
		if tipo := f.tipo; tipo != "" || p.Acao == nil {
			if tipo == "" {
				tipo = TipoAcao
			}
			if p.Tipo != tipo && tipo != "*" {
				erros = append(erros, "tipo: queria "+tipo+", veio "+p.Tipo)
			}
		} else if f.quer != nil {
			erros = conferirLancamento(f.quer, p.Valores)
		}
		if (p.Resto == "") != (len(f.resto) == 0) {
			erros = append(erros, fmt.Sprintf("resto: veio %q", p.Resto))
		}
		for _, r := range f.resto {
			if !strings.Contains(dobrar(p.Resto), dobrar(r)) {
				erros = append(erros, fmt.Sprintf("resto: faltou %q em %q", r, p.Resto))
			}
		}
		gravada := ctx.Anterior != nil && ctx.Anterior.Situacao == situacaoGravada
		if i > 0 && f.tipo == "" && gravada && p.Continua == f.novo {
			erros = append(erros, fmt.Sprintf("continua: veio %v", p.Continua))
		}
		for _, e := range erros {
			fmt.Fprintf(&relato, "  ✗ %s\n", e)
		}
		if len(erros) == 0 {
			certas++
		}
		resposta := p.Mensagem
		if p.Acao != nil {
			situacao := situacaoGravada
			resposta = "Pronto! Lancei em Contas."
			if _, falta := comoOFront(p.Valores); len(falta) > 0 {
				situacao, resposta = situacaoIncompleta, "Para lançar, me diga "+strings.Join(falta, ", ")+"."
			}
			ctx.Anterior = &AcaoAnterior{Acao: p.Acao.Codigo, Situacao: situacao, Valores: p.Valores}
		}
		if p.Tipo == TipoDesfazer {
			ctx.Anterior, resposta = nil, "Pronto, cancelei."
		}
		ctx.Conversa = append(ctx.Conversa, Fala{autorPessoa, f.texto}, Fala{autorLia, resposta})
	}
	return relato.String(), certas
}
