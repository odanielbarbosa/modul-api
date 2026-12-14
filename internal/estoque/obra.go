package estoque

import (
	"context"
	"net/http"
	"sort"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Material na obra: a saída pode levar a obra (um centro de custo do Financeiro, pela porta) que consumiu o material.
// O valor da saída fica congelado na gravação (quantidade × custo médio do material naquele momento, valorDaSaida) e,
// com a obra, a mesma transação grava:
//
//	SK = SAIDA_DA_OBRA#<centro>#<data>#<movimento>   a saída (cópia do material, local, quantidade e valor), na ordem
//	                                                  da data: o consumo de um período é uma Query só
//	SK = CONSUMO#<centro>#<material>                  o resumo do material na obra (ADD quantidade, valor, saidas)
//
// Cancelar a saída apaga o primeiro e tira do resumo. Esse consumo é só informativo: o Financeiro não o soma em
// nada (a compra já é a despesa, pela conta a pagar da entrada; somar o consumo contaria duas vezes).

func skSaidaDaObra(centro, data, movimento string) string {
	return prefixoDasSaidasDaObra(centro) + data + "#" + movimento
}

func prefixoDasSaidasDaObra(centro string) string { return "SAIDA_DA_OBRA#" + centro + "#" }

func skConsumo(centro, material string) string { return prefixoDoConsumo(centro) + material }

func prefixoDoConsumo(centro string) string { return "CONSUMO#" + centro + "#" }

// SaidaDaObra é o item SAIDA_DA_OBRA#: a cópia da saída para a leitura do consumo.
type SaidaDaObra struct {
	MovimentoID     string `dynamodbav:"movimentoId"`
	CentroDeCustoID string `dynamodbav:"centroDeCustoId"`
	MaterialID      string `dynamodbav:"materialId"`
	LocalID         string `dynamodbav:"localId"`
	Quantidade      int64  `dynamodbav:"quantidade"`
	Valor           *int64 `dynamodbav:"valor,omitempty"`
	Data            string `dynamodbav:"data"`
	CriadoEm        int64  `dynamodbav:"criadoEm"`
}

// ConsumoDoMaterial é o item CONSUMO#<centro>#<material>: o que a obra já consumiu do material (sem as canceladas).
type ConsumoDoMaterial struct {
	MaterialID     string `dynamodbav:"materialId"`
	Quantidade     int64  `dynamodbav:"quantidade"`
	Valor          int64  `dynamodbav:"valor"`
	Saidas         int64  `dynamodbav:"saidas"`
	SaidasSemCusto int64  `dynamodbav:"saidasSemCusto"`
}

// obraDoFinanceiro confere a obra pela porta do Financeiro e devolve o nome dela: sem o Financeiro (porta ou licença)
// → 422 ESTOQUE.FINANCEIRO_INDISPONIVEL; centro que não é da empresa → 404 ESTOQUE.CENTRO_DE_CUSTO_NAO_ENCONTRADO.
func (m *Modulo) obraDoFinanceiro(ctx context.Context, e tenant.EmpresaID, centro string) (string, error) {
	indisponivel := regra("FINANCEIRO_INDISPONIVEL", "Ligar à obra exige o módulo Financeiro.")
	if m.financeiro == nil {
		return "", indisponivel
	}
	ok, err := m.licencas.Vigente(ctx, e, ModuloFinanceiro)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", indisponivel
	}
	nome, achou, err := m.financeiro.NomeDoCentroDeCusto(ctx, e, centro)
	if err != nil {
		return "", err
	}
	if !achou {
		return "", naoEncontrado("CENTRO_DE_CUSTO_NAO_ENCONTRADO", "Centro de custo "+centro+" não existe.")
	}
	return nome, nil
}

// valorDaSaida é quantidade × custo médio (nil sem custo médio).
func valorDaSaida(q Quantidade, medio *int64) *int64 {
	if medio == nil {
		return nil
	}
	v := valorDe(q, *medio)
	return &v
}

