package operacao

import (
	"context"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Requisições (CapturaDeRequisicoes + RequisicaoRepositoryJdbc do Java): cada requisição soma numa medida em memória
// por minuto e módulo e por hora e endpoint; a gravação soma (ADD) as medidas nos itens do minuto, da hora e do dia.

const (
	semModulo   = "PLATAFORMA"
	semRota     = "(sem rota)"
	outroMetodo = "OUTRO"
	maximoRota  = 300
)

var metodosConhecidos = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true,
	"HEAD": true, "OPTIONS": true}

func metodoConhecido(metodo string) string {
	if metodosConhecidos[metodo] {
		return metodo
	}
	return outroMetodo
}

type chaveDeModulo struct {
	minuto time.Time
	modulo string
}

type chaveDeEndpoint struct {
	hora                 time.Time
	modulo, metodo, rota string
}

type capturaDeRequisicoes struct {
	mu          sync.Mutex
	porMinuto   map[chaveDeModulo]*medida
	porEndpoint map[chaveDeEndpoint]*medida
	descartadas int64
}

func novaCapturaDeRequisicoes() *capturaDeRequisicoes {
	return &capturaDeRequisicoes{porMinuto: map[chaveDeModulo]*medida{}, porEndpoint: map[chaveDeEndpoint]*medida{}}
}

func (c *capturaDeRequisicoes) registrar(agora time.Time, modulo, metodo, rota string, status int, duracaoMs int64) {
	if modulo == "" {
		modulo = semModulo
	}
	if vazio(rota) {
		rota = semRota
	}
	rota = cortar(rota, maximoRota)
	c.mu.Lock()
	defer c.mu.Unlock()
	somarNa(c.porMinuto, chaveDeModulo{agora.UTC().Truncate(time.Minute), modulo}, status, duracaoMs, &c.descartadas)
	somarNa(c.porEndpoint, chaveDeEndpoint{agora.UTC().Truncate(time.Hour), modulo, metodoConhecido(metodo), rota},
		status, duracaoMs, &c.descartadas)
}

func somarNa[K comparable](mapa map[K]*medida, k K, status int, duracaoMs int64, descartadas *int64) {
	atual, ok := mapa[k]
	if !ok {
		if len(mapa) >= limiteDeChaves {
			*descartadas++
			return
		}
		atual = &medida{}
		mapa[k] = atual
	}
	atual.registrar(status, duracaoMs)
}

func (c *capturaDeRequisicoes) retirar() (map[chaveDeModulo]*medida, map[chaveDeEndpoint]*medida, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	minutos, endpoints, perdidas := c.porMinuto, c.porEndpoint, c.descartadas
	c.porMinuto, c.porEndpoint, c.descartadas = map[chaveDeModulo]*medida{}, map[chaveDeEndpoint]*medida{}, 0
	return minutos, endpoints, perdidas
}

// Retenções (dias), as do Java.
const (
	retencaoPorMinuto = 14
	retencaoPorHora   = 90
)

// gravarRequisicoes soma as medidas em memória no banco: minuto, hora e dia por módulo; hora e dia por endpoint.
func (m *Modulo) gravarRequisicoes(ctx context.Context) {
	minutos, endpoints, perdidas := m.requisicoes.retirar()
	if perdidas > 0 {
		slog.WarnContext(ctx, "Console de Operação: medida(s) de requisição descartada(s) (limite de chaves em memória)",
			"quantidade", perdidas)
	}
	if len(minutos) == 0 && len(endpoints) == 0 {
		return
	}
	horas, dias := map[chaveDeModulo]*medida{}, map[chaveDeModulo]*medida{}
	for k, v := range minutos {
		acumular(horas, chaveDeModulo{k.minuto.Truncate(time.Hour), k.modulo}, *v)
		acumular(dias, chaveDeModulo{porDia.balde(k.minuto), k.modulo}, *v)
	}
	diasDeEndpoint := map[chaveDeEndpoint]*medida{}
	for k, v := range endpoints {
		acumular(diasDeEndpoint, chaveDeEndpoint{k.hora.Truncate(24 * time.Hour), k.modulo, k.metodo, k.rota}, *v)
	}
	falhas := 0
	somar := func(pk, sk string, inicio time.Time, extras map[string]string, med medida, dias int) {
		if err := m.somarMedida(ctx, pk, sk, inicio, extras, med, dias); err != nil {
			falhas++
			slog.WarnContext(ctx, "Console de Operação: medida de requisição descartada, falha ao gravar",
				"chave", pk+" "+sk, "erro", err.Error())
		}
	}
	for k, v := range minutos {
		somar(dynamo.Global("REQMIN", chaveDeHora(k.minuto)), chaveDeMinuto(k.minuto)+"#"+k.modulo, k.minuto,
			map[string]string{"modulo": k.modulo}, *v, retencaoPorMinuto)
	}
	for k, v := range horas {
		somar(dynamo.Global("REQHORA", chaveDeDiaUTC(k.minuto)), chaveDeHora(k.minuto)+"#"+k.modulo, k.minuto,
			map[string]string{"modulo": k.modulo}, *v, retencaoPorHora)
	}
	for k, v := range dias {
		dia := k.minuto.In(fuso)
		somar(dynamo.Global("REQDIA", dia.Format("2006-01")), dia.Format(formatoDeDia)+"#"+k.modulo, k.minuto,
			map[string]string{"modulo": k.modulo}, *v, retencaoPorHora)
	}
	for k, v := range endpoints {
		somar(dynamo.Global("REQEND", chaveDeDiaUTC(k.hora)), chaveDeHora(k.hora)+"#"+k.metodo+"#"+k.rota, k.hora,
			map[string]string{"modulo": k.modulo, "metodo": k.metodo, "rota": k.rota}, *v, retencaoPorHora)
	}
	for k, v := range diasDeEndpoint {
		somar(dynamo.Global("REQENDDIA", chaveDeMesUTC(k.hora)), chaveDeDiaUTC(k.hora)+"#"+k.metodo+"#"+k.rota, k.hora,
			map[string]string{"modulo": k.modulo, "metodo": k.metodo, "rota": k.rota}, *v, retencaoPorHora)
	}
	if falhas > 0 {
		slog.WarnContext(ctx, "Console de Operação: medidas de requisição descartadas", "itens", falhas)
	}
}

