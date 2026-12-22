package operacao

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
	"github.com/odanielbarbosa/modul-api/internal/comum/tarefas"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/operacao/api"
)

// Rotinas (Agendamentos do Java): gravação das capturas a cada 15 s, logs a cada 3 s, batimento e alertas a cada
// minuto (com trava: uma cópia da API só), retenção diária às 3 h (São Paulo, com trava) e o deploy na subida. No fim
// (ctx cancelado), a última gravação.

const (
	intervaloDeGravacao = 15 * time.Second
	intervaloDosLogs    = 3 * time.Second
	travaDoBatimento    = "operacao.batimento"
	travaDosAlertas     = "operacao.alertas"
	travaDaRetencao     = "operacao.retencao"
)

var _ api.Operacao = (*Modulo)(nil)

// Rodar começa as rotinas em segundo plano; devolve um canal fechado quando a última gravação termina.
func (m *Modulo) Rodar(ctx context.Context) <-chan struct{} {
	fim := make(chan struct{})
	go m.registrarDeploy(ctx)
	go m.repetir(ctx, intervaloDosLogs, func(ctx context.Context) { m.gravarLogs(ctx) })
	go m.aCadaMinuto(ctx, 0, travaDoBatimento, func(ctx context.Context) error { m.registrarBatimento(ctx); return nil })
	go m.aCadaMinuto(ctx, 30*time.Second, travaDosAlertas, func(ctx context.Context) error {
		disparos := m.avaliarAlertas(ctx)
		if len(disparos) > 0 {
			slog.InfoContext(ctx, "Console de Operação: alertas disparados", "quantidade", len(disparos))
		}
		return nil
	})
	go m.diariamente(ctx, 3, travaDaRetencao, m.aplicarRetencao)
	go func() {
		defer close(fim)
		m.repetir(ctx, intervaloDeGravacao, m.gravar)
		final, cancelar := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancelar()
		m.gravar(final)
		m.gravarLogs(final)
	}()
	return fim
}

// gravar descarrega as capturas em memória (requisições, erros, segurança, Web Vitals).
func (m *Modulo) gravar(ctx context.Context) {
	inicio := m.relogio.Agora()
	m.gravarRequisicoes(ctx)
	m.gravarErros(ctx)
	m.gravarSeguranca(ctx)
	m.gravarWebVitals(ctx)
	m.gravarVisitas(ctx)
	m.gravarMarcos(ctx)
	tarefas.Registrar(tarefas.Execucao{Nome: "operacao.gravacao", Inicio: inicio,
		Duracao: m.relogio.Agora().Sub(inicio), Sucesso: true})
}

func (m *Modulo) repetir(ctx context.Context, intervalo time.Duration, f func(context.Context)) {
	t := time.NewTicker(intervalo)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			f(ctx)
		}
	}
}

// aCadaMinuto roda no segundo deslocamento de cada minuto, com trava.
func (m *Modulo) aCadaMinuto(ctx context.Context, deslocamento time.Duration, trava string, f func(context.Context) error) {
	for {
		agora := m.relogio.Agora()
		proxima := agora.Truncate(time.Minute).Add(deslocamento)
		if !proxima.After(agora) {
			proxima = proxima.Add(time.Minute)
		}
		espera := time.NewTimer(proxima.Sub(agora))
		select {
		case <-ctx.Done():
			espera.Stop()
			return
		case <-espera.C:
		}
		if _, err := m.travas.Executar(ctx, trava, 50*time.Second, f); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "Console de Operação: rotina falhou", "rotina", trava, "erro", err.Error())
		}
	}
}

func (m *Modulo) diariamente(ctx context.Context, hora int, trava string, f func(context.Context) error) {
	for {
		agora := m.relogio.Agora().In(fuso)
		proxima := time.Date(agora.Year(), agora.Month(), agora.Day(), hora, 0, 0, 0, fuso)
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
		if _, err := m.travas.Executar(ctx, trava, time.Hour, f); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "Console de Operação: rotina diária falhou", "rotina", trava, "erro", err.Error())
		}
	}
}

