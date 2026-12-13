package estoque

import (
	"math/big"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Custo do material: cada entrada com custo unitário muda o último custo e o custo médio ponderado do material, na
// mesma transação da entrada. O médio pondera o saldo total da empresa (todos os locais) pelo médio de antes e a
// quantidade que entra pelo custo dela:
//
//	médio novo = (saldo total × médio atual + quantidade × custo da entrada) / (saldo total + quantidade)
//
// Saída, transferência e ajuste não mudam o médio (saem e entram pelo médio). Cancelar um movimento também não: o
// médio segue o que foi gravado (desfazer a média exigiria refazer a história toda). Sem saldo antes (ou sem médio),
// o médio passa a ser o custo da entrada. Valores em centavos, arredondados para o centavo mais próximo.

// condicaoDoCusto é a parte da condição que garante que o custo do material não mudou desde a leitura (:custoLido).
const condicaoDoCusto = "(attribute_not_exists(custoSeq) OR custoSeq = :custoLido)"

// dividir é num / den arredondado para o inteiro mais próximo (meio para cima), com num >= 0 e den > 0.
func dividir(num, den *big.Int) int64 {
	q, r := new(big.Int).QuoRem(num, den, new(big.Int))
	if new(big.Int).Mul(r, big.NewInt(2)).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	return q.Int64()
}

// valorDe é o valor de uma quantidade (milésimos) a um preço por unidade (centavos), em centavos.
func valorDe(q Quantidade, centavos int64) int64 {
	if q <= 0 || centavos <= 0 {
		return 0
	}
	num := new(big.Int).Mul(big.NewInt(int64(q)), big.NewInt(centavos))
	return dividir(num, big.NewInt(1000))
}

// valorEmEstoque é saldo × custo médio (nil sem custo médio).
func valorEmEstoque(saldo Quantidade, medio *int64) *Dinheiro {
	if medio == nil {
		return nil
	}
	v := Dinheiro(valorDe(saldo, *medio))
	return &v
}

func dinheiroOuNulo(v *int64) *Dinheiro {
	if v == nil {
		return nil
	}
	d := Dinheiro(*v)
	return &d
}

// custoMedioNovo é o médio depois de entrar q a custoEntrada (por unidade), com saldoAntes no total e o médio atual.
func custoMedioNovo(saldoAntes Quantidade, medio *int64, q Quantidade, custoEntrada int64) int64 {
	if medio == nil || saldoAntes <= 0 {
		return custoEntrada
	}
	num := new(big.Int).Mul(big.NewInt(int64(saldoAntes)), big.NewInt(*medio))
	num.Add(num, new(big.Int).Mul(big.NewInt(int64(q)), big.NewInt(custoEntrada)))
	return dividir(num, big.NewInt(int64(saldoAntes)+int64(q)))
}

// custoPorUnidade é o valor total (centavos) dividido pela quantidade (milésimos): o custo de uma unidade.
func custoPorUnidade(valor int64, q Quantidade) int64 {
	if q <= 0 || valor <= 0 {
		return 0
	}
	return dividir(new(big.Int).Mul(big.NewInt(valor), big.NewInt(1000)), big.NewInt(int64(q)))
}

// ratear divide total (pode ser negativo) entre as partes na proporção dos pesos, sem perder centavo: o que sobra do
// arredondamento vai para as maiores partes. Pesos todos zero = partes iguais.
func ratear(total int64, pesos []int64) []int64 {
	partes := make([]int64, len(pesos))
	if len(pesos) == 0 || total == 0 {
		return partes
	}
	var soma int64
	for _, p := range pesos {
		soma += p
	}
	if soma <= 0 {
		pesos = make([]int64, len(pesos))
		for i := range pesos {
			pesos[i] = 1
		}
		soma = int64(len(pesos))
	}
	sinal := int64(1)
	if total < 0 {
		sinal, total = -1, -total
	}
	var usado int64
	for i, p := range pesos {
		partes[i] = new(big.Int).Quo(new(big.Int).Mul(big.NewInt(total), big.NewInt(p)), big.NewInt(soma)).Int64()
		usado += partes[i]
	}
	for i := 0; usado < total; i = (i + 1) % len(partes) {
		if pesos[i] > 0 {
			partes[i]++
			usado++
		}
	}
	for i := range partes {
		partes[i] *= sinal
	}
	return partes
}

// mudancaDoCusto é o custo novo do material, gravado na transação da entrada.
type mudancaDoCusto struct {
	medio, ultimo int64
	// seqLido é o CustoSeq lido: a gravação só vale se ele não mudou.
	seqLido int64
}

// calcularCusto é a mudança do custo do material que recebe q a custoEntrada, com o saldo total de antes.
func calcularCusto(mat Material, saldoAntes, q Quantidade, custoEntrada int64) mudancaDoCusto {
	return mudancaDoCusto{medio: custoMedioNovo(saldoAntes, mat.CustoMedio, q, custoEntrada), ultimo: custoEntrada,
		seqLido: mat.CustoSeq}
}

// porMaterial põe na transação a conferência do material (existe e está ativo) e, com custo, a gravação do custo
// novo (com a condição de que ele não mudou desde a leitura).
func (m *Modulo) porMaterial(t *transacao, e tenant.EmpresaID, material string, custo *mudancaDoCusto) {
	ativo := map[string]types.AttributeValue{":ativo": verdadeiro()}
	chave := m.chave(e, skMaterial(material))
	if custo == nil {
		t.conferir(chave, existe+" AND ativo = :ativo", ativo)
		return
	}
	ativo[":cm"], ativo[":uc"] = n(custo.medio), n(custo.ultimo)
	ativo[":custoLido"], ativo[":custoNovo"] = n(custo.seqLido), n(custo.seqLido+1)
	t.atualizar(chave, "SET custoMedio = :cm, ultimoCusto = :uc, custoSeq = :custoNovo",
		existe+" AND ativo = :ativo AND "+condicaoDoCusto, ativo)
}
