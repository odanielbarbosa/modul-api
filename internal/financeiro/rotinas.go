package financeiro

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/eventos"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// ---------------------------------------------------------------------------------------------------------------
// Renomear: as cópias do nome seguem pela fila

func (m *Modulo) registrarTratadores(f *fila.Fila) {
	f.Tratar(eventos.EmpresaCriada, m.categoriasDaEmpresaNova)
	f.Tratar(msgCategoriaRenomeada, m.renomear(4, pkPorCategoria, "categoria"))
	f.Tratar(msgCentroDeCustoRenomeado, m.renomear(1, pkPorCentroDeCusto, "centroDeCustoNome"))
	f.Tratar(msgFornecedorOuClienteRenomeado, m.renomear(2, pkPorFornecedorOuCliente, "fornecedorOuClienteNome"))
}

// renomear troca a cópia do nome em todo item que usa o cadastro (pelo índice dele): contas e regras
// recorrentes; na categoria, também os orçamentos. Pode rodar mais de uma vez (só põe o nome atual).
func (m *Modulo) renomear(indice int, pk func(tenant.EmpresaID, string) string, campo string) fila.Tratador {
	return func(ctx context.Context, msg fila.Mensagem) error {
		var r renomeado
		if err := json.Unmarshal(msg.Dados, &r); err != nil {
			return err
		}
		id, err := uuid.Parse(r.EmpresaID)
		if err != nil {
			return err
		}
		e := tenant.DaRotina(id)
		itens, err := m.doIndice(ctx, indice, pk(e, r.ID), "", 0)
		if err != nil {
			return err
		}
		if campo == "centroDeCustoNome" {
			if err := m.renomearNoRateio(ctx, e, itens, r.ID, r.Nome); err != nil {
				return err
			}
		}
		for _, item := range itens {
			var k struct {
				SK       string `dynamodbav:"SK"`
				TipoItem string `dynamodbav:"tipoItem"`
			}
			if err := attributevalue.UnmarshalMap(item, &k); err != nil {
				return err
			}
			if k.TipoItem == tipoDoPonteiroDoRateio {
				continue // o ponteiro não guarda o nome; a conta dele já foi acertada acima
			}
			_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
				TableName: aws.String(m.tabela), Key: m.chave(e, k.SK),
				UpdateExpression:          aws.String("SET #c = :nome"),
				ConditionExpression:       aws.String("attribute_exists(PK)"),
				ExpressionAttributeNames:  map[string]string{"#c": campo},
				ExpressionAttributeValues: map[string]types.AttributeValue{":nome": s(r.Nome)},
			})
			if err != nil && !dynamo.CondicaoFalhou(err) {
				return err
			}
		}
		if campo != "categoria" {
			return nil
		}
		orcamentos, err := m.orcamentos(ctx, e)
		if err != nil {
			return err
		}
		for _, o := range orcamentos {
			mudou := false
			for i := range o.Itens {
				if o.Itens[i].CategoriaID == r.ID && o.Itens[i].Categoria != r.Nome {
					o.Itens[i].Categoria, mudou = r.Nome, true
				}
			}
			if !mudou {
				continue
			}
			item, err := m.item(e, skOrcamento(o.CentroDeCustoID), o, nil)
			if err != nil {
				return err
			}
			cond, valores := "atualizadoEm = :lido", map[string]types.AttributeValue{":lido": n(o.AtualizadoEm)}
			_, err = m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item,
				ConditionExpression: aws.String(cond), ExpressionAttributeValues: valores})
			if dynamo.CondicaoFalhou(err) {
				continue // trocado no meio: o novo orçamento já veio com o nome atual do catálogo
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Conferência noturna dos resumos

// ConferirResumos recalcula, empresa por empresa, os totais a partir das contas e corrige o item de resumo
// que divergir. A correção é condicionada à versão lida: uma gravação no meio não é sobrescrita (fica para a
// próxima noite). Devolve quantos itens corrigiu.
func (m *Modulo) ConferirResumos(ctx context.Context) (int, error) {
	itens, err := m.doIndice(ctx, 5, pkDasRotinas("RESUMOS"), "", 0)
	if err != nil {
		return 0, err
	}
	empresas := map[string]bool{}
	for _, item := range itens {
		var k struct {
			SK string `dynamodbav:"GSI5SK"`
		}
		if err := attributevalue.UnmarshalMap(item, &k); err != nil {
			return 0, err
		}
		empresa, _, _ := strings.Cut(k.SK, "#")
		empresas[empresa] = true
	}
	corrigidos := 0
	for texto := range empresas {
		id, err := uuid.Parse(texto)
		if err != nil {
			continue
		}
		n, err := m.conferirEmpresa(ctx, tenant.DaRotina(id))
		corrigidos += n
		if err != nil {
			return corrigidos, err
		}
	}
	return corrigidos, nil
}

func (m *Modulo) conferirEmpresa(ctx context.Context, e tenant.EmpresaID) (int, error) {
	lancs, err := m.contasDoPeriodo(ctx, e, filtro{})
	if err != nil {
		return 0, err
	}
	esperado := deltas{}
	for _, l := range lancs {
		esperado.somar(l, 1)
	}
	transferencias, err := m.transferencias(ctx, e)
	if err != nil {
		return 0, err
	}
	for _, t := range transferencias {
		esperado.somarTransferencia(t, 1)
	}
	itens, err := m.doTipo(ctx, e, "RESUMO#")
	if err != nil {
		return 0, err
	}
	gravados := map[string]map[string]types.AttributeValue{}
	for _, item := range itens {
		var k struct {
			SK string `dynamodbav:"SK"`
		}
		if err := attributevalue.UnmarshalMap(item, &k); err != nil {
			return 0, err
		}
		gravados[k.SK] = item
	}
	for sk := range gravados {
		esperado.em(sk)
	}
	corrigidos := 0
	for sk, d := range esperado {
		gravado := gravados[sk]
		if igual(sk, d, gravado) {
			continue
		}
		var versao int64
		if gravado != nil {
			var v struct {
				Versao int64 `dynamodbav:"versao"`
			}
			if err := attributevalue.UnmarshalMap(gravado, &v); err != nil {
				return corrigidos, err
			}
			versao = v.Versao
		}
		item := m.chave(e, sk)
		for _, c := range camposDoResumo(sk) {
			item[c] = n(d.campos[c])
		}
		for f, v := range d.fixos {
			item[f] = s(v)
		}
		if gravado != nil {
			if c, ok := gravado["categoriaId"]; ok {
				item["categoriaId"] = c
			}
		}
		item["versao"] = n(versao + 1)
		_, gpk, gsk := dynamo.Indice(5)
		item[gpk], item[gsk] = s(pkDasRotinas("RESUMOS")), s(e.String()+"#"+sk)
		in := &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item}
		if gravado == nil {
			in.ConditionExpression = aws.String(naoExiste)
		} else {
			cond, valores := versaoIgual(versao)
			in.ConditionExpression, in.ExpressionAttributeValues = aws.String(cond), valores
		}
		_, err := m.c.Gravar(ctx, in)
		if dynamo.CondicaoFalhou(err) {
			continue
		}
		if err != nil {
			return corrigidos, err
		}
		slog.WarnContext(ctx, "financeiro: resumo corrigido na conferência", "empresa", e.String(), "item", sk)
		corrigidos++
	}
	return corrigidos, nil
}

