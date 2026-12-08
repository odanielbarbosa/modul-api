// Package fila é a fila de tarefas durável (substitui os eventos duráveis e o e-mail pendente do Java): quem quer
// que algo aconteça depois (mandar um e-mail, reagir a um evento de outro módulo) publica uma mensagem, de
// preferência na mesma transação da gravação de negócio (ItemDaTransacao). Um processador em cada cópia da API pega
// as mensagens vencidas, uma cópia por mensagem, e chama o tratador do tipo. Falhou: tenta de novo mais tarde, até
// o máximo de tentativas; aí a mensagem fica como FALHOU para o operador ver.
package fila

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

// Estados da mensagem (no GSI1PK).
const (
	Pendente    = "FILA#PENDENTE"
	Processando = "FILA#PROCESSANDO"
	Falhou      = "FILA#FALHOU"
	// Concluida: tratada com sucesso; fica no índice até o TTL, para o Console de Operação listar.
	Concluida = "FILA#CONCLUIDA"
)

const (
	maximoDeTentativas   = 8
	prazoDoProcessamento = 2 * time.Minute
	guardarConcluida     = 7 * 24 * time.Hour
	guardarFalha         = 30 * 24 * time.Hour
	lote                 = 10
)

// Mensagem é uma tarefa na fila.
type Mensagem struct {
	ID         string          `dynamodbav:"id"`
	Tipo       string          `dynamodbav:"tipo"`
	Dados      json.RawMessage `dynamodbav:"dados"`
	Tentativas int             `dynamodbav:"tentativas"`
	UltimoErro string          `dynamodbav:"ultimoErro,omitempty"`
}

// Tratador processa um tipo de mensagem. Precisa aguentar ser chamado mais de uma vez para a mesma mensagem
// (a cópia pode cair depois de tratar e antes de marcar).
type Tratador func(ctx context.Context, m Mensagem) error

// Fila publica e processa mensagens.
type Fila struct {
	cliente    *dynamo.Cliente
	tabela     string
	relogio    relogio.Relogio
	tratadores map[string]Tratador
}

// Nova cria a fila.
func Nova(c *dynamo.Cliente, r relogio.Relogio) *Fila {
	return &Fila{cliente: c, tabela: c.Tabela(comum.Tabela.Nome), relogio: r, tratadores: map[string]Tratador{}}
}

// Tratar registra o tratador de um tipo. Chamar antes de Rodar.
func (f *Fila) Tratar(tipo string, t Tratador) { f.tratadores[tipo] = t }

type item struct {
	PK     string `dynamodbav:"PK"`
	SK     string `dynamodbav:"SK"`
	GSI1PK string `dynamodbav:"GSI1PK"`
	// GSI1SK = momento (ms, com zeros à esquerda) # id: a ordem de processamento.
	GSI1SK   string `dynamodbav:"GSI1SK"`
	ExpiraEm int64  `dynamodbav:"expiraEm,omitempty"`
	// CriadoEm e FinalizadoEm (ms): para o Console de Operação.
	CriadoEm     int64 `dynamodbav:"criadoEm,omitempty"`
	FinalizadoEm int64 `dynamodbav:"finalizadoEm,omitempty"`
	Mensagem
}

func chave(id string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{
		"PK": &types.AttributeValueMemberS{Value: dynamo.Global("FILA", id)},
		"SK": &types.AttributeValueMemberS{Value: "FILA"},
	}
}

func momento(t time.Time, id string) string { return fmt.Sprintf("%015d#%s", t.UnixMilli(), id) }

// ItemDaTransacao devolve a mensagem como item de uma transação: entra junto com a gravação de negócio, tudo ou
// nada (o "outbox").
func (f *Fila) ItemDaTransacao(tipo string, dados any) (types.TransactWriteItem, error) {
	bruto, err := json.Marshal(dados)
	if err != nil {
		return types.TransactWriteItem{}, err
	}
	id := uuid.NewString()
	av, err := attributevalue.MarshalMap(item{
		PK: dynamo.Global("FILA", id), SK: "FILA", GSI1PK: Pendente, GSI1SK: momento(f.relogio.Agora(), id),
		CriadoEm: f.relogio.Agora().UnixMilli(), Mensagem: Mensagem{ID: id, Tipo: tipo, Dados: bruto},
	})
	if err != nil {
		return types.TransactWriteItem{}, err
	}
	return types.TransactWriteItem{Put: &types.Put{TableName: aws.String(f.tabela), Item: av}}, nil
}