func acumular[K comparable](mapa map[K]*medida, k K, v medida) {
	atual, ok := mapa[k]
	if !ok {
		atual = &medida{}
		mapa[k] = atual
	}
	atual.somar(v)
}

// somarMedida soma (ADD) a medida no item e sobe o máximo (SET condicional, numa segunda escrita).
func (m *Modulo) somarMedida(ctx context.Context, pk, sk string, inicio time.Time, extras map[string]string,
	med medida, dias int) error {
	valores := map[string]types.AttributeValue{
		":total": n(med.Total), ":e4": n(med.Erros4xx), ":e5": n(med.Erros5xx), ":e503": n(med.Erros503),
		":soma": n(med.SomaMs), ":inicio": n(ms(inicio)), ":expira": n(expira(inicio, dias)),
	}
	nomes := map[string]string{"#total": "total"}
	adicionar := []string{"#total :total", "erros4xx :e4", "erros5xx :e5", "erros503 :e503", "somaMs :soma"}
	for i, q := range med.Baldes {
		if q > 0 {
			nome := "b" + strconv.Itoa(i)
			adicionar = append(adicionar, nome+" :"+nome)
			valores[":"+nome] = n(q)
		}
	}
	definir := []string{"inicio = :inicio", "expiraEm = :expira"}
	for k, v := range extras {
		definir = append(definir, "#"+k+" = :"+k)
		nomes["#"+k] = k
		valores[":"+k] = s(v)
	}
	sort.Strings(definir)
	if _, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(m.tabela),
		Key:                       chave(pk, sk),
		UpdateExpression:          aws.String("ADD " + strings.Join(adicionar, ", ") + " SET " + strings.Join(definir, ", ")),
		ExpressionAttributeNames:  nomes,
		ExpressionAttributeValues: valores,
	}); err != nil {
		return err
	}
	if med.MaximoMs <= 0 {
		return nil
	}
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(m.tabela),
		Key:                       chave(pk, sk),
		UpdateExpression:          aws.String("SET maximoMs = :max"),
		ConditionExpression:       aws.String("attribute_not_exists(maximoMs) OR maximoMs < :max"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":max": n(med.MaximoMs)},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// medidaDoItem lê a medida gravada.
func medidaDoItem(item map[string]types.AttributeValue) medida {
	var med medida
	med.Total = numero(item, "total")
	med.Erros4xx = numero(item, "erros4xx")
	med.Erros5xx = numero(item, "erros5xx")
	med.Erros503 = numero(item, "erros503")
	med.SomaMs = numero(item, "somaMs")
	med.MaximoMs = numero(item, "maximoMs")
	for i := range med.Baldes {
		med.Baldes[i] = numero(item, "b"+strconv.Itoa(i))
	}
	return med
}

func numero(item map[string]types.AttributeValue, nome string) int64 {
	if v, ok := item[nome].(*types.AttributeValueMemberN); ok {
		x, _ := strconv.ParseInt(v.Value, 10, 64)
		return x
	}
	return 0
}

