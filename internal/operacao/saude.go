package operacao

import (
	"context"
	"log/slog"
	"math"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Saúde, batimentos e a visão geral (SondaDeSaude, Batimento, Disponibilidade, ConsultarVisaoGeralUseCase do Java).

const (
	statusUp           = "UP"
	statusDown         = "DOWN"
	statusDesconhecido = "UNKNOWN"
	// limiteDoDisco: abaixo disto livre, o disco fica DOWN (o threshold padrão do diskSpace do actuator).
	limiteDoDisco        = 10 * 1024 * 1024
	retencaoDeBatimentos = 90
)

// saude medida agora: status da aplicação, do banco (a tabela responde) e do disco, com os bytes do disco.
type saude struct {
	app, banco, disco string
	livre, total      *int64
}

// foraDoAr: algum componente DOWN/OUT_OF_SERVICE (UNKNOWN não conta).
func (s saude) foraDoAr() bool {
	fora := func(st string) bool { return st == statusDown || st == "OUT_OF_SERVICE" }
	return fora(s.app) || fora(s.banco) || fora(s.disco)
}

// discoUsadoPercentual com duas casas; nulo sem os bytes.
func (s saude) discoUsadoPercentual() *float64 {
	if s.total == nil || s.livre == nil || *s.total <= 0 {
		return nil
	}
	v := math.Round(float64(*s.total-*s.livre)*10_000/float64(*s.total)) / 100
	return &v
}

// sonda lê a saúde (trocada nos testes).
type sonda interface {
	medir(ctx context.Context) saude
}

type sondaPadrao struct{ m *Modulo }

func (p sondaPadrao) medir(ctx context.Context) saude {
	s := saude{app: statusUp, banco: statusUp, disco: statusDesconhecido}
	ctx, cancelar := context.WithTimeout(ctx, 5*time.Second)
	defer cancelar()
	if _, err := p.m.c.API.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(p.m.tabela)}); err != nil {
		s.banco = statusDown
	}
	if livre, total, ok := espacoEmDisco(p.m.cfg.CaminhoDoDisco); ok {
		s.livre, s.total = &livre, &total
		s.disco = statusUp
		if livre < limiteDoDisco {
			s.disco = statusDown
		}
	}
	if s.banco == statusDown || s.disco == statusDown {
		s.app = statusDown
	}
	return s
}

// ---------------------------------------------------------------------------------------------------------------
// Batimentos: BATIMENTO#<dia UTC> / <minuto> e o resumo do dia BATIMENTOS / <dia> (minutos UP e o primeiro minuto),
// gravados na mesma transação; o batimento repetido no mesmo minuto não conta de novo.

func (m *Modulo) registrarBatimento(ctx context.Context) {
	agora := m.relogio.Agora()
	minuto := agora.UTC().Truncate(time.Minute)
	sd := m.saude.medir(ctx)
	item := map[string]types.AttributeValue{
		dynamo.PK: s(dynamo.Global("BATIMENTO", chaveDeDiaUTC(minuto))), dynamo.SK: s(chaveDeMinuto(minuto)),
		"minuto": n(ms(minuto)), "app": s(sd.app), "banco": s(sd.banco), "disco": s(sd.disco),
		dynamo.ExpiraEm: n(expira(minuto, retencaoDeBatimentos)),
	}
	if sd.livre != nil {
		item["discoLivreBytes"], item["discoTotalBytes"] = n(*sd.livre), n(*sd.total)
	}
	var up int64
	if sd.app == statusUp {
		up = 1
	}
	_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Put: &types.Put{TableName: aws.String(m.tabela), Item: item,
			ConditionExpression: aws.String("attribute_not_exists(PK)")}},
		{Update: &types.Update{TableName: aws.String(m.tabela),
			Key:              chave(dynamo.Global("BATIMENTOS"), chaveDeDiaUTC(minuto)),
			UpdateExpression: aws.String("ADD up :up SET primeiro = if_not_exists(primeiro, :minuto), expiraEm = :expira"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":up": n(up), ":minuto": n(ms(minuto)),
				":expira": n(expira(minuto, retencaoDeBatimentos))}}},
	}})
	if err != nil && !dynamo.CondicaoFalhou(err) {
		slog.WarnContext(ctx, "Console de Operação: batimento não gravado", "erro", err.Error())
	}
}

