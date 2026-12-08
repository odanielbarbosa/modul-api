package operacao

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"regexp"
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

// Web Vitals do navegador (MetricaWebVital, ChaveDeWebVital, CapturaDeWebVitals do Java): histograma por hora, rota
// (sem ids), versão do front e métrica; o p75 sai do histograma. E o relatório de violação da CSP, que vira erro do
// navegador.

type metricaWebVital struct {
	nome      string
	limites   []int64
	bom, ruim int64
	fator     float64
}

var metricas = []metricaWebVital{
	{"LCP", []int64{250, 500, 1000, 1500, 2000, 2500, 3000, 4000, 5000, 7500, 10000}, 2500, 4000, 1},
	{"INP", []int64{25, 50, 100, 150, 200, 300, 500, 750, 1000, 2000}, 200, 500, 1},
	{"CLS", []int64{10, 25, 50, 75, 100, 150, 250, 500, 1000}, 100, 250, 1000},
	{"TTFB", []int64{50, 100, 200, 400, 600, 800, 1000, 1800, 3000, 5000}, 800, 1800, 1},
	{"FCP", []int64{250, 500, 1000, 1500, 1800, 2500, 3000, 4000, 6000}, 1800, 3000, 1},
}

func metricaPeloNome(nome string) (metricaWebVital, bool) {
	nome = strings.ToUpper(strings.TrimSpace(nome))
	for _, m := range metricas {
		if m.nome == nome {
			return m, true
		}
	}
	return metricaWebVital{}, false
}

func (m metricaWebVital) balde(valor float64) int {
	v := max(0, int64(math.Round(valor*m.fator)))
	for i, limite := range m.limites {
		if v <= limite {
			return i
		}
	}
	return len(m.limites)
}

func (m metricaWebVital) p75(contagens []int64) int64 {
	var total int64
	for _, c := range contagens {
		total += c
	}
	if total == 0 {
		return 0
	}
	alvo := int64(math.Ceil(float64(total) * 0.75))
	var acumulado int64
	for i, c := range contagens {
		acumulado += c
		if acumulado >= alvo {
			if i < len(m.limites) {
				return m.limites[i]
			}
			break
		}
	}
	return m.limites[len(m.limites)-1] * 2
}

func (m metricaWebVital) avaliar(p75 int64) string {
	switch {
	case p75 <= m.bom:
		return "BOM"
	case p75 <= m.ruim:
		return "MELHORAR"
	}
	return "RUIM"
}