// RegistrarLog é o gancho do logs.Copiar (ver logs.go).
var _ func(logs.Linha) = (*Modulo)(nil).RegistrarLog

// ---------------------------------------------------------------------------------------------------------------
// Retenção: o DynamoDB Local de produção não aplica o TTL, então a rotina diária varre a tabela (manutenção, fora
// do caminho da requisição) e apaga o que venceu. Apagar um grupo de erro leva o fingerprint e as empresas afetadas
// (com o espelho na partição da empresa).

func (m *Modulo) aplicarRetencao(ctx context.Context) error {
	agora := m.relogio.Agora()
	var lote []types.TransactWriteItem
	var apagados int64
	descarregar := func() error {
		if len(lote) == 0 {
			return nil
		}
		err := m.gravarEmLotes(ctx, lote)
		apagados += int64(len(lote))
		lote = nil
		return err
	}
	apagar := func(chave map[string]types.AttributeValue) {
		lote = append(lote, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chave}})
	}
	var inicio map[string]types.AttributeValue
	var falha error
	for {
		out, err := m.c.API.Scan(ctx, &dynamodb.ScanInput{
			TableName:                 aws.String(m.tabela),
			FilterExpression:          aws.String("expiraEm < :agora"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":agora": n(agora.Unix())},
			ExclusiveStartKey:         inicio,
		})
		if err != nil {
			return err
		}
		for _, item := range out.Items {
			pk, sk := texto(item, dynamo.PK), texto(item, dynamo.SK)
			if sk == "ERRO" && strings.HasPrefix(pk, dynamo.Global("ERRO", "")) {
				if err := m.apagarDependentesDoGrupo(ctx, item, apagar); err != nil {
					falha = errors.Join(falha, err)
				}
			}
			apagar(chave(pk, sk))
			if len(lote) >= 100 {
				if err := descarregar(); err != nil {
					falha = errors.Join(falha, err)
				}
			}
		}
		if out.LastEvaluatedKey == nil {
			break
		}
		inicio = out.LastEvaluatedKey
	}
	if err := descarregar(); err != nil {
		falha = errors.Join(falha, err)
	}
	tarefas.Registrar(tarefas.Execucao{Nome: "operacao.retencao", Inicio: agora, Duracao: m.relogio.Agora().Sub(agora),
		Sucesso: falha == nil, Itens: apagados})
	slog.InfoContext(ctx, "Console de Operação: retenção aplicada", "itensApagados", apagados)
	return falha
}

func (m *Modulo) apagarDependentesDoGrupo(ctx context.Context, grupo map[string]types.AttributeValue,
	apagar func(map[string]types.AttributeValue)) error {
	id, fp := texto(grupo, "id"), texto(grupo, "fingerprint")
	if fp != "" {
		apagar(chave(pkDoFingerprint(fp), "ERROFP"))
	}
	afetadas, err := m.particao(ctx, pkDoErro(id), "AFETADA#", "AFETADA#~")
	if err != nil {
		return err
	}
	for _, a := range afetadas {
		empresa := strings.TrimPrefix(texto(a, dynamo.SK), "AFETADA#")
		apagar(chave(pkDoErro(id), texto(a, dynamo.SK)))
		if pk, ok := pkDaEmpresa(empresa); ok {
			apagar(chave(pk, skDoEspelho(id)))
		}
	}
	return nil
}

func pkDaEmpresa(empresa string) (string, bool) {
	id, err := uuid.Parse(empresa)
	if err != nil {
		return "", false
	}
	return dynamo.DaEmpresa(tenant.DaRotina(id)), true
}

// ---------------------------------------------------------------------------------------------------------------
// Exclusão da empresa e a API da Atividade

