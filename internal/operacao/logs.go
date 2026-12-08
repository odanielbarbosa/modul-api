package operacao

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Logs da aplicação na aba Logs (AppenderDeLogs + FilaDeLogs + LogRepositoryJdbc do Java): toda linha INFO ou acima
// (logs.Copiar) entra numa fila em memória limitada e é gravada em lote a cada 3 s, mascarada, com 7 dias de
// retenção. A busca por trace ID (o X-Request-Id) vai pelo GSI1.

const (
	retencaoDeLogs      = 7
	maximoMensagemDoLog = 2000
	maximoStackDoLog    = 4000
	maximoStackNaFila   = 16_000
	loteDeLogs          = 500
	limiteDoTrace       = 1000
)

type linhaDeLog struct {
	PK        string `dynamodbav:"PK"`
	SK        string `dynamodbav:"SK"`
	GSI1PK    string `dynamodbav:"GSI1PK,omitempty"`
	GSI1SK    string `dynamodbav:"GSI1SK,omitempty"`
	ID        int64  `dynamodbav:"id"`
	Instante  int64  `dynamodbav:"instante"`
	Nivel     string `dynamodbav:"nivel"`
	Logger    string `dynamodbav:"logger,omitempty"`
	Mensagem  string `dynamodbav:"mensagem"`
	Stack     string `dynamodbav:"stack,omitempty"`
	TraceID   string `dynamodbav:"traceId,omitempty"`
	Modulo    string `dynamodbav:"modulo,omitempty"`
	EmpresaID string `dynamodbav:"empresaId,omitempty"`
	UsuarioID string `dynamodbav:"usuarioId,omitempty"`
	ExpiraEm  int64  `dynamodbav:"expiraEm"`
}

type capturaDeLogs struct {
	ligada      bool
	mu          sync.Mutex
	fila        []linhaDeLog
	descartadas int64
	sequencia   atomic.Int64
	gravando    sync.Mutex
}

func novaCapturaDeLogs(ligada bool) *capturaDeLogs { return &capturaDeLogs{ligada: ligada} }

// Linhas de acesso que não vão para a aba Logs: o próprio console lendo, as sondas e a telemetria do navegador.
func acessoIgnorado(rota string) bool {
	return strings.HasPrefix(rota, "GET /operacao") || rota == "GET /livez" || rota == "GET /readyz" ||
		rota == "POST "+rotaWebVitals || rota == "POST "+rotaCsp || rota == "POST "+rotaErrosFront
}

func nivelDoConsole(l slog.Level) string {
	switch {
	case l >= slog.LevelError:
		return "ERROR"
	case l >= slog.LevelWarn:
		return "WARN"
	}
	return "INFO"
}

// RegistrarLog recebe uma linha de log (logs.Copiar): só enfileira, nunca bloqueia nem loga.
func (m *Modulo) RegistrarLog(l logs.Linha) {
	c := m.logs
	if !c.ligada || strings.Contains(l.Logger, "gravarLogs") {
		return
	}
	var mensagem strings.Builder
	mensagem.WriteString(l.Mensagem)
	stack := ""
	for _, a := range l.Atributos {
		valor := a.Value.String()
		if a.Key == "pilha" {
			stack = cortar(valor, maximoStackNaFila)
			continue
		}
		if l.Mensagem == "acesso" && a.Key == "rota" && acessoIgnorado(valor) {
			return
		}
		mensagem.WriteString(" " + a.Key + "=" + valor)
	}
	instante := l.Instante.UTC().Truncate(time.Millisecond)
	if instante.IsZero() {
		instante = m.relogio.Agora().UTC().Truncate(time.Millisecond)
	}
	linha := linhaDeLog{ID: instante.UnixMilli()*1000 + c.sequencia.Add(1)%1000, Instante: instante.UnixMilli(),
		Nivel: nivelDoConsole(l.Nivel), Logger: cortar(l.Logger, 200), Mensagem: mensagem.String(), Stack: stack,
		TraceID: l.RequestID, Modulo: l.Modulo, EmpresaID: l.EmpresaID, UsuarioID: l.UsuarioID}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.fila) >= capacidadeDeLogs {
		c.descartadas++
		return
	}
	c.fila = append(c.fila, linha)
}

func (c *capturaDeLogs) retirar() ([]linhaDeLog, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lote, perdidas := c.fila, c.descartadas
	c.fila, c.descartadas = nil, 0
	return lote, perdidas
}

