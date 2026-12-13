package financeiro

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Rateio: uma conta dividida entre centros de custo, por valor ou por percentual, somando 100% do valor final
// (líquido). Fica dentro do item da conta (até 10 partes, cada uma com o valor da parte quando foi salva). Quando o
// líquido muda depois (desconto ou juros na baixa), as partes são refeitas na mesma proporção (parteDoRateio), com os
// centavos que sobram nas maiores partes: a soma sempre fecha com o líquido.
//
// O centro "principal" da conta (CentroDeCustoID) é o da maior parte: a conta continua no GSI1 dele. Para os outros
// centros, um item RATEIO#<conta>#<centro> com o GSI1 do centro e a mesma chave de ordenação da conta: a lista das
// contas de um centro (contasDoPeriodo com centroDeCustoId) acha a conta por ele. Os resumos do centro e do centro
// por categoria recebem só a parte de cada um.

const (
	partesNoMaximoDoRateio = 10
	tipoDoPonteiroDoRateio = "RATEIO"
)

// ParteDoRateio é a parte de um centro de custo na conta.
type ParteDoRateio struct {
	CentroDeCustoID   string   `dynamodbav:"centroDeCustoId"`
	CentroDeCustoNome string   `dynamodbav:"centroDeCustoNome"`
	Valor             Dinheiro `dynamodbav:"valor"`
}

// ponteiroDoRateio põe a conta na lista de um centro que não é o principal.
type ponteiroDoRateio struct {
	TipoItem string `dynamodbav:"tipoItem"`
	ContaID  string `dynamodbav:"contaId"`
	Onde     string `dynamodbav:"onde"`
}

func skPonteiroDoRateio(contaID, centro string) string { return "RATEIO#" + contaID + "#" + centro }

// partesDoRateio são as partes da conta no líquido de agora (vazio = conta sem rateio).
func (l Conta) partesDoRateio() []ParteDoRateio {
	if len(l.Rateio) == 0 {
		return nil
	}
	return refazerPartes(l.Rateio, l.liquido())
}

// refazerPartes distribui `total` na proporção dos valores guardados (maior resto primeiro).
func refazerPartes(partes []ParteDoRateio, total Dinheiro) []ParteDoRateio {
	var soma int64
	for _, p := range partes {
		soma += int64(p.Valor)
	}
	novas := make([]ParteDoRateio, len(partes))
	copy(novas, partes)
	if soma == int64(total) || soma == 0 {
		return novas
	}
	type resto struct {
		i int
		r int64
	}
	var restos []resto
	var usado int64
	for i, p := range partes {
		v := int64(total) * int64(p.Valor) / soma
		novas[i].Valor = Dinheiro(v)
		usado += v
		restos = append(restos, resto{i, int64(total)*int64(p.Valor) - v*soma})
	}
	sort.SliceStable(restos, func(a, b int) bool { return restos[a].r > restos[b].r })
	for k := 0; usado < int64(total); k++ {
		novas[restos[k%len(restos)].i].Valor++
		usado++
	}
	return novas
}

// parteNoCentro é o valor da parte do centro na conta (sem rateio: o líquido inteiro, se o centro é o da conta).
func (l Conta) parteNoCentro(centro string) Dinheiro {
	if len(l.Rateio) == 0 {
		if l.CentroDeCustoID == centro {
			return l.liquido()
		}
		return 0
	}
	for _, p := range l.partesDoRateio() {
		if p.CentroDeCustoID == centro {
			return p.Valor
		}
	}
	return 0
}

// temCentro diz se a conta entra no centro (o principal ou uma parte do rateio).
func (l Conta) temCentro(centro string) bool {
	if l.CentroDeCustoID == centro {
		return true
	}
	for _, p := range l.Rateio {
		if p.CentroDeCustoID == centro {
			return true
		}
	}
	return false
}

