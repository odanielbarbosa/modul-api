package plataforma

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Limite de usuários ATIVOS do plano (o LimiteDeUsuarios do Java): criar, ativar ou aprovar um membro além dele →
// 422 IDENTIDADE_ACESSO.LIMITE_DE_USUARIOS. Sem plano ou plano sem limite: livre. Operadores não contam. Com
// multiempresa, o limite é o do plano da titular e conta as pessoas distintas de todas as empresas da conta: cada
// pessoa conta uma vez, na empresa de origem (o vínculo com outra empresa não ocupa vaga).
//
// O Java trava a empresa até o fim da transação. Aqui, o item EMPRESA#<titular> / VAGAS guarda uma marca que toda
// gravação que ocupa uma vaga na conta troca, na mesma transação, condicionada à marca lida antes de contar: duas
// gravações ao mesmo tempo não passam as duas; a que perdeu conta de novo.

const (
	skDasVagas       = "VAGAS"
	tentativasDaVaga = 5
	atributoDaMarca  = "marca"
)

func errLimiteDeUsuarios(limite int) error {
	return erros.Novo(erros.RegraDeNegocio, "IDENTIDADE_ACESSO.LIMITE_DE_USUARIOS", fmt.Sprintf(
		"O plano da empresa permite até %d usuário(s) ativo(s). Inative alguém ou fale com o suporte para mudar de plano.",
		limite))
}

// errVagaDisputada: outra gravação ocupou uma vaga da empresa entre a contagem e a gravação.
var errVagaDisputada = errors.New("vaga do plano disputada")

// comVaga confere a vaga da empresa e chama gravar com o item da vaga (nil sem limite), que vai na mesma transação.
// Se outra gravação passou na frente, conta e tenta de novo.
func (m *Modulo) comVaga(ctx context.Context, empresa string, gravar func(vaga []types.TransactWriteItem) error) error {
	for tentativa := 1; ; tentativa++ {
		vaga, err := m.vagaNoPlano(ctx, empresa)
		if err != nil {
			return err
		}
		err = gravar(vaga)
		if !errors.Is(err, errVagaDisputada) {
			return err
		}
		if tentativa == tentativasDaVaga {
			return erros.VersaoDesatualizada
		}
	}
}

// vagaNoPlano: sem limite (ou sem o módulo de licenças, nos testes da plataforma), nada; no limite, 422; com vaga, o
// item que troca a marca.
func (m *Modulo) vagaNoPlano(ctx context.Context, empresa string) ([]types.TransactWriteItem, error) {
	if m.licencas == nil || empresa == "" {
		return nil, nil
	}
	titular, todas, err := m.contaDoLimite(ctx, empresa)
	if err != nil {
		return nil, err
	}
	e := idDaEmpresa(titular)
	limite, err := m.licencas.LimiteDeUsuarios(ctx, e)
	if err != nil || limite == nil {
		return nil, err
	}
	chaveDaVaga := chave(dynamo.DaEmpresa(e), skDasVagas)
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: chaveDaVaga, ConsistentRead: aws.Bool(true),
	})
	if err != nil {
		return nil, err
	}
	var marca int64
	if v, ok := out.Item[atributoDaMarca].(*types.AttributeValueMemberN); ok {
		marca, _ = strconv.ParseInt(v.Value, 10, 64)
	}
	ativos, err := m.ocupantesDoPlano(ctx, todas)
	if err != nil {
		return nil, err
	}
	if ativos >= *limite {
		return nil, errLimiteDeUsuarios(*limite)
	}
	item := chave(dynamo.DaEmpresa(e), skDasVagas)
	item[atributoDaMarca] = numero(marca + 1)
	condicao := "attribute_not_exists(PK)"
	valores := map[string]types.AttributeValue(nil)
	if out.Item != nil {
		condicao = atributoDaMarca + " = :lida"
		valores = map[string]types.AttributeValue{":lida": numero(marca)}
	}
	return []types.TransactWriteItem{{Put: &types.Put{
		TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String(condicao),
		ExpressionAttributeValues: valores,
	}}}, nil
}

// contaDoLimite são a titular e todas as empresas (os ids) que dividem o limite do plano com a empresa. Empresa que não
// existe (testes da plataforma): só ela.
func (m *Modulo) contaDoLimite(ctx context.Context, empresa string) (string, []string, error) {
	titular, todas, err := m.conta(ctx, empresa)
	if err != nil || titular.ID == "" {
		return empresa, []string{empresa}, err
	}
	ids := make([]string, 0, len(todas))
	for _, e := range todas {
		ids = append(ids, e.ID)
	}
	return titular.ID, ids, nil
}

// ocupantesDoPlano conta as pessoas ativas das empresas, cada uma na de origem: o número que o limite compara.
func (m *Modulo) ocupantesDoPlano(ctx context.Context, empresas []string) (int, error) {
	ativos := 0
	for _, e := range empresas {
		usuarios, err := m.usuarios.deOrigem(ctx, idDaEmpresa(e))
		if err != nil {
			return 0, err
		}
		ativos += contarOcupantes(usuarios)
	}
	return ativos, nil
}

func contarOcupantes(usuarios []Usuario) int {
	n := 0
	for _, u := range usuarios {
		if u.Ativo() && !u.Operador() && !u.DeOutraEmpresa() {
			n++
		}
	}
	return n
}

// UsuariosNoLimite é quantas pessoas ativas contam no limite do plano da conta da empresa (a titular e as
// secundárias; quem está em duas conta uma vez): o "usuários ativos" de Uso e plano.
func (m *Modulo) UsuariosNoLimite(ctx context.Context, empresa tenant.EmpresaID) (int, error) {
	_, todas, err := m.contaDoLimite(ctx, empresa.String())
	if err != nil {
		return 0, err
	}
	return m.ocupantesDoPlano(ctx, todas)
}

// vagaDisputada diz se a transação caiu na condição do item da vaga.
func vagaDisputada(err error, itens []types.TransactWriteItem) bool {
	i := indiceRecusado(err)
	if i < 0 || i >= len(itens) || itens[i].Put == nil {
		return false
	}
	sk, ok := itens[i].Put.Item[dynamo.SK].(*types.AttributeValueMemberS)
	return ok && sk.Value == skDasVagas
}