// disponibilidade é o uptime em % (duas casas) de [inicio, fim): minutos UP / minutos desde o primeiro batimento
// (ou o início); nulo sem batimento. Dia inteiro no período sai do resumo do dia; as pontas, dos minutos.
func (m *Modulo) disponibilidade(ctx context.Context, inicio, fim time.Time) (*float64, error) {
	var up int64
	var primeiro time.Time
	notar := func(t time.Time) {
		if !t.IsZero() && (primeiro.IsZero() || t.Before(primeiro)) {
			primeiro = t
		}
	}
	for dia := inicio.UTC().Truncate(24 * time.Hour); dia.Before(fim); dia = dia.Add(24 * time.Hour) {
		fimDoDia := dia.Add(24 * time.Hour)
		if !dia.Before(inicio) && !fimDoDia.After(fim) {
			itens, err := m.particao(ctx, dynamo.Global("BATIMENTOS"), chaveDeDiaUTC(dia), chaveDeDiaUTC(dia))
			if err != nil {
				return nil, err
			}
			for _, item := range itens {
				up += numero(item, "up")
				notar(deMsOuZero(numero(item, "primeiro")))
			}
			continue
		}
		de, ate := maxTempo(dia, inicio), minTempo(fimDoDia, fim).Add(-time.Minute)
		itens, err := m.particao(ctx, dynamo.Global("BATIMENTO", chaveDeDiaUTC(dia)), chaveDeMinuto(de),
			chaveDeMinuto(ate))
		if err != nil {
			return nil, err
		}
		for _, item := range itens {
			if texto(item, "app") == statusUp {
				up++
			}
			notar(deMsOuZero(numero(item, "minuto")))
		}
	}
	if primeiro.IsZero() {
		return nil, nil
	}
	desde := maxTempo(primeiro, inicio)
	minutos := max(int64(fim.Sub(desde)/time.Minute), up)
	if minutos == 0 {
		return nil, nil
	}
	v := percentual(up, minutos)
	return &v, nil
}

func deMsOuZero(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return deMs(v)
}