// cortarLog é o cortar do FilaDeLogs: vazio = "", passou = corta e põe "…".
func cortarLog(texto string, maximo int) string { return cortarComMarca(texto, maximo) }

// gravarLogs grava a fila, mascarada, em lotes.
func (m *Modulo) gravarLogs(ctx context.Context) {
	c := m.logs
	c.gravando.Lock()
	defer c.gravando.Unlock()
	lote, perdidas := c.retirar()
	if perdidas > 0 {
		slog.WarnContext(ctx, "Console de Operação: fila de logs cheia, linha(s) descartada(s)", "quantidade", perdidas)
	}
	for len(lote) > 0 {
		parte := lote[:min(loteDeLogs, len(lote))]
		lote = lote[len(parte):]
		itens := make([]types.TransactWriteItem, 0, len(parte))
		for _, l := range parte {
			l.Mensagem = cortarLog(mascarar(l.Mensagem), maximoMensagemDoLog)
			if l.Stack != "" {
				l.Stack = cortarLog(mascarar(l.Stack), maximoStackDoLog)
			}
			quando := deMs(l.Instante)
			l.PK = dynamo.Global("LOG", chaveDeHora(quando))
			l.SK = chaveDeInstante(quando) + "#" + itoa(int(l.ID%1000))
			if len(l.TraceID) >= 4 {
				l.GSI1PK = dynamo.Global("TRACE", l.TraceID[:4])
				l.GSI1SK = l.TraceID + "#" + l.SK
			}
			l.ExpiraEm = expira(quando, retencaoDeLogs)
			item, err := attributevalue.MarshalMap(l)
			if err != nil {
				continue
			}
			itens = append(itens, types.TransactWriteItem{Put: &types.Put{TableName: aws.String(m.tabela), Item: item}})
		}
		if err := m.gravarEmLotes(ctx, itens); err != nil {
			slog.WarnContext(ctx, "Console de Operação: linha(s) de log descartada(s), falha ao gravar",
				"quantidade", len(parte), "erro", err.Error())
		}
	}
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/logs e GET /operacao/logs/trace/{traceId}

type respostaDeLog struct {
	ID        int64     `json:"id"`
	Instante  *Instante `json:"instante"`
	Nivel     string    `json:"nivel"`
	Logger    *string   `json:"logger"`
	Mensagem  string    `json:"mensagem"`
	Stack     *string   `json:"stack"`
	TraceID   *string   `json:"traceId"`
	Modulo    *string   `json:"modulo"`
	EmpresaID *string   `json:"empresaId"`
	UsuarioID *string   `json:"usuarioId"`
	// Thread: no Go não há nome de thread (sempre null).
	Thread *string `json:"thread"`
}

func (l linhaDeLog) resposta() respostaDeLog {
	return respostaDeLog{ID: l.ID, Instante: instante(deMs(l.Instante)), Nivel: l.Nivel, Logger: nulo(l.Logger),
		Mensagem: l.Mensagem, Stack: nulo(l.Stack), TraceID: nulo(l.TraceID), Modulo: nulo(l.Modulo),
		EmpresaID: nulo(l.EmpresaID), UsuarioID: nulo(l.UsuarioID)}
}

var traceValido = regexp.MustCompile(`^[A-Za-z0-9._-]{4,64}$`)

func validarTrace(informado string) (string, error) {
	id := strings.TrimSpace(informado)
	if !traceValido.MatchString(id) {
		return "", dadosInvalidos("trace ID inválido: use de 4 a 64 caracteres (letras, números, ponto, hífen ou sublinhado)")
	}
	return id, nil
}

var niveis = map[string]int{"INFO": 0, "WARN": 1, "ERROR": 2}

// linhasDoTrace lê as linhas cujo trace ID começa com o prefixo (pelo GSI1).
func (m *Modulo) linhasDoTrace(ctx context.Context, prefixo string) ([]linhaDeLog, error) {
	nome, pk, sk := dynamo.Indice(1)
	itens, err := m.consultar(ctx, &dynamodb.QueryInput{
		IndexName:              aws.String(nome),
		KeyConditionExpression: aws.String(pk + " = :pk AND begins_with(" + sk + ", :prefixo)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.Global("TRACE", prefixo[:4])), ":prefixo": s(prefixo)},
	})
	if err != nil {
		return nil, err
	}
	var linhas []linhaDeLog
	err = attributevalue.UnmarshalListOfMaps(itens, &linhas)
	return linhas, err
}

func (m *Modulo) listarLogs(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	p, err := lerPeriodo(q.Get("periodo"), periodoDeUmaHora)
	if err != nil {
		return err
	}
	nivel := "INFO"
	if v := q.Get("nivel"); !vazio(v) {
		nivel = strings.ToUpper(strings.TrimSpace(v))
		if _, ok := niveis[nivel]; !ok {
			return dadosInvalidos("nível inválido: use INFO, WARN ou ERROR")
		}
	}
	modulo := strings.ToUpper(strings.TrimSpace(q.Get("modulo")))
	empresa := ""
	if v := q.Get("empresaId"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil || len(v) != 36 {
			return requisicaoInvalida("Valor inválido para o parâmetro 'empresaId': " + v)
		}
		empresa = id.String()
	}
	busca := ""
	if v := q.Get("busca"); !vazio(v) {
		busca = strings.ToLower(cortar(strings.TrimSpace(v), maximoDaBusca))
	}
	trace := ""
	if v := q.Get("traceId"); !vazio(v) {
		if trace, err = validarTrace(v); err != nil {
			return err
		}
	}
	pag, err := lerPaginacao(q, "instante,desc", "instante")
	if err != nil {
		return err
	}
	ctx := r.Context()
	agora := m.relogio.Agora()
	desde := agora.Add(-p.duracao)
	var todas []linhaDeLog
	if trace != "" {
		if todas, err = m.linhasDoTrace(ctx, trace); err != nil {
			return err
		}
	} else {
		for _, hora := range horasUTC(desde, agora.Add(time.Millisecond)) {
			itens, err := m.particao(ctx, dynamo.Global("LOG", hora), "", "")
			if err != nil {
				return err
			}
			var linhas []linhaDeLog
			if err := attributevalue.UnmarshalListOfMaps(itens, &linhas); err != nil {
				return err
			}
			todas = append(todas, linhas...)
		}
	}
	minimo := niveis[nivel]
	var filtradas []linhaDeLog
	for _, l := range todas {
		if l.Instante < ms(desde) || niveis[l.Nivel] < minimo || (modulo != "" && l.Modulo != modulo) ||
			(empresa != "" && l.EmpresaID != empresa) {
			continue
		}
		if busca != "" && !strings.Contains(strings.ToLower(l.Mensagem), busca) &&
			!strings.Contains(strings.ToLower(l.Logger), busca) {
			continue
		}
		filtradas = append(filtradas, l)
	}
	return web.JSON(w, http.StatusOK, paginar(filtradas, pag, func(a, b linhaDeLog, _ string) int {
		return compararInt(a.Instante, b.Instante)
	}, func(a, b linhaDeLog) int { return compararInt(b.ID, a.ID) }, linhaDeLog.resposta))
}

type respostaDoTrace struct {
	Informado string          `json:"informado"`
	TraceIDs  []string        `json:"traceIds"`
	Linhas    []respostaDeLog `json:"linhas"`
	Truncado  bool            `json:"truncado"`
}

func (m *Modulo) buscarTrace(w http.ResponseWriter, r *http.Request) error {
	prefixo, err := validarTrace(r.PathValue("traceId"))
	if err != nil {
		return err
	}
	linhas, err := m.linhasDoTrace(r.Context(), prefixo)
	if err != nil {
		return err
	}
	sort.Slice(linhas, func(i, j int) bool {
		if linhas[i].Instante != linhas[j].Instante {
			return linhas[i].Instante < linhas[j].Instante
		}
		return linhas[i].ID < linhas[j].ID
	})
	truncado := len(linhas) > limiteDoTrace
	if truncado {
		linhas = linhas[:limiteDoTrace]
	}
	resposta := respostaDoTrace{Informado: prefixo, TraceIDs: []string{}, Linhas: make([]respostaDeLog, 0, len(linhas)),
		Truncado: truncado}
	vistos := map[string]bool{}
	for _, l := range linhas {
		if l.TraceID != "" && !vistos[l.TraceID] {
			vistos[l.TraceID] = true
			resposta.TraceIDs = append(resposta.TraceIDs, l.TraceID)
		}
		resposta.Linhas = append(resposta.Linhas, l.resposta())
	}
	sort.Strings(resposta.TraceIDs)
	return web.JSON(w, http.StatusOK, resposta)
}