// porObra põe na transação a saída na obra (desfazer = o cancelamento). Fora da saída com obra, nada.
func (m *Modulo) porObra(t *transacao, e tenant.EmpresaID, mv Movimento, desfazer bool) error {
	if mv.Tipo != TipoSaida || mv.CentroDeCustoID == "" {
		return nil
	}
	sk := skSaidaDaObra(mv.CentroDeCustoID, mv.Data, mv.ID)
	sinal := int64(1)
	if desfazer {
		sinal = -1
		t.excluir(m.chave(e, sk), "", nil)
	} else {
		item, err := m.item(e, sk, SaidaDaObra{MovimentoID: mv.ID, CentroDeCustoID: mv.CentroDeCustoID,
			MaterialID: mv.MaterialID, LocalID: mv.LocalOrigemID, Quantidade: mv.Quantidade, Valor: mv.Valor,
			Data: mv.Data, CriadoEm: mv.CriadoEm})
		if err != nil {
			return err
		}
		t.gravar(item, naoExiste, nil)
	}
	var valor, semCusto int64
	if mv.Valor != nil {
		valor = *mv.Valor
	} else {
		semCusto = 1
	}
	t.atualizar(m.chave(e, skConsumo(mv.CentroDeCustoID, mv.MaterialID)),
		"ADD quantidade :q, valor :v, saidas :s, saidasSemCusto :sc SET materialId = :m, centroDeCustoId = :c", "",
		map[string]types.AttributeValue{":q": n(sinal * mv.Quantidade), ":v": n(sinal * valor), ":s": n(sinal),
			":sc": n(sinal * semCusto), ":m": s(mv.MaterialID), ":c": s(mv.CentroDeCustoID)})
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// GET /estoque/consumo

// maximoDeSaidasNoConsumo é quantas saídas (as mais recentes) a resposta do consumo traz.
const maximoDeSaidasNoConsumo = 50

type respostaDoMaterialNaObra struct {
	MaterialID     string     `json:"materialId"`
	MaterialNome   string     `json:"materialNome"`
	Unidade        string     `json:"unidade"`
	Quantidade     Quantidade `json:"quantidade"`
	Valor          Dinheiro   `json:"valor"`
	Saidas         int64      `json:"saidas"`
	SaidasSemCusto int64      `json:"saidasSemCusto"`
}

type respostaDaSaidaDaObra struct {
	MovimentoID  string     `json:"movimentoId"`
	Data         Data       `json:"data"`
	MaterialID   string     `json:"materialId"`
	MaterialNome string     `json:"materialNome"`
	Unidade      string     `json:"unidade"`
	LocalID      string     `json:"localId"`
	LocalNome    *string    `json:"localNome"`
	Quantidade   Quantidade `json:"quantidade"`
	Valor        *Dinheiro  `json:"valor"`
}

type respostaDoConsumo struct {
	CentroDeCustoID    string                     `json:"centroDeCustoId"`
	Inicio             Data                       `json:"inicio"`
	Fim                Data                       `json:"fim"`
	ValorTotal         Dinheiro                   `json:"valorTotal"`
	QuantidadeDeSaidas int64                      `json:"quantidadeDeSaidas"`
	SaidasSemCusto     int64                      `json:"saidasSemCusto"`
	Materiais          []respostaDoMaterialNaObra `json:"materiais"`
	Saidas             []respostaDaSaidaDaObra    `json:"saidas"`
	MaisSaidas         bool                       `json:"maisSaidas"`
}

// consultarObra lê os itens da partição com a SK entre de e ate (inclusive), na ordem da SK ou ao contrário, até
// limite itens (0 = todos).
func consultarObra[T any](ctx context.Context, m *Modulo, e tenant.EmpresaID, de, ate string, decrescente bool, limite int) ([]T, bool, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(m.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND SK BETWEEN :de AND :ate"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":de": s(de), ":ate": s(ate),
		},
		ScanIndexForward: aws.Bool(!decrescente),
		ConsistentRead:   aws.Bool(true),
	}
	if limite > 0 {
		in.Limit = aws.Int32(int32(limite + 1))
	}
	var lidos []T
	for {
		out, err := m.c.API.Query(ctx, in)
		if err != nil {
			return nil, false, err
		}
		for _, item := range out.Items {
			if limite > 0 && len(lidos) == limite {
				return lidos, true, nil
			}
			var v T
			if err := attributevalue.UnmarshalMap(item, &v); err != nil {
				return nil, false, err
			}
			lidos = append(lidos, v)
		}
		if len(out.LastEvaluatedKey) == 0 {
			return lidos, false, nil
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
}

// consumoDaObra: GET /estoque/consumo?centroDeCustoId=&inicio=&fim= — o material que a obra consumiu (as saídas não
// canceladas): o total, por material (do maior valor para o menor) e as saídas mais recentes (até 50). Sem período,
// os totais vêm dos resumos CONSUMO#; com período, das saídas do período (SAIDA_DA_OBRA#, uma Query pela data).
func (m *Modulo) consumoDaObra(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	centro := c.uuid("centroDeCustoId")
	inicio, fim := c.data("inicio"), c.data("fim")
	if c.err != nil {
		return c.err
	}
	if centro == "" {
		return dadosInvalidos("centroDeCustoId é obrigatório.")
	}
	for _, d := range []Data{inicio, fim} {
		if err := dataAceita(d); err != nil {
			return err
		}
	}
	if !inicio.Zero() && !fim.Zero() && fim.Antes(inicio) {
		return regra("PERIODO_INVALIDO", "O fim do período não pode ser antes do início.")
	}
	ctx, e := r.Context(), empresa(r)
	cad, err := m.lerCadastros(ctx, e)
	if err != nil {
		return err
	}
	prefixo := prefixoDasSaidasDaObra(centro)
	de, ate := prefixo, prefixo+"~"
	if !inicio.Zero() {
		de = prefixo + inicio.String()
	}
	if !fim.Zero() {
		ate = prefixo + fim.String() + "#~"
	}
	res := respostaDoConsumo{CentroDeCustoID: centro, Inicio: inicio, Fim: fim,
		Materiais: []respostaDoMaterialNaObra{}, Saidas: []respostaDaSaidaDaObra{}}
	porMaterial := map[string]*ConsumoDoMaterial{}
	var recentes []SaidaDaObra
	if inicio.Zero() && fim.Zero() {
		resumos, err := doTipo[ConsumoDoMaterial](ctx, m, e, prefixoDoConsumo(centro))
		if err != nil {
			return err
		}
		for _, rs := range resumos {
			if rs.Saidas > 0 {
				porMaterial[rs.MaterialID] = &rs
			}
		}
		recentes, res.MaisSaidas, err = consultarObra[SaidaDaObra](ctx, m, e, de, ate, true, maximoDeSaidasNoConsumo)
		if err != nil {
			return err
		}
	} else {
		saidas, _, err := consultarObra[SaidaDaObra](ctx, m, e, de, ate, true, 0)
		if err != nil {
			return err
		}
		for _, sd := range saidas {
			rs := porMaterial[sd.MaterialID]
			if rs == nil {
				rs = &ConsumoDoMaterial{MaterialID: sd.MaterialID}
				porMaterial[sd.MaterialID] = rs
			}
			rs.Quantidade += sd.Quantidade
			rs.Saidas++
			if sd.Valor != nil {
				rs.Valor += *sd.Valor
			} else {
				rs.SaidasSemCusto++
			}
		}
		recentes = saidas[:min(len(saidas), maximoDeSaidasNoConsumo)]
		res.MaisSaidas = len(saidas) > maximoDeSaidasNoConsumo
	}
	for _, rs := range porMaterial {
		mat := cad.materiais[rs.MaterialID]
		res.ValorTotal += Dinheiro(rs.Valor)
		res.QuantidadeDeSaidas += rs.Saidas
		res.SaidasSemCusto += rs.SaidasSemCusto
		res.Materiais = append(res.Materiais, respostaDoMaterialNaObra{MaterialID: rs.MaterialID, MaterialNome: mat.Nome,
			Unidade: mat.Unidade, Quantidade: Quantidade(rs.Quantidade), Valor: Dinheiro(rs.Valor), Saidas: rs.Saidas,
			SaidasSemCusto: rs.SaidasSemCusto})
	}
	sort.SliceStable(res.Materiais, func(i, j int) bool {
		a, b := res.Materiais[i], res.Materiais[j]
		if a.Valor != b.Valor {
			return a.Valor > b.Valor
		}
		if cmp := compararTexto(a.MaterialNome, b.MaterialNome); cmp != 0 {
			return cmp < 0
		}
		return a.MaterialID < b.MaterialID
	})
	for _, sd := range recentes {
		mat := cad.materiais[sd.MaterialID]
		res.Saidas = append(res.Saidas, respostaDaSaidaDaObra{MovimentoID: sd.MovimentoID, Data: dataGravada(sd.Data),
			MaterialID: sd.MaterialID, MaterialNome: mat.Nome, Unidade: mat.Unidade, LocalID: sd.LocalID,
			LocalNome: cad.nomeDoLocal(sd.LocalID), Quantidade: Quantidade(sd.Quantidade), Valor: dinheiroOuNulo(sd.Valor)})
	}
	return web.JSON(w, http.StatusOK, res)
}