// pedidoDeParte é uma parte do rateio pedida: por valor ou por percentual (todas iguais na forma).
type pedidoDeParte struct {
	CentroDeCustoID *idJSON         `json:"centroDeCustoId"`
	Valor           *valorInformado `json:"valor"`
	Percentual      *valorInformado `json:"percentual"`
}

func erroDoRateio(mensagem string) error { return regra("RATEIO_INVALIDO", mensagem) }

// aplicarRateio confere as partes pedidas e grava o rateio na conta (já com o líquido final). Sem partes, tira o
// rateio e deixa o centro como veio (vincular).
func (m *Modulo) aplicarRateio(ctx context.Context, e tenant.EmpresaID, l *Conta, pedido []pedidoDeParte) error {
	l.Rateio = nil
	if len(pedido) == 0 {
		return nil
	}
	if len(pedido) < 2 || len(pedido) > partesNoMaximoDoRateio {
		return erroDoRateio("O rateio tem de 2 a 10 centros de custo.")
	}
	porValor := pedido[0].Valor != nil
	total := l.liquido()
	partes := make([]ParteDoRateio, 0, len(pedido))
	vistos := map[string]bool{}
	var percentuais []int64
	for _, p := range pedido {
		id := p.CentroDeCustoID.texto()
		if id == "" {
			return erroDoRateio("Escolha o centro de custo de cada parte do rateio.")
		}
		if vistos[id] {
			return erroDoRateio("Um centro de custo aparece duas vezes no rateio.")
		}
		vistos[id] = true
		if (p.Valor != nil) != porValor || (p.Valor == nil && p.Percentual == nil) || (p.Valor != nil && p.Percentual != nil) {
			return erroDoRateio("Informe todas as partes por valor ou todas por percentual.")
		}
		o, ok, err := m.centroDeCusto(ctx, e, id)
		if err != nil {
			return err
		}
		if !ok {
			return erroCentroDeCustoNaoEncontrado(id)
		}
		parte := ParteDoRateio{CentroDeCustoID: o.ID, CentroDeCustoNome: o.Nome}
		if porValor {
			if p.Valor.centavos <= 0 {
				return erroDoRateio("Cada parte do rateio precisa de um valor maior que zero.")
			}
			parte.Valor = p.Valor.centavos
		} else {
			// o percentual chega com até 2 casas (33.33): em centésimos de ponto, como o dinheiro
			if p.Percentual.centavos <= 0 {
				return erroDoRateio("Cada parte do rateio precisa de um percentual maior que zero.")
			}
			percentuais = append(percentuais, int64(p.Percentual.centavos))
		}
		partes = append(partes, parte)
	}
	if porValor {
		var soma Dinheiro
		for _, p := range partes {
			soma += p.Valor
		}
		if soma != total {
			return erroDoRateio("As partes do rateio somam " + reaisBr(soma) + ", mas o valor final da conta é " +
				reaisBr(total) + ".")
		}
	} else {
		var soma int64
		for i, pct := range percentuais {
			soma += pct
			partes[i].Valor = Dinheiro(pct) // a proporção; refazerPartes leva ao total
		}
		if soma != 10000 {
			return erroDoRateio("Os percentuais do rateio somam " + strings.Replace(Dinheiro(soma).texto(), ".", ",", 1) +
				"%, e precisam somar 100%.")
		}
		partes = refazerPartes(partes, total)
	}
	l.Rateio = partes
	// o principal é o da maior parte (a primeira, no empate)
	principal := partes[0]
	for _, p := range partes[1:] {
		if p.Valor > principal.Valor {
			principal = p
		}
	}
	l.CentroDeCustoID, l.CentroDeCustoNome = principal.CentroDeCustoID, principal.CentroDeCustoNome
	return nil
}

// centrosSecundarios são os centros do rateio fora o principal.
func (l Conta) centrosSecundarios() []string {
	var ids []string
	for _, p := range l.Rateio {
		if p.CentroDeCustoID != l.CentroDeCustoID {
			ids = append(ids, p.CentroDeCustoID)
		}
	}
	return ids
}

