package financeiro

import (
	"net/http"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"

	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Funcionário = um FornecedorOuCliente do tipo FUNCIONARIO, com função, chave Pix, salário e diária. Ele é o
// favorecido das contas a pagar de salário, diária e adiantamento (o fornecedorOuClienteId da conta), então os
// resumos, o filtro das contas e o "Ver contas" valem para ele sem nada novo.

// dadosDoFuncionario confere os campos só do funcionário; nos outros tipos eles ficam vazios.
func (p pedidoDeFornecedorOuCliente) dadosDoFuncionario(c *FornecedorOuCliente) error {
	c.Funcao, c.ChavePix, c.Salario, c.Diaria = "", "", 0, 0
	if c.Tipo != Funcionario {
		return nil
	}
	if f := vazioNulo(p.Funcao); f != nil {
		c.Funcao = espacosUnicos(*f)
	}
	if k := vazioNulo(p.ChavePix); k != nil {
		c.ChavePix = strings.TrimSpace(*k)
	}
	for _, v := range []struct {
		valor   valorInformado
		destino *Dinheiro
	}{{p.Salario, &c.Salario}, {p.Diaria, &c.Diaria}} {
		if !v.valor.presente {
			continue
		}
		if err := valorGrande(v.valor); err != nil {
			return err
		}
		if v.valor.centavos < 0 {
			return regra("VALOR_INVALIDO", "Salário e diária não podem ser negativos.")
		}
		*v.destino = v.valor.centavos
	}
	return nil
}

func dinheiroNulo(v Dinheiro) *Dinheiro {
	if v == 0 {
		return nil
	}
	return &v
}

type respostaDoPagamentoAFuncionario struct {
	FuncionarioID string   `json:"funcionarioId"`
	Nome          string   `json:"nome"`
	Funcao        *string  `json:"funcao"`
	Ativa         bool     `json:"ativa"`
	Total         Dinheiro `json:"total"`
	Quantidade    int      `json:"quantidade"`
	// UltimoPagamento é a data do pagamento mais recente no período; null = nenhum.
	UltimoPagamento *string `json:"ultimoPagamento"`
}

// pagamentosAFuncionarios soma, por funcionário, as contas a pagar dele PAGAS no período (pela data do pagamento,
// valor final). Todos os funcionários (ativos e inativos com pagamento) vêm, do maior total para o menor.
func (m *Modulo) pagamentosAFuncionarios(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	inicio, fim := q.data("inicio", true), q.data("fim", true)
	if q.err != nil {
		return q.err
	}
	if inicio.Depois(fim) {
		return dadosInvalidos("O início deve ser antes do fim.")
	}
	e := empresa(r)
	ctx := r.Context()
	itens, err := m.doTipo(ctx, e, "FORNECEDORCLIENTE#")
	if err != nil {
		return err
	}
	var todos []FornecedorOuCliente
	if err := attributevalue.UnmarshalListOfMaps(itens, &todos); err != nil {
		return err
	}
	de, ate := inicio.String(), fim.String()
	resposta := []respostaDoPagamentoAFuncionario{}
	for _, f := range todos {
		if f.Tipo != Funcionario {
			continue
		}
		contas, err := m.doIndice(ctx, 2, pkPorFornecedorOuCliente(e, f.ID), "", 0)
		if err != nil {
			return err
		}
		linha := respostaDoPagamentoAFuncionario{FuncionarioID: f.ID, Nome: f.Nome, Funcao: nulo(f.Funcao), Ativa: f.Ativa}
		ultimo := ""
		for _, item := range contas {
			var c Conta
			if err := attributevalue.UnmarshalMap(item, &c); err != nil {
				return err
			}
			if c.ID == "" || c.Tipo != Despesa || c.Situacao != Pago || c.DataPagamento < de || c.DataPagamento > ate {
				continue
			}
			linha.Total += c.liquido()
			linha.Quantidade++
			if c.DataPagamento > ultimo {
				ultimo = c.DataPagamento
			}
		}
		if !f.Ativa && linha.Quantidade == 0 {
			continue
		}
		linha.UltimoPagamento = nulo(ultimo)
		resposta = append(resposta, linha)
	}
	sort.SliceStable(resposta, func(i, j int) bool {
		if resposta[i].Total != resposta[j].Total {
			return resposta[i].Total > resposta[j].Total
		}
		return compararTexto(resposta[i].Nome, resposta[j].Nome) < 0
	})
	return web.JSON(w, http.StatusOK, resposta)
}