func maxTempo(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTempo(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/visao-geral

type respostaDaVisaoGeral struct {
	GeradaEm     *Instante              `json:"geradaEm"`
	Saude        saudeAtual             `json:"saude"`
	VersaoNoAr   versaoNoAr             `json:"versaoNoAr"`
	UltimoDeploy *respostaDeDeploy      `json:"ultimoDeploy"`
	Backups      situacaoDosBackupsJSON `json:"backups"`
	Uptime       uptime                 `json:"uptime"`
	ErrosAbertos int64                  `json:"errosAbertos"`
	UltimaHora   respostaDeRequisicoes  `json:"ultimaHora"`
	Emails       resumoDosEmails        `json:"emails"`
	Eventos      resumoDosEventos       `json:"eventos"`
}

type saudeAtual struct {
	App                  string      `json:"app"`
	Banco                string      `json:"banco"`
	Disco                string      `json:"disco"`
	DiscoUsadoPercentual *Percentual `json:"discoUsadoPercentual"`
	DiscoLivreBytes      *int64      `json:"discoLivreBytes"`
	DiscoTotalBytes      *int64      `json:"discoTotalBytes"`
	EmailConfigurado     bool        `json:"emailConfigurado"`
}

type versaoNoAr struct {
	Versao string `json:"versao"`
	Sha    string `json:"sha"`
}

type situacaoDosBackupsJSON struct {
	Ligados                bool              `json:"ligados"`
	Ultimo                 *respostaDeBackup `json:"ultimo"`
	UltimoSucessoEm        *Instante         `json:"ultimoSucessoEm"`
	HorasDesdeOSucesso     *int64            `json:"horasDesdeOSucesso"`
	Atrasado               bool              `json:"atrasado"`
	LimiteHoras            int               `json:"limiteHoras"`
	UltimoRestore          *respostaDeBackup `json:"ultimoRestore"`
	UltimoRestoreSucessoEm *Instante         `json:"ultimoRestoreSucessoEm"`
	RestoreAtrasado        bool              `json:"restoreAtrasado"`
}

type uptime struct {
	Ultimas24h *Percentual `json:"ultimas24h"`
	Ultimos30d *Percentual `json:"ultimos30d"`
}

func percentualNulo(v *float64) *Percentual {
	if v == nil {
		return nil
	}
	p := Percentual(*v)
	return &p
}

func respostaNula(b *backup) *respostaDeBackup {
	if b == nil {
		return nil
	}
	r := b.resposta()
	return &r
}

func fimDe(b *backup) time.Time {
	if b == nil {
		return time.Time{}
	}
	return deMs(b.Fim)
}

func (m *Modulo) visaoGeral(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	agora := m.relogio.Agora()
	minuto := agora.Truncate(time.Minute)
	configuracao, err := m.carregarAlertas(ctx)
	if err != nil {
		return err
	}
	horas := configuracao.regra(regraBackupAtrasado).valorDoLimite()
	sb, err := m.situacaoDosBackups(ctx)
	if err != nil {
		return err
	}
	lista, err := m.deploys(ctx)
	if err != nil {
		return err
	}
	var primeiro time.Time
	var ultimo *respostaDeDeploy
	if len(lista) > 0 {
		primeiro = deMs(lista[0].IniciadoEm)
		u := lista[len(lista)-1].resposta()
		ultimo = &u
	}
	ligados := m.cfg.TokenDeBackup != ""
	uptime24h, err := m.disponibilidade(ctx, minuto.Add(-24*time.Hour), minuto)
	if err != nil {
		return err
	}
	uptime30d, err := m.disponibilidade(ctx, minuto.Add(-30*24*time.Hour), minuto)
	if err != nil {
		return err
	}
	grupos, err := m.grupos(ctx)
	if err != nil {
		return err
	}
	var abertos int64
	for _, g := range grupos {
		if g.Status == statusAberto {
			abertos++
		}
	}
	ultimaHora, err := m.somarMinutos(ctx, minuto.Add(-59*time.Minute), minuto.Add(time.Minute))
	if err != nil {
		return err
	}
	emails, eventos, err := m.resumoDasFilas(ctx, agora)
	if err != nil {
		return err
	}
	sd := m.saude.medir(ctx)
	ultimoOk := fimDe(sb.ultimoOk)
	backups := situacaoDosBackupsJSON{Ligados: ligados, Ultimo: respostaNula(sb.ultimo),
		UltimoSucessoEm: instanteNulo(ultimoOk),
		Atrasado:        ligados && backupAtrasado(sb.referencia(primeiro), agora, horas), LimiteHoras: horas,
		UltimoRestore: respostaNula(sb.ultimoRestore), UltimoRestoreSucessoEm: instanteNulo(fimDe(sb.ultimoRestoreOk)),
		RestoreAtrasado: sb.restoreAtrasado(agora)}
	if !ultimoOk.IsZero() {
		h := int64(agora.Sub(ultimoOk) / time.Hour)
		backups.HorasDesdeOSucesso = &h
	}
	return web.JSON(w, http.StatusOK, respostaDaVisaoGeral{
		GeradaEm: instante(agora),
		Saude: saudeAtual{App: sd.app, Banco: sd.banco, Disco: sd.disco,
			DiscoUsadoPercentual: percentualNulo(sd.discoUsadoPercentual()), DiscoLivreBytes: sd.livre,
			DiscoTotalBytes: sd.total, EmailConfigurado: m.cfg.EmailConfigurado},
		VersaoNoAr:   versaoNoAr{Versao: m.cfg.Versao, Sha: m.cfg.Versao},
		UltimoDeploy: ultimo, Backups: backups,
		Uptime:       uptime{Ultimas24h: percentualNulo(uptime24h), Ultimos30d: percentualNulo(uptime30d)},
		ErrosAbertos: abertos, UltimaHora: ultimaHora.resposta(), Emails: emails, Eventos: eventos,
	})
}