var idNaRota = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|\d+)$`)

// rotaDoWebVital é o ChaveDeWebVital.rota do Java: sem query e âncora, ids viram :id, começa com /, até 120.
func rotaDoWebVital(rota string) string {
	if vazio(rota) {
		return "/"
	}
	limpa := semQueryString(strings.TrimSpace(rota))
	if !strings.HasPrefix(limpa, "/") {
		limpa = "/" + limpa
	}
	partes := strings.Split(limpa, "/")
	for i, p := range partes {
		if i > 0 && idNaRota.MatchString(p) {
			partes[i] = ":id"
		}
	}
	return cortar(strings.Join(partes, "/"), 120)
}

func versaoDoWebVital(versao string) string {
	if vazio(versao) {
		return "?"
	}
	return cortar(strings.TrimSpace(versao), 40)
}

type chaveDeWebVital struct {
	hora                  time.Time
	rota, versao, metrica string
}

type capturaDeWebVitals struct {
	mu           sync.Mutex
	pendentes    map[chaveDeWebVital][]int64
	horaDoTeto   time.Time
	chavesDaHora map[string]bool
}

func novaCapturaDeWebVitals() *capturaDeWebVitals {
	return &capturaDeWebVitals{pendentes: map[chaveDeWebVital][]int64{}, chavesDaHora: map[string]bool{}}
}

type amostraDeWebVital struct {
	rota, versao string
	metrica      metricaWebVital
	valor        float64
}

func (c *capturaDeWebVitals) registrar(agora time.Time, amostras []amostraDeWebVital) {
	c.mu.Lock()
	defer c.mu.Unlock()
	hora := agora.UTC().Truncate(time.Hour)
	if hora.After(c.horaDoTeto) {
		c.horaDoTeto, c.chavesDaHora = hora, map[string]bool{}
	}
	for _, a := range amostras {
		k := chaveDeWebVital{hora: hora, rota: rotaDoWebVital(a.rota), versao: versaoDoWebVital(a.versao),
			metrica: a.metrica.nome}
		rotaEVersao := k.rota + "|" + k.versao
		if !c.chavesDaHora[rotaEVersao] {
			if len(c.chavesDaHora) >= novasChavesDeWebVitalsPorHora {
				k.rota = excedente
			} else {
				c.chavesDaHora[rotaEVersao] = true
			}
		}
		baldes := c.pendentes[k]
		if baldes == nil {
			baldes = make([]int64, len(a.metrica.limites)+1)
			c.pendentes[k] = baldes
		}
		baldes[a.metrica.balde(a.valor)]++
	}
}

func (c *capturaDeWebVitals) retirar() map[chaveDeWebVital][]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	lote := c.pendentes
	c.pendentes = map[chaveDeWebVital][]int64{}
	return lote
}

const retencaoDeWebVitals = 90

func (m *Modulo) gravarWebVitals(ctx context.Context) {
	for k, baldes := range m.webVitals.retirar() {
		valores := map[string]types.AttributeValue{":hora": n(ms(k.hora)), ":rota": s(k.rota), ":versao": s(k.versao),
			":metrica": s(k.metrica), ":expira": n(expira(k.hora, retencaoDeWebVitals))}
		var adicionar []string
		for i, q := range baldes {
			if q > 0 {
				nome := "b" + strconv.Itoa(i)
				adicionar = append(adicionar, nome+" :"+nome)
				valores[":"+nome] = n(q)
			}
		}
		_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String(m.tabela),
			Key: chave(dynamo.Global("WV", chaveDeDiaUTC(k.hora)),
				chaveDeHora(k.hora)+"#"+k.rota+"#"+k.versao+"#"+k.metrica),
			UpdateExpression: aws.String("ADD " + strings.Join(adicionar, ", ") +
				" SET hora = :hora, rota = :rota, versao = :versao, metrica = :metrica, expiraEm = :expira"),
			ExpressionAttributeValues: valores,
		})
		if err != nil {
			slog.WarnContext(ctx, "Console de Operação: chave de Web Vitals descartada, falha ao gravar", "erro", err.Error())
		}
	}
}

// ---------------------------------------------------------------------------------------------------------------
// POST /operacao/web-vitals e GET /operacao/web-vitals

type pedidoDeWebVitals struct {
	Versao   string `json:"versao" validate:"max=64" msg:"max:versao: no máximo 64 caracteres"`
	Amostras []*struct {
		Rota    string   `json:"rota" validate:"naovazio,max=300" msg:"naovazio:rota é obrigatória|max:rota: no máximo 300 caracteres"`
		Metrica string   `json:"metrica" validate:"naovazio,max=10" msg:"naovazio:metrica é obrigatória|max:metrica: no máximo 10 caracteres"`
		Valor   *float64 `json:"valor" validate:"required,gte=0" msg:"required:valor é obrigatório|gte:valor não pode ser negativo"`
	} `json:"amostras" validate:"required,min=1,max=50,dive,required" msg:"required,min:amostras é obrigatório|max:amostras: no máximo 50 por envio"`
}

// telemetria aplica o limite do navegador (60 por minuto, por IP e rota) e o teto do corpo.
func (m *Modulo) telemetria(w http.ResponseWriter, r *http.Request) ([]byte, bool, error) {
	if err := m.limites.Consumir(r.Context(), "telemetria-front:"+web.IPDoCliente(r)+":"+r.URL.Path, 60,
		time.Minute); err != nil {
		return nil, false, err
	}
	corpo, ok := lerCorpoLimitado(w, r, maximoDoCorpoDoNavegador)
	return corpo, ok, nil
}

func (m *Modulo) registrarWebVitals(w http.ResponseWriter, r *http.Request) error {
	corpo, ok, err := m.telemetria(w, r)
	if err != nil || !ok {
		return err
	}
	var pedido pedidoDeWebVitals
	if err := lerJSONDe(corpo, &pedido); err != nil {
		return err
	}
	var amostras []amostraDeWebVital
	for _, a := range pedido.Amostras {
		if metrica, ok := metricaPeloNome(a.Metrica); ok {
			amostras = append(amostras, amostraDeWebVital{rota: a.Rota, versao: pedido.Versao, metrica: metrica,
				valor: *a.Valor})
		}
	}
	m.webVitals.registrar(m.relogio.Agora(), amostras)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type respostaDeWebVitals struct {
	Periodo string            `json:"periodo"`
	Rotas   []rotaDeWebVitals `json:"rotas"`
}

type rotaDeWebVitals struct {
	Rota     string          `json:"rota"`
	Versao   string          `json:"versao"`
	Amostras int64           `json:"amostras"`
	Metricas []metricaDaRota `json:"metricas"`
}

type metricaDaRota struct {
	Metrica   string `json:"metrica"`
	P75       int64  `json:"p75"`
	Amostras  int64  `json:"amostras"`
	Avaliacao string `json:"avaliacao"`
}

const rotasDeWebVitals = 50

func (m *Modulo) consultarWebVitals(w http.ResponseWriter, r *http.Request) error {
	p, err := lerPeriodo(r.URL.Query().Get("periodo"), periodoDeUmDia)
	if err != nil {
		return err
	}
	agora := m.relogio.Agora()
	desde := agora.Add(-p.duracao)
	type chaveDaRota struct{ rota, versao string }
	baldes := map[chaveDaRota]map[string][]int64{}
	totais := map[chaveDaRota]int64{}
	for _, dia := range diasUTC(desde, agora.Add(time.Hour)) {
		itens, err := m.particao(r.Context(), dynamo.Global("WV", dia), "", "")
		if err != nil {
			return err
		}
		for _, item := range itens {
			if deMs(numero(item, "hora")).Before(desde) {
				continue
			}
			metrica, ok := metricaPeloNome(texto(item, "metrica"))
			if !ok {
				continue
			}
			k := chaveDaRota{texto(item, "rota"), texto(item, "versao")}
			if baldes[k] == nil {
				baldes[k] = map[string][]int64{}
			}
			lista := baldes[k][metrica.nome]
			if lista == nil {
				lista = make([]int64, len(metrica.limites)+1)
				baldes[k][metrica.nome] = lista
			}
			for i := range lista {
				q := numero(item, "b"+strconv.Itoa(i))
				lista[i] += q
				totais[k] += q
			}
		}
	}
	principais := make([]chaveDaRota, 0, len(totais))
	for k := range totais {
		principais = append(principais, k)
	}
	sort.Slice(principais, func(i, j int) bool {
		a, b := principais[i], principais[j]
		if totais[a] != totais[b] {
			return totais[a] > totais[b]
		}
		if a.rota != b.rota {
			return a.rota < b.rota
		}
		return a.versao < b.versao
	})
	if len(principais) > rotasDeWebVitals {
		principais = principais[:rotasDeWebVitals]
	}
	// a ordem do Java: rota, versão; depois, estável, por amostras desc
	sort.Slice(principais, func(i, j int) bool {
		if principais[i].rota != principais[j].rota {
			return principais[i].rota < principais[j].rota
		}
		return principais[i].versao < principais[j].versao
	})
	resposta := respostaDeWebVitals{Periodo: p.codigo, Rotas: []rotaDeWebVitals{}}
	for _, k := range principais {
		nomes := make([]string, 0, len(baldes[k]))
		for nome := range baldes[k] {
			nomes = append(nomes, nome)
		}
		sort.Strings(nomes)
		rota := rotaDeWebVitals{Rota: k.rota, Versao: k.versao, Metricas: []metricaDaRota{}}
		for _, nome := range nomes {
			metrica, _ := metricaPeloNome(nome)
			contagens := baldes[k][nome]
			var amostras int64
			for _, q := range contagens {
				amostras += q
			}
			p75 := metrica.p75(contagens)
			rota.Metricas = append(rota.Metricas, metricaDaRota{Metrica: nome, P75: p75, Amostras: amostras,
				Avaliacao: metrica.avaliar(p75)})
			rota.Amostras += amostras
		}
		resposta.Rotas = append(resposta.Rotas, rota)
	}
	sort.SliceStable(resposta.Rotas, func(i, j int) bool { return resposta.Rotas[i].Amostras > resposta.Rotas[j].Amostras })
	return web.JSON(w, http.StatusOK, resposta)
}

// ---------------------------------------------------------------------------------------------------------------
// POST /operacao/csp (CspController do Java): aceita {"csp-report": {...}} e a lista da Reporting API

const maximoDeViolacoes = 20

func textoDoRelatorio(no map[string]any, nomes ...string) string {
	for _, nome := range nomes {
		if v, ok := no[nome].(string); ok && !vazio(v) {
			return cortar(v, 300)
		}
	}
	return ""
}

// origemBloqueada reduz o endereço bloqueado à origem (esquema://host[:porta]) ou à palavra (inline, eval...).
func origemBloqueada(bloqueado string) string {
	if vazio(bloqueado) {
		return "?"
	}
	limpo := strings.TrimSpace(bloqueado)
	if u, err := url.Parse(limpo); err == nil && u.Scheme != "" && u.Hostname() != "" {
		origem := u.Scheme + "://" + u.Hostname()
		if u.Port() != "" {
			origem += ":" + u.Port()
		}
		return origem
	}
	if i := strings.Index(limpo, ":"); i > 0 {
		return limpo[:i]
	}
	return cortar(limpo, 40)
}

func caminhoDoDocumento(documento string) string {
	if documento == "" {
		return ""
	}
	u, err := url.Parse(documento)
	if err != nil {
		return ""
	}
	if vazio(u.Path) {
		return "/"
	}
	return u.Path
}

func violacoes(corpo []byte) []map[string]any {
	var raiz any
	if err := json.Unmarshal(corpo, &raiz); err != nil {
		return nil
	}
	switch v := raiz.(type) {
	case map[string]any:
		if relatorio, ok := v["csp-report"].(map[string]any); ok {
			return []map[string]any{relatorio}
		}
	case []any:
		var lista []map[string]any
		for _, x := range v {
			relatorio, ok := x.(map[string]any)
			if !ok || relatorio["type"] != "csp-violation" || len(lista) >= maximoDeViolacoes {
				continue
			}
			if corpo, ok := relatorio["body"].(map[string]any); ok {
				lista = append(lista, corpo)
			}
		}
		return lista
	}
	return nil
}

func (m *Modulo) registrarCsp(w http.ResponseWriter, r *http.Request) error {
	corpo, ok, err := m.telemetria(w, r)
	if err != nil || !ok {
		return err
	}
	agora := m.relogio.Agora()
	for _, v := range violacoes(corpo) {
		diretiva := textoDoRelatorio(v, "effective-directive", "effectiveDirective", "violated-directive",
			"violatedDirective")
		bloqueado := origemBloqueada(textoDoRelatorio(v, "blocked-uri", "blockedURL", "blockedUri"))
		documento := textoDoRelatorio(v, "document-uri", "documentURL", "documentUri")
		curta := "?"
		if campos := strings.Fields(diretiva); len(campos) > 0 {
			curta = campos[0]
		}
		m.erros.registrar(doFront("CSP "+curta, curta+" bloqueou "+bloqueado, "", documento,
			caminhoDoDocumento(documento), "", "", "", agora))
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