// Publicar põe uma mensagem na fila, sozinha.
func (f *Fila) Publicar(ctx context.Context, tipo string, dados any) error {
	t, err := f.ItemDaTransacao(tipo, dados)
	if err != nil {
		return err
	}
	_, err = f.cliente.Gravar(ctx, &dynamodb.PutItemInput{TableName: t.Put.TableName, Item: t.Put.Item})
	return err
}

// Rodar processa a fila até o contexto acabar, olhando a cada intervalo.
func (f *Fila) Rodar(ctx context.Context, intervalo time.Duration) {
	t := time.NewTicker(intervalo)
	defer t.Stop()
	for {
		if _, err := f.ProcessarVencidas(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "fila: falha ao processar", "erro", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ProcessarVencidas devolve à fila as mensagens largadas por uma cópia que caiu e processa um lote das pendentes
// vencidas. Devolve quantas processou.
func (f *Fila) ProcessarVencidas(ctx context.Context) (int, error) {
	if err := f.recuperarLargadas(ctx); err != nil {
		return 0, err
	}
	vencidas, err := f.buscar(ctx, Pendente)
	if err != nil {
		return 0, err
	}
	processadas := 0
	for _, it := range vencidas {
		pegou, err := f.pegar(ctx, it)
		if err != nil {
			return processadas, err
		}
		if !pegou {
			continue // outra cópia pegou
		}
		f.processar(ctx, it.Mensagem)
		processadas++
	}
	return processadas, nil
}

func (f *Fila) buscar(ctx context.Context, estado string) ([]item, error) {
	indice, pk, sk := dynamo.Indice(1)
	out, err := f.cliente.API.Query(ctx, &dynamodb.QueryInput{
		TableName:              aws.String(f.tabela),
		IndexName:              aws.String(indice),
		KeyConditionExpression: aws.String(pk + " = :estado AND " + sk + " <= :agora"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":estado": &types.AttributeValueMemberS{Value: estado},
			":agora":  &types.AttributeValueMemberS{Value: momento(f.relogio.Agora(), "~")},
		},
		Limit: aws.Int32(lote),
	})
	if err != nil {
		return nil, err
	}
	var itens []item
	if err := attributevalue.UnmarshalListOfMaps(out.Items, &itens); err != nil {
		return nil, err
	}
	return itens, nil
}

// pegar move a mensagem de PENDENTE para PROCESSANDO, com prazo. A condição garante uma cópia por mensagem.
func (f *Fila) pegar(ctx context.Context, it item) (bool, error) {
	_, err := f.cliente.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(f.tabela),
		Key:                 chave(it.ID),
		UpdateExpression:    aws.String("SET GSI1PK = :processando, GSI1SK = :prazo"),
		ConditionExpression: aws.String("GSI1PK = :pendente AND GSI1SK = :antes"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":processando": &types.AttributeValueMemberS{Value: Processando},
			":prazo":       &types.AttributeValueMemberS{Value: momento(f.relogio.Agora().Add(prazoDoProcessamento), it.ID)},
			":pendente":    &types.AttributeValueMemberS{Value: Pendente},
			":antes":       &types.AttributeValueMemberS{Value: it.GSI1SK},
		},
	})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

func (f *Fila) processar(ctx context.Context, m Mensagem) {
	tratador, ok := f.tratadores[m.Tipo]
	var err error
	if !ok {
		err = errors.New("sem tratador para o tipo " + m.Tipo)
	} else {
		err = proteger(ctx, tratador, m)
	}
	if err == nil {
		f.marcar(ctx, m, "", 0, "")
		return
	}
	m.Tentativas++
	slog.WarnContext(ctx, "fila: tratador falhou", "tipo", m.Tipo, "id", m.ID, "tentativa", m.Tentativas, "erro", err.Error())
	if m.Tentativas >= maximoDeTentativas {
		f.marcar(ctx, m, Falhou, guardarFalha, err.Error())
		return
	}
	// espera crescente: 30 s, 1 min, 2 min, 4 min...
	espera := 30 * time.Second << (m.Tentativas - 1)
	f.reagendar(ctx, m, espera, err.Error())
}

func proteger(ctx context.Context, t Tratador, m Mensagem) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("pânico no tratador: %v", v)
		}
	}()
	return t(ctx, m)
}