// LimparEmpresa apaga um lote dos dados da empresa (a limpeza que a exclusão do plataforma chama até dar 0): os
// itens da partição dela e, pelo espelho, a ligação com os grupos de erro. Desde a primeira chamada a empresa fica
// fora da gravação das capturas em memória.
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	m.excluidas.registrar(e.String())
	lote = min(max(lote, 1), 50)
	out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(dynamo.DaEmpresa(e))},
		ProjectionExpression:      aws.String("PK, SK"),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(int32(lote)),
	})
	if err != nil || len(out.Items) == 0 {
		return 0, err
	}
	var itens []types.TransactWriteItem
	for _, item := range out.Items {
		sk := texto(item, dynamo.SK)
		espelho := types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela),
			Key: chave(dynamo.DaEmpresa(e), sk)}}
		grupo, ok := strings.CutPrefix(sk, "ERROAFETADO#")
		if !ok {
			itens = append(itens, espelho)
			continue
		}
		// a ligação com o grupo sai junto, e o contador de empresas afetadas desce (se a ligação ainda existe)
		_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{espelho,
			{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chave(pkDoErro(grupo), skDaAfetada(e.String())),
				ConditionExpression: aws.String("attribute_exists(PK)")}},
			{Update: &types.Update{TableName: aws.String(m.tabela), Key: chave(pkDoErro(grupo), "ERRO"),
				UpdateExpression:          aws.String("ADD empresasAfetadas :menos"),
				ConditionExpression:       aws.String("attribute_exists(PK)"),
				ExpressionAttributeValues: map[string]types.AttributeValue{":menos": n(-1)}}},
		}})
		if dynamo.CondicaoFalhou(err) {
			itens = append(itens, espelho)
		} else if err != nil {
			return 0, err
		}
	}
	return len(out.Items), m.gravarEmLotes(ctx, itens)
}

// LoginsFalhos da empresa em [inicio, fim) (tela Acessos da Atividade).
func (m *Modulo) LoginsFalhos(ctx context.Context, e tenant.EmpresaID, inicio, fim time.Time, limite int) (
	api.LoginsFalhosDaEmpresa, error) {
	itens, err := m.particao(ctx, dynamo.DaEmpresa(e), "LOGINFALHO#"+chaveDeHora(inicio),
		"LOGINFALHO#"+chaveDeHora(fim.Add(-time.Nanosecond))+"#~")
	if err != nil {
		return api.LoginsFalhosDaEmpresa{}, err
	}
	var r api.LoginsFalhosDaEmpresa
	for _, item := range itens {
		hora := deMs(numero(item, "hora"))
		if hora.Before(inicio.Truncate(time.Hour)) || !hora.Before(fim) {
			continue
		}
		l := api.LoginFalho{Hora: hora, IP: texto(item, "ip"), Email: texto(item, "email"),
			Quantidade: numero(item, "quantidade")}
		r.Total += l.Quantidade
		r.Linhas = append(r.Linhas, l)
	}
	sort.Slice(r.Linhas, func(i, j int) bool {
		a, b := r.Linhas[i], r.Linhas[j]
		switch {
		case !a.Hora.Equal(b.Hora):
			return a.Hora.After(b.Hora)
		case a.Quantidade != b.Quantidade:
			return a.Quantidade > b.Quantidade
		case a.IP != b.IP:
			return a.IP < b.IP
		}
		return a.Email < b.Email
	})
	if limite > 0 && len(r.Linhas) > limite {
		r.Linhas = r.Linhas[:limite]
	}
	return r, nil
}

// ErrosPorDia da empresa em [de, ate] (tela de erros da Atividade).
func (m *Modulo) ErrosPorDia(ctx context.Context, e tenant.EmpresaID, de, ate string) ([]api.ErrosDoDia, error) {
	itens, err := m.particao(ctx, dynamo.DaEmpresa(e), "ERRODIA#"+de, "ERRODIA#"+ate+"#~")
	if err != nil {
		return nil, err
	}
	lista := []api.ErrosDoDia{}
	for _, item := range itens {
		lista = append(lista, api.ErrosDoDia{Dia: texto(item, "dia"), Modulo: texto(item, "modulo"),
			Quantidade: numero(item, "quantidade")})
	}
	sort.Slice(lista, func(i, j int) bool {
		if lista[i].Dia != lista[j].Dia {
			return lista[i].Dia > lista[j].Dia
		}
		return lista[i].Modulo < lista[j].Modulo
	})
	return lista, nil
}