func texto(item map[string]types.AttributeValue, nome string) string {
	if v, ok := item[nome].(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

// pontoDeRequisicoes é a medida de um balde de um módulo.
type pontoDeRequisicoes struct {
	inicio time.Time
	modulo string
	medida medida
}

// serieDeRequisicoes lê os baldes do intervalo (minuto, hora ou dia), por módulo.
func (m *Modulo) serieDeRequisicoes(ctx context.Context, i intervalo) ([]pontoDeRequisicoes, error) {
	var particoes []string
	switch i.granularidade {
	case porMinuto:
		for _, h := range horasUTC(i.inicio, i.fim) {
			particoes = append(particoes, dynamo.Global("REQMIN", h))
		}
	case porHora:
		for _, d := range diasUTC(i.inicio, i.fim) {
			particoes = append(particoes, dynamo.Global("REQHORA", d))
		}
	default:
		vistos := map[string]bool{}
		for b := i.inicio; b.Before(i.fim); b = porDia.proximo(b) {
			mes := b.In(fuso).Format("2006-01")
			if !vistos[mes] {
				vistos[mes] = true
				particoes = append(particoes, dynamo.Global("REQDIA", mes))
			}
		}
	}
	var pontos []pontoDeRequisicoes
	for _, pk := range particoes {
		itens, err := m.particao(ctx, pk, "", "")
		if err != nil {
			return nil, err
		}
		for _, item := range itens {
			inicio := deMs(numero(item, "inicio"))
			if inicio.Before(i.inicio) || !inicio.Before(i.fim) {
				continue
			}
			pontos = append(pontos, pontoDeRequisicoes{inicio: inicio, modulo: texto(item, "modulo"),
				medida: medidaDoItem(item)})
		}
	}
	return pontos, nil
}

// somarMinutos soma as medidas por minuto de [inicio, fim) (todos os módulos).
func (m *Modulo) somarMinutos(ctx context.Context, inicio, fim time.Time) (medida, error) {
	pontos, err := m.serieDeRequisicoes(ctx, intervalo{inicio: inicio, fim: fim, granularidade: porMinuto})
	var total medida
	for _, p := range pontos {
		total.somar(p.medida)
	}
	return total, err
}

type medidaDeEndpoint struct {
	metodo, rota, modulo string
	medida               medida
}

// endpoints soma as medidas por endpoint de [inicio, fim): pelas horas até 2 dias, pelos dias (UTC) acima disso (o
// primeiro dia entra inteiro; no Java, a soma é por hora).
func (m *Modulo) endpoints(ctx context.Context, inicio, fim time.Time) ([]medidaDeEndpoint, error) {
	porHora := fim.Sub(inicio) <= 48*time.Hour
	var particoes []string
	if porHora {
		for _, d := range diasUTC(inicio, fim) {
			particoes = append(particoes, dynamo.Global("REQEND", d))
		}
	} else {
		vistos := map[string]bool{}
		for _, d := range diasUTC(inicio, fim) {
			if mes := d[:7]; !vistos[mes] {
				vistos[mes] = true
				particoes = append(particoes, dynamo.Global("REQENDDIA", mes))
			}
		}
	}
	desde := inicio
	if !porHora {
		desde = inicio.UTC().Truncate(24 * time.Hour)
	}
	type chaveDoEndpoint struct{ metodo, rota, modulo string }
	somas := map[chaveDoEndpoint]*medida{}
	for _, pk := range particoes {
		itens, err := m.particao(ctx, pk, "", "")
		if err != nil {
			return nil, err
		}
		for _, item := range itens {
			t := deMs(numero(item, "inicio"))
			if t.Before(desde) || !t.Before(fim) {
				continue
			}
			acumular(somas, chaveDoEndpoint{texto(item, "metodo"), texto(item, "rota"), texto(item, "modulo")},
				medidaDoItem(item))
		}
	}
	lista := make([]medidaDeEndpoint, 0, len(somas))
	for k, v := range somas {
		lista = append(lista, medidaDeEndpoint{metodo: k.metodo, rota: k.rota, modulo: k.modulo, medida: *v})
	}
	return lista, nil
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/desempenho

type respostaDeDesempenho struct {
	Periodo             string                `json:"periodo"`
	Granularidade       string                `json:"granularidade"`
	Inicio              *Instante             `json:"inicio"`
	Fim                 *Instante             `json:"fim"`
	Total               respostaDeRequisicoes `json:"total"`
	Modulos             []serieDoModulo       `json:"modulos"`
	EndpointsMaisLentos []endpointLento       `json:"endpointsMaisLentos"`
}

type serieDoModulo struct {
	Modulo string                `json:"modulo"`
	Total  respostaDeRequisicoes `json:"total"`
	Pontos []pontoDeDesempenho   `json:"pontos"`
}

type pontoDeDesempenho struct {
	Inicio             *Instante  `json:"inicio"`
	Requisicoes        int64      `json:"requisicoes"`
	Erros5xx           int64      `json:"erros5xx"`
	Erros5xxPercentual Percentual `json:"erros5xxPercentual"`
	MediaMs            int64      `json:"mediaMs"`
	P95Ms              int64      `json:"p95Ms"`
}

type endpointLento struct {
	Metodo             string     `json:"metodo"`
	Rota               string     `json:"rota"`
	Modulo             string     `json:"modulo"`
	Requisicoes        int64      `json:"requisicoes"`
	Erros5xxPercentual Percentual `json:"erros5xxPercentual"`
	MediaMs            int64      `json:"mediaMs"`
	P95Ms              int64      `json:"p95Ms"`
	MaximoMs           int64      `json:"maximoMs"`
}

const endpointsMaisLentos = 10

func (m *Modulo) desempenho(w http.ResponseWriter, r *http.Request) error {
	p, err := lerPeriodo(r.URL.Query().Get("periodo"), periodoDeUmDia)
	if err != nil {
		return err
	}
	ctx := r.Context()
	agora := m.relogio.Agora()
	i := cobrindo(agora, p.duracao, p.granularidade)
	pontos, err := m.serieDeRequisicoes(ctx, i)
	if err != nil {
		return err
	}
	porModulo := map[string]map[time.Time]medida{}
	for _, ponto := range pontos {
		if porModulo[ponto.modulo] == nil {
			porModulo[ponto.modulo] = map[time.Time]medida{}
		}
		atual := porModulo[ponto.modulo][ponto.inicio]
		atual.somar(ponto.medida)
		porModulo[ponto.modulo][ponto.inicio] = atual
	}
	nomes := make([]string, 0, len(porModulo))
	for nome := range porModulo {
		nomes = append(nomes, nome)
	}
	sort.Strings(nomes)
	var total medida
	resposta := respostaDeDesempenho{Periodo: p.codigo, Granularidade: i.granularidade.String(),
		Inicio: instante(i.inicio), Fim: instante(i.fim), Modulos: []serieDoModulo{},
		EndpointsMaisLentos: []endpointLento{}}
	baldes := i.baldes()
	for _, nome := range nomes {
		var doModulo medida
		serie := serieDoModulo{Modulo: nome, Pontos: make([]pontoDeDesempenho, 0, len(baldes))}
		for _, b := range baldes {
			med := porModulo[nome][b]
			doModulo.somar(med)
			serie.Pontos = append(serie.Pontos, pontoDeDesempenho{Inicio: instante(b), Requisicoes: med.Total,
				Erros5xx: med.Erros5xx, Erros5xxPercentual: Percentual(percentual(med.Erros5xx, med.Total)),
				MediaMs: med.media(), P95Ms: med.p95()})
		}
		total.somar(doModulo)
		serie.Total = doModulo.resposta()
		resposta.Modulos = append(resposta.Modulos, serie)
	}
	resposta.Total = total.resposta()
	horas := cobrindo(agora, p.duracao, porHora)
	lista, err := m.endpoints(ctx, horas.inicio, horas.fim)
	if err != nil {
		return err
	}
	sort.SliceStable(lista, func(a, b int) bool {
		x, y := lista[a].medida, lista[b].medida
		if x.p95() != y.p95() {
			return x.p95() > y.p95()
		}
		if x.media() != y.media() {
			return x.media() > y.media()
		}
		return lista[a].rota < lista[b].rota
	})
	for _, e := range lista {
		if e.medida.Total == 0 {
			continue
		}
		if len(resposta.EndpointsMaisLentos) == endpointsMaisLentos {
			break
		}
		resposta.EndpointsMaisLentos = append(resposta.EndpointsMaisLentos, endpointLento{Metodo: e.metodo,
			Rota: e.rota, Modulo: e.modulo, Requisicoes: e.medida.Total,
			Erros5xxPercentual: Percentual(percentual(e.medida.Erros5xx, e.medida.Total)), MediaMs: e.medida.media(),
			P95Ms: e.medida.p95(), MaximoMs: e.medida.MaximoMs})
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/consultas-lentas

type respostaDeConsultasLentas struct {
	Disponivel bool       `json:"disponivel"`
	Motivo     string     `json:"motivo"`
	Consultas  []struct{} `json:"consultas"`
}

// consultasLentas: no Java vinha do pg_stat_statements; o DynamoDB não tem equivalente (disponivel=false, como o Java
// sem a extensão).
func (m *Modulo) consultasLentas(w http.ResponseWriter, r *http.Request) error {
	if v := strings.TrimSpace(r.URL.Query().Get("limite")); v != "" {
		if _, err := strconv.Atoi(v); err != nil {
			return requisicaoInvalida("Valor inválido para o parâmetro 'limite': " + v)
		}
	}
	return web.JSON(w, http.StatusOK, respostaDeConsultasLentas{Disponivel: false,
		Motivo:    "O banco é o DynamoDB: não há estatística de consultas (pg_stat_statements) para mostrar.",
		Consultas: []struct{}{}})
}