// trocarPonteirosDoRateio põe na transação os ponteiros dos centros secundários da conta nova e tira os da antiga
// que não ficaram. A conta cancelada continua nas listas dos centros (como sem rateio): só os resumos a tiram.
func (m *Modulo) trocarPonteirosDoRateio(t *transacao, e tenant.EmpresaID, atual *Conta, novo Conta, sk string) error {
	ficam := map[string]bool{}
	for _, c := range novo.centrosSecundarios() {
		ficam[c] = true
		_, pkAttr, skAttr := dynamo.Indice(1)
		item, err := m.item(e, skPonteiroDoRateio(novo.ID, c),
			ponteiroDoRateio{TipoItem: tipoDoPonteiroDoRateio, ContaID: novo.ID, Onde: sk},
			map[string]string{pkAttr: pkPorCentroDeCusto(e, c), skAttr: sk})
		if err != nil {
			return err
		}
		t.gravar(item, "", nil)
	}
	if atual != nil {
		for _, c := range atual.centrosSecundarios() {
			if !ficam[c] {
				t.excluir(m.chave(e, skPonteiroDoRateio(atual.ID, c)), "")
			}
		}
	}
	return nil
}

// naParteDoCentro é a conta vista de um centro: com rateio, só a parte dele (o valor vira a parte, sem desconto nem
// acréscimo, que já entraram nela). Sem centro, ou sem rateio, a conta como é.
func (l Conta) naParteDoCentro(centro string) Conta {
	if centro == "" || len(l.Rateio) == 0 {
		return l
	}
	l.Valor, l.Desconto, l.Acrescimo = l.parteNoCentro(centro), 0, 0
	return l
}

// contasDosItens lê as contas de uma consulta; no GSI1 (contas de um centro), os ponteiros do rateio trazem a conta
// pela chave dela.
func (m *Modulo) contasDosItens(ctx context.Context, e tenant.EmpresaID, itens []map[string]types.AttributeValue) ([]Conta, error) {
	contas := make([]Conta, 0, len(itens))
	for _, item := range itens {
		if t, ok := item["tipoItem"].(*types.AttributeValueMemberS); ok && t.Value == tipoDoPonteiroDoRateio {
			var p ponteiroDoRateio
			if err := attributevalue.UnmarshalMap(item, &p); err != nil {
				return nil, err
			}
			var c Conta
			achou, err := m.obter(ctx, e, p.Onde, &c)
			if err != nil {
				return nil, err
			}
			if achou {
				contas = append(contas, c)
			}
			continue
		}
		var c Conta
		if err := attributevalue.UnmarshalMap(item, &c); err != nil {
			return nil, err
		}
		contas = append(contas, c)
	}
	return contas, nil
}

// renomearNoRateio troca o nome do centro nas partes do rateio das contas do centro (o principal tem o nome também
// no CentroDeCustoNome, que o renomear acerta).
func (m *Modulo) renomearNoRateio(ctx context.Context, e tenant.EmpresaID, itens []map[string]types.AttributeValue, centro, nome string) error {
	contas, err := m.contasDosItens(ctx, e, itens)
	if err != nil {
		return err
	}
	for _, c := range contas {
		for i, p := range c.Rateio {
			if p.CentroDeCustoID != centro || p.CentroDeCustoNome == nome {
				continue
			}
			_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
				TableName: aws.String(m.tabela), Key: m.chave(e, skConta(c.DataVencimento, c.ID)),
				UpdateExpression:          aws.String("SET rateio[" + strconv.Itoa(i) + "].centroDeCustoNome = :nome"),
				ConditionExpression:       aws.String("attribute_exists(PK)"),
				ExpressionAttributeValues: map[string]types.AttributeValue{":nome": s(nome)},
			})
			if err != nil && !dynamo.CondicaoFalhou(err) {
				return err
			}
		}
	}
	return nil
}