func camposDoResumo(sk string) []string {
	if strings.Contains(sk, "#CAT#") {
		return []string{campoPago, campoPendente, campoQuantidade}
	}
	if strings.HasPrefix(sk, "RESUMO#CONTABANCARIA#") {
		return []string{campoEntradas, campoSaidas, campoQuantidade}
	}
	return []string{campoReceitasRecebidas, campoReceitasPendentes, campoDespesasPagas, campoDespesasPendentes,
		campoQuantidade}
}

// igual diz se o item gravado tem os totais esperados (sem item = tudo zero).
func igual(sk string, d *delta, gravado map[string]types.AttributeValue) bool {
	for _, c := range camposDoResumo(sk) {
		var valor int64
		if v, ok := gravado[c].(*types.AttributeValueMemberN); ok {
			valor, _ = strconv.ParseInt(v.Value, 10, 64)
		}
		if valor != d.campos[c] {
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------------------------------------------
// Agenda

// Rodar agenda as rotinas do módulo até o contexto acabar: os avisos às 7h10 e a conferência dos resumos às
// 3h30 (horário de São Paulo), cada uma com trava (só uma instância roda).
func (m *Modulo) Rodar(ctx context.Context) {
	go m.agendar(ctx, 7, 10, "financeiro.avisos", func(ctx context.Context) error {
		n, err := m.EnviarAvisos(ctx)
		slog.InfoContext(ctx, "financeiro: avisos de vencimento", "enviados", n)
		return err
	})
	go m.agendar(ctx, 7, 20, "financeiro.relatorios", func(ctx context.Context) error {
		n, err := m.EnviarRelatorios(ctx)
		slog.InfoContext(ctx, "financeiro: relatórios por e-mail", "enviados", n)
		return err
	})
	go m.agendar(ctx, 8, 0, "financeiro.regua", func(ctx context.Context) error {
		n, err := m.EnviarCobrancas(ctx)
		slog.InfoContext(ctx, "financeiro: régua de cobrança", "enviados", n)
		return err
	})
	go m.agendar(ctx, 3, 30, "financeiro.conferencia", func(ctx context.Context) error {
		n, err := m.ConferirResumos(ctx)
		slog.InfoContext(ctx, "financeiro: conferência dos resumos", "corrigidos", n)
		return err
	})
}

func (m *Modulo) agendar(ctx context.Context, hora, minuto int, nome string, rotina func(context.Context) error) {
	for {
		agora := m.relogio.Agora().In(fuso)
		proxima := time.Date(agora.Year(), agora.Month(), agora.Day(), hora, minuto, 0, 0, fuso)
		if !proxima.After(agora) {
			proxima = proxima.AddDate(0, 0, 1)
		}
		espera := time.NewTimer(proxima.Sub(agora))
		select {
		case <-ctx.Done():
			espera.Stop()
			return
		case <-espera.C:
		}
		if _, err := m.travas.Executar(ctx, nome, time.Hour, rotina); err != nil {
			slog.ErrorContext(ctx, "financeiro: rotina falhou", "rotina", nome, "erro", err)
		}
	}
}