// marcar conclui (estado vazio: vai para CONCLUIDA e expira) ou marca como falha.
func (f *Fila) marcar(ctx context.Context, m Mensagem, estado string, guardar time.Duration, ultimoErro string) {
	agora := f.relogio.Agora()
	var expressao string
	valores := map[string]types.AttributeValue{
		":tentativas": &types.AttributeValueMemberN{Value: strconv.Itoa(m.Tentativas)},
		":momento":    &types.AttributeValueMemberS{Value: momento(agora, m.ID)},
		":fim":        &types.AttributeValueMemberN{Value: strconv.FormatInt(agora.UnixMilli(), 10)},
	}
	if estado == "" {
		expressao = "SET GSI1PK = :estado, GSI1SK = :momento, tentativas = :tentativas, finalizadoEm = :fim, expiraEm = :expira"
		valores[":estado"] = &types.AttributeValueMemberS{Value: Concluida}
		valores[":expira"] = &types.AttributeValueMemberN{Value: strconv.FormatInt(agora.Add(guardarConcluida).Unix(), 10)}
	} else {
		expressao = "SET GSI1PK = :estado, GSI1SK = :momento, tentativas = :tentativas, ultimoErro = :erro, finalizadoEm = :fim, expiraEm = :expira"
		valores[":estado"] = &types.AttributeValueMemberS{Value: estado}
		valores[":erro"] = &types.AttributeValueMemberS{Value: ultimoErro}
		valores[":expira"] = &types.AttributeValueMemberN{Value: strconv.FormatInt(agora.Add(guardar).Unix(), 10)}
	}
	f.atualizar(ctx, m.ID, expressao, valores)
}

func (f *Fila) reagendar(ctx context.Context, m Mensagem, espera time.Duration, ultimoErro string) {
	f.atualizar(ctx, m.ID, "SET GSI1PK = :pendente, GSI1SK = :momento, tentativas = :tentativas, ultimoErro = :erro",
		map[string]types.AttributeValue{
			":pendente":   &types.AttributeValueMemberS{Value: Pendente},
			":momento":    &types.AttributeValueMemberS{Value: momento(f.relogio.Agora().Add(espera), m.ID)},
			":tentativas": &types.AttributeValueMemberN{Value: strconv.Itoa(m.Tentativas)},
			":erro":       &types.AttributeValueMemberS{Value: ultimoErro},
		})
}

func (f *Fila) atualizar(ctx context.Context, id, expressao string, valores map[string]types.AttributeValue) {
	ctxFim, cancelar := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelar()
	_, err := f.cliente.API.UpdateItem(ctxFim, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(f.tabela),
		Key:                       chave(id),
		UpdateExpression:          aws.String(expressao),
		ExpressionAttributeValues: valores,
	})
	if err != nil {
		// o prazo do processamento vence e a mensagem volta para a fila: o tratador roda de novo
		slog.WarnContext(ctx, "fila: falha ao marcar a mensagem", "id", id, "erro", err.Error())
	}
}

// recuperarLargadas devolve à fila as mensagens em PROCESSANDO com o prazo vencido.
func (f *Fila) recuperarLargadas(ctx context.Context) error {
	largadas, err := f.buscar(ctx, Processando)
	if err != nil {
		return err
	}
	for _, it := range largadas {
		_, err := f.cliente.API.UpdateItem(ctx, &dynamodb.UpdateItemInput{
			TableName:           aws.String(f.tabela),
			Key:                 chave(it.ID),
			UpdateExpression:    aws.String("SET GSI1PK = :pendente, GSI1SK = :momento"),
			ConditionExpression: aws.String("GSI1PK = :processando AND GSI1SK = :antes"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":pendente":    &types.AttributeValueMemberS{Value: Pendente},
				":momento":     &types.AttributeValueMemberS{Value: momento(f.relogio.Agora(), it.ID)},
				":processando": &types.AttributeValueMemberS{Value: Processando},
				":antes":       &types.AttributeValueMemberS{Value: it.GSI1SK},
			},
		})
		if err != nil && !dynamo.CondicaoFalhou(err) {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Console de Operação

// Registro é uma mensagem como o Console de Operação a vê.
type Registro struct {
	Mensagem
	// Estado: Pendente, Processando, Concluida ou Falhou.
	Estado       string
	CriadoEm     time.Time // zero nas mensagens gravadas antes de o campo existir
	ProximaEm    time.Time // só Pendente/Processando: quando sai (ou o prazo do processamento)
	FinalizadoEm time.Time // só Concluida/Falhou
}

// Listar devolve as mensagens num estado (o índice inteiro: a fila é pequena e guarda por dias), sem as vencidas.
func (f *Fila) Listar(ctx context.Context, estado string) ([]Registro, error) {
	indice, pk, _ := dynamo.Indice(1)
	agora := f.relogio.Agora().Unix()
	var lista []Registro
	var inicio map[string]types.AttributeValue
	for {
		out, err := f.cliente.API.Query(ctx, &dynamodb.QueryInput{
			TableName:                 aws.String(f.tabela),
			IndexName:                 aws.String(indice),
			KeyConditionExpression:    aws.String(pk + " = :estado"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":estado": &types.AttributeValueMemberS{Value: estado}},
			ExclusiveStartKey:         inicio,
		})
		if err != nil {
			return nil, err
		}
		var itens []item
		if err := attributevalue.UnmarshalListOfMaps(out.Items, &itens); err != nil {
			return nil, err
		}
		for _, it := range itens {
			if it.ExpiraEm > 0 && it.ExpiraEm < agora {
				continue
			}
			r := Registro{Mensagem: it.Mensagem, Estado: it.GSI1PK}
			if it.CriadoEm > 0 {
				r.CriadoEm = time.UnixMilli(it.CriadoEm).UTC()
			}
			quando := momentoDe(it.GSI1SK)
			switch it.GSI1PK {
			case Pendente, Processando:
				r.ProximaEm = quando
			default:
				r.FinalizadoEm = quando
				if it.FinalizadoEm > 0 {
					r.FinalizadoEm = time.UnixMilli(it.FinalizadoEm).UTC()
				}
			}
			lista = append(lista, r)
		}
		if out.LastEvaluatedKey == nil {
			return lista, nil
		}
		inicio = out.LastEvaluatedKey
	}
}

// momentoDe lê o instante do GSI1SK (ms#id).
func momentoDe(sk string) time.Time {
	ms, _, _ := strings.Cut(sk, "#")
	n, err := strconv.ParseInt(ms, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMilli(n).UTC()
}

// Reenviar põe de volta na fila uma mensagem que desistiu (FALHOU), com as tentativas zeradas: sai na próxima rodada.
// Falso se ela não existe ou não está em FALHOU.
func (f *Fila) Reenviar(ctx context.Context, id string) (bool, error) {
	agora := f.relogio.Agora()
	_, err := f.cliente.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(f.tabela),
		Key:                 chave(id),
		UpdateExpression:    aws.String("SET GSI1PK = :pendente, GSI1SK = :momento, tentativas = :zero REMOVE expiraEm, finalizadoEm"),
		ConditionExpression: aws.String("GSI1PK = :falhou"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pendente": &types.AttributeValueMemberS{Value: Pendente},
			":momento":  &types.AttributeValueMemberS{Value: momento(agora, id)},
			":zero":     &types.AttributeValueMemberN{Value: "0"},
			":falhou":   &types.AttributeValueMemberS{Value: Falhou},
		},
	})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}
