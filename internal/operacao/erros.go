package operacao

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Erros agrupados (ErroCapturado, CapturaDeErros, GravarErrosUseCase e GrupoDeErro do Java): cada erro inesperado
// (500 do backend) e cada erro do navegador (POST /erros-front, relatório da CSP) entra numa fila em memória; a
// gravação junta as ocorrências por fingerprint e soma no grupo (um item por grupo), com as empresas afetadas e a
// contagem por empresa e dia.

const (
	origemBackend = "BACKEND"
	origemFront   = "FRONT"

	statusAberto    = "ABERTO"
	statusResolvido = "RESOLVIDO"
	statusIgnorado  = "IGNORADO"
)

// Limites do ErroCapturado e do GrupoDeErro.
const (
	maximoMensagemCapturada = 1000
	maximoStackCapturada    = 4096
	maximoTipoDoGrupo       = 200
	maximoMensagemDoGrupo   = 1100
	maximoStackDoGrupo      = 4200
	maximoRotaDoGrupo       = 500
	maximoCurto             = 64
	maximoDeVersoes         = 10
	retencaoDeErros         = 90
	maximoDeEmpresasNoErro  = 50
	maximoDaBusca           = 200
)

// Grupo de excedente do navegador (ResumoDeOcorrencias do Java).
const (
	fingerprintDoExcedente = "front-excedente"
	tipoDoExcedente        = "(excedente)"
	mensagemDoExcedente    = "Erros novos do navegador acima do teto de grupos novos por hora " +
		"(modul.operacao.novos-erros-do-front-por-hora): contados aqui, sem amostra. Muitos tipos distintos de " +
		"uma vez costumam ser um cliente mandando lixo para o POST /erros-front."
)

// erroCapturado é uma ocorrência, já mascarada e cortada.
type erroCapturado struct {
	origem, tipo, mensagem, stack, fingerprint, requestID, modulo, empresaID, versao, rota string
	instante                                                                               time.Time
}

// impressao é o fingerprint: os 16 primeiros hexadecimais do SHA-256.
func impressao(base string) string {
	soma := sha256.Sum256([]byte(base))
	return hex.EncodeToString(soma[:8])
}

var finalDeFrame = regexp.MustCompile(`:\d+(:\d+)?\)?$`)

// primeiraLinhaDeFrame é a primeira linha da stack com cara de frame ("at ..." ou "...@..."), sem linha e coluna;
// sem stack, a mensagem.
func primeiraLinhaDeFrame(stack, mensagem string) string {
	for _, linha := range strings.Split(stack, "\n") {
		limpa := strings.TrimSpace(linha)
		if strings.HasPrefix(limpa, "at ") || strings.Contains(limpa, "@") {
			return finalDeFrame.ReplaceAllString(limpa, "")
		}
	}
	if mensagem == "" {
		return "?"
	}
	return cortarComMarca(mensagem, 100)
}

// doFront monta a ocorrência de um erro do navegador (ErroCapturado.doFront do Java).
func doFront(tipo, mensagem, stack, url, rota, versao, requestID, empresa string, agora time.Time) erroCapturado {
	stackMascarada := cortarComMarca(mascarar(stack), maximoStackCapturada)
	_ = url // a URL completa não vai para o grupo (no Java, só para o log)
	return erroCapturado{origem: origemFront, instante: agora, tipo: tipo,
		mensagem: cortarComMarca(mascarar(mensagem), maximoMensagemCapturada), stack: stackMascarada,
		fingerprint: impressao(tipo + "@" + primeiraLinhaDeFrame(stackMascarada, mensagem)), requestID: requestID,
		empresaID: empresa, versao: versao, rota: mascararCaminho(mascarar(semQueryString(rota)))}
}

// prefixoDoModuloGo é o começo do nome das funções deste backend na pilha.
const prefixoDoModuloGo = "github.com/odanielbarbosa/modul-api/internal/"

// primeiroFrameNosso é a primeira função deste backend na pilha de um pânico (fora do web e do runtime).
func primeiroFrameNosso(pilha string) string {
	for _, linha := range strings.Split(pilha, "\n") {
		if !strings.HasPrefix(linha, prefixoDoModuloGo) || strings.HasPrefix(linha, prefixoDoModuloGo+"comum/web.") {
			continue
		}
		funcao := strings.TrimPrefix(linha, prefixoDoModuloGo)
		if i := strings.LastIndex(funcao, "("); i > 0 {
			funcao = funcao[:i]
		}
		return funcao
	}
	return "?"
}

// doBackend monta a ocorrência de um erro inesperado: o fingerprint é tipo@função de quem entrou em pânico, ou
// tipo@rota para o erro devolvido (a pilha do Responder não diz quem errou).
func doBackend(med web.Medida, versao string, agora time.Time) erroCapturado {
	e := med.Erro
	onde := med.Rota
	if e.Tipo == "panic" {
		onde = primeiroFrameNosso(e.Pilha)
	}
	return erroCapturado{origem: origemBackend, instante: agora, tipo: e.Tipo,
		mensagem: cortarComMarca(mascarar(e.Mensagem), maximoMensagemCapturada),
		stack:    cortarComMarca(e.Pilha, maximoStackCapturada), fingerprint: impressao(e.Tipo + "@" + onde),
		requestID: med.RequestID, modulo: catalogo.ModuloDoCaminho(med.Caminho), empresaID: med.EmpresaID,
		versao: versao, rota: rotaSemMetodo(med.Rota)}
}

func rotaSemMetodo(padrao string) string {
	if _, caminho, ok := strings.Cut(padrao, " "); ok {
		return caminho
	}
	return padrao
}

// capturaDeErros é a fila em memória e o teto de grupos novos do navegador por hora.
type capturaDeErros struct {
	mu          sync.Mutex
	fila        []erroCapturado
	descartados int64
	horaDoTeto  time.Time
	novosNaHora int
	gravando    sync.Mutex
}

func novaCapturaDeErros() *capturaDeErros { return &capturaDeErros{} }

func (c *capturaDeErros) registrar(e erroCapturado) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.fila) >= capacidadeDeErros {
		c.descartados++
		return
	}
	c.fila = append(c.fila, e)
}

func (c *capturaDeErros) retirar() ([]erroCapturado, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lote, perdidos := c.fila, c.descartados
	c.fila, c.descartados = nil, 0
	return lote, perdidos
}

// resumo é o ResumoDeOcorrencias do Java: as ocorrências de um fingerprint num lote.
type resumo struct {
	amostra             erroCapturado
	quantidade          int64
	primeiraVez, ultima time.Time
	versoes             []string
	empresas            []string
}

func (r resumo) doFront() bool { return r.amostra.origem == origemFront }

func (r resumo) semAsEmpresas(fora map[string]bool) resumo {
	var restantes []string
	for _, e := range r.empresas {
		if !fora[e] {
			restantes = append(restantes, e)
		}
	}
	r.empresas = restantes
	return r
}

func agrupar(lote []erroCapturado) []resumo {
	ordenado := append([]erroCapturado(nil), lote...)
	sort.SliceStable(ordenado, func(i, j int) bool { return ordenado[i].instante.Before(ordenado[j].instante) })
	porFingerprint := map[string][]erroCapturado{}
	for _, o := range ordenado {
		porFingerprint[o.fingerprint] = append(porFingerprint[o.fingerprint], o)
	}
	resumos := make([]resumo, 0, len(porFingerprint))
	for _, ocorrencias := range porFingerprint {
		var versoes, empresas []string
		vistas := map[string]bool{}
		for _, o := range ocorrencias {
			if !vazio(o.versao) {
				versoes = moverParaOFim(versoes, o.versao)
			}
			if o.empresaID != "" && !vistas[o.empresaID] {
				vistas[o.empresaID] = true
				empresas = append(empresas, o.empresaID)
			}
		}
		ultima := ocorrencias[len(ocorrencias)-1]
		resumos = append(resumos, resumo{amostra: ultima, quantidade: int64(len(ocorrencias)),
			primeiraVez: ocorrencias[0].instante, ultima: ultima.instante, versoes: versoes, empresas: empresas})
	}
	sort.Slice(resumos, func(i, j int) bool { return resumos[i].amostra.fingerprint < resumos[j].amostra.fingerprint })
	return resumos
}

func moverParaOFim(lista []string, v string) []string {
	saida := make([]string, 0, len(lista)+1)
	for _, x := range lista {
		if x != v {
			saida = append(saida, x)
		}
	}
	return append(saida, v)
}

func excedenteDoFront(resumos []resumo) resumo {
	var r resumo
	vistas := map[string]bool{}
	for _, x := range resumos {
		r.quantidade += x.quantidade
		if r.primeiraVez.IsZero() || x.primeiraVez.Before(r.primeiraVez) {
			r.primeiraVez = x.primeiraVez
		}
		if x.ultima.After(r.ultima) {
			r.ultima = x.ultima
		}
		for _, e := range x.empresas {
			if !vistas[e] {
				vistas[e] = true
				r.empresas = append(r.empresas, e)
			}
		}
	}
	r.amostra = erroCapturado{fingerprint: fingerprintDoExcedente, origem: origemFront, tipo: tipoDoExcedente,
		mensagem: mensagemDoExcedente, instante: r.ultima}
	return r
}

// grupoDeErro é o item do grupo.
type grupoDeErro struct {
	PK                string   `dynamodbav:"PK"`
	SK                string   `dynamodbav:"SK"`
	GSI1PK            string   `dynamodbav:"GSI1PK"`
	GSI1SK            string   `dynamodbav:"GSI1SK"`
	ID                string   `dynamodbav:"id"`
	Fingerprint       string   `dynamodbav:"fingerprint"`
	Origem            string   `dynamodbav:"origem"`
	Tipo              string   `dynamodbav:"tipo"`
	Mensagem          string   `dynamodbav:"mensagem,omitempty"`
	Stack             string   `dynamodbav:"stack,omitempty"`
	UltimoRequestID   string   `dynamodbav:"ultimoRequestId,omitempty"`
	Rota              string   `dynamodbav:"rota,omitempty"`
	Modulo            string   `dynamodbav:"modulo,omitempty"`
	Ocorrencias       int64    `dynamodbav:"ocorrencias"`
	PrimeiraVez       int64    `dynamodbav:"primeiraVez"`
	UltimaVez         int64    `dynamodbav:"ultimaVez"`
	Versoes           []string `dynamodbav:"versoes,omitempty"`
	Status            string   `dynamodbav:"status"`
	ResolvidoNaVersao string   `dynamodbav:"resolvidoNaVersao,omitempty"`
	ResolvidoEm       int64    `dynamodbav:"resolvidoEm,omitempty"`
	NovoDesde         int64    `dynamodbav:"novoDesde,omitempty"`
	AlertadoEm        int64    `dynamodbav:"alertadoEm,omitempty"`
	EmpresasAfetadas  int64    `dynamodbav:"empresasAfetadas"`
	Versao            int64    `dynamodbav:"versao"`
	ExpiraEm          int64    `dynamodbav:"expiraEm"`
}

func pkDoErro(id string) string         { return dynamo.Global("ERRO", id) }
func pkDoFingerprint(fp string) string  { return dynamo.Global("ERROFP", fp) }
func skDaAfetada(empresa string) string { return "AFETADA#" + empresa }
func skDoEspelho(grupo string) string   { return "ERROAFETADO#" + grupo }

func novoGrupo(id string, r resumo) *grupoDeErro {
	g := &grupoDeErro{PK: pkDoErro(id), SK: "ERRO", GSI1PK: dynamo.Global("ERROS"), GSI1SK: id, ID: id,
		Fingerprint: r.amostra.fingerprint, Origem: r.amostra.origem, PrimeiraVez: ms(r.primeiraVez),
		UltimaVez: ms(r.ultima), Status: statusAberto, NovoDesde: ms(r.primeiraVez)}
	g.registrar(r)
	return g
}

// registrar soma o resumo (GrupoDeErro.registrar): a amostra mais nova vira a do grupo; devolve se reabriu.
func (g *grupoDeErro) registrar(r resumo) bool {
	primeiroLote := g.Ocorrencias == 0
	g.Ocorrencias += r.quantidade
	if ms(r.primeiraVez) < g.PrimeiraVez {
		g.PrimeiraVez = ms(r.primeiraVez)
	}
	if primeiroLote || ms(r.ultima) >= g.UltimaVez {
		g.UltimaVez = ms(r.ultima)
		a := r.amostra
		tipo := a.tipo
		if tipo == "" {
			tipo = "?"
		}
		g.Tipo = limitarComMarca(tipo, maximoTipoDoGrupo)
		g.Mensagem = limitarComMarca(a.mensagem, maximoMensagemDoGrupo)
		g.Stack = limitarComMarca(a.stack, maximoStackDoGrupo)
		g.UltimoRequestID = limitarComMarca(a.requestID, maximoCurto)
		g.Rota = limitarComMarca(a.rota, maximoRotaDoGrupo)
		g.Modulo = limitarComMarca(a.modulo, maximoCurto)
	}
	for _, v := range r.versoes {
		g.Versoes = moverParaOFim(g.Versoes, limitarComMarca(v, maximoCurto))
	}
	if len(g.Versoes) > maximoDeVersoes {
		g.Versoes = g.Versoes[len(g.Versoes)-maximoDeVersoes:]
	}
	if g.Status == statusResolvido && g.voltouEmOutraVersao(r) {
		g.Status, g.ResolvidoNaVersao, g.ResolvidoEm, g.NovoDesde = statusAberto, "", 0, ms(r.ultima)
		return true
	}
	return false
}

func (g *grupoDeErro) voltouEmOutraVersao(r resumo) bool {
	if g.ResolvidoNaVersao == "" {
		return true
	}
	for _, v := range r.versoes {
		if v != g.ResolvidoNaVersao {
			return true
		}
	}
	return false
}

// alterarStatus resolve (com a versão: a do backend no ar ou, no erro do navegador, a última vista), ignora ou reabre.
func (g *grupoDeErro) alterarStatus(novo, versaoDoBackend string, agora time.Time) {
	switch novo {
	case statusResolvido:
		versao := versaoDoBackend
		if g.Origem == origemFront {
			versao = ""
			if len(g.Versoes) > 0 {
				versao = g.Versoes[len(g.Versoes)-1]
			}
		}
		g.Status, g.ResolvidoNaVersao, g.ResolvidoEm = statusResolvido, versao, ms(agora)
	case statusIgnorado:
		g.Status, g.ResolvidoNaVersao, g.ResolvidoEm = statusIgnorado, "", 0
	default:
		g.Status, g.ResolvidoNaVersao, g.ResolvidoEm = statusAberto, "", 0
	}
}

func (g *grupoDeErro) ultimaVersao() string {
	if len(g.Versoes) == 0 {
		return ""
	}
	return g.Versoes[len(g.Versoes)-1]
}

// buscarGrupo lê o grupo pelo id (falso = não existe ou venceu).
func (m *Modulo) buscarGrupo(ctx context.Context, id string) (*grupoDeErro, bool, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(m.tabela),
		Key: chave(pkDoErro(id), "ERRO"), ConsistentRead: aws.Bool(true)})
	if err != nil || out.Item == nil {
		return nil, false, err
	}
	var g grupoDeErro
	if err := attributevalue.UnmarshalMap(out.Item, &g); err != nil {
		return nil, false, err
	}
	if g.ExpiraEm > 0 && g.ExpiraEm <= m.relogio.Agora().Unix() {
		return nil, false, nil
	}
	return &g, true, nil
}

// buscarPorFingerprint acha o grupo do fingerprint.
func (m *Modulo) buscarPorFingerprint(ctx context.Context, fp string) (*grupoDeErro, bool, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(m.tabela),
		Key: chave(pkDoFingerprint(fp), "ERROFP"), ConsistentRead: aws.Bool(true)})
	if err != nil || out.Item == nil {
		return nil, false, err
	}
	return m.buscarGrupo(ctx, texto(out.Item, "id"))
}

// inserirGrupo cria o grupo e o índice do fingerprint juntos; falso = o fingerprint já tem grupo.
func (m *Modulo) inserirGrupo(ctx context.Context, g *grupoDeErro) (bool, error) {
	g.ExpiraEm = expira(deMs(g.UltimaVez), retencaoDeErros)
	item, err := attributevalue.MarshalMap(g)
	if err != nil {
		return false, err
	}
	indice := chave(pkDoFingerprint(g.Fingerprint), "ERROFP")
	indice["id"] = s(g.ID)
	indice[dynamo.ExpiraEm] = n(g.ExpiraEm)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Put: &types.Put{TableName: aws.String(m.tabela), Item: item,
			ConditionExpression: aws.String("attribute_not_exists(PK)")}},
		{Put: &types.Put{TableName: aws.String(m.tabela), Item: indice,
			ConditionExpression:       aws.String("attribute_not_exists(PK) OR expiraEm <= :agora"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":agora": n(m.relogio.Agora().Unix())}}},
	}})
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

var errVersaoDoGrupo = errors.New("grupo de erro alterado por outra gravação")

// atualizarGrupo grava os campos do grupo se a versão não mudou (o contador de empresas fica de fora).
func (m *Modulo) atualizarGrupo(ctx context.Context, g *grupoDeErro) error {
	g.ExpiraEm = expira(deMs(g.UltimaVez), retencaoDeErros)
	valores := map[string]types.AttributeValue{
		":tipo": s(g.Tipo), ":ocorrencias": n(g.Ocorrencias), ":primeira": n(g.PrimeiraVez),
		":ultima": n(g.UltimaVez), ":status": s(g.Status), ":versao": n(g.Versao), ":nova": n(g.Versao + 1),
		":expira": n(g.ExpiraEm),
	}
	definir := []string{"tipo = :tipo", "ocorrencias = :ocorrencias", "primeiraVez = :primeira",
		"ultimaVez = :ultima", "#status = :status", "versao = :nova", "expiraEm = :expira"}
	var remover []string
	opcional := func(nome string, v types.AttributeValue, presente bool) {
		if presente {
			definir = append(definir, nome+" = :"+nome)
			valores[":"+nome] = v
		} else {
			remover = append(remover, nome)
		}
	}
	opcional("mensagem", s(g.Mensagem), g.Mensagem != "")
	opcional("stack", s(g.Stack), g.Stack != "")
	opcional("ultimoRequestId", s(g.UltimoRequestID), g.UltimoRequestID != "")
	opcional("rota", s(g.Rota), g.Rota != "")
	opcional("modulo", s(g.Modulo), g.Modulo != "")
	opcional("resolvidoNaVersao", s(g.ResolvidoNaVersao), g.ResolvidoNaVersao != "")
	opcional("resolvidoEm", n(g.ResolvidoEm), g.ResolvidoEm != 0)
	opcional("novoDesde", n(g.NovoDesde), g.NovoDesde != 0)
	opcional("alertadoEm", n(g.AlertadoEm), g.AlertadoEm != 0)
	if len(g.Versoes) > 0 {
		lista, _ := attributevalue.Marshal(g.Versoes)
		opcional("versoes", lista, true)
	} else {
		opcional("versoes", nil, false)
	}
	expressao := "SET " + strings.Join(definir, ", ")
	if len(remover) > 0 {
		expressao += " REMOVE " + strings.Join(remover, ", ")
	}
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: chave(pkDoErro(g.ID), "ERRO"),
		UpdateExpression:          aws.String(expressao),
		ConditionExpression:       aws.String("versao = :versao"),
		ExpressionAttributeNames:  map[string]string{"#status": "status"},
		ExpressionAttributeValues: valores,
	})
	if dynamo.CondicaoFalhou(err) {
		return errVersaoDoGrupo
	}
	if err == nil {
		g.Versao++
	}
	return err
}

// adicionarEmpresas liga as empresas ao grupo (uma vez cada), com o espelho na partição da empresa e o contador.
func (m *Modulo) adicionarEmpresas(ctx context.Context, g *grupoDeErro, empresas []string) error {
	for _, e := range empresas {
		id, err := uuid.Parse(e)
		if err != nil {
			continue
		}
		empresa := tenant.DaRotina(id)
		afetada := chave(pkDoErro(g.ID), skDaAfetada(e))
		afetada["empresaId"] = s(e)
		afetada[dynamo.ExpiraEm] = n(g.ExpiraEm)
		espelho := chave(dynamo.DaEmpresa(empresa), skDoEspelho(g.ID))
		espelho["grupo"] = s(g.ID)
		espelho[dynamo.ExpiraEm] = n(g.ExpiraEm)
		_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
			{Put: &types.Put{TableName: aws.String(m.tabela), Item: afetada,
				ConditionExpression: aws.String("attribute_not_exists(PK)")}},
			{Put: &types.Put{TableName: aws.String(m.tabela), Item: espelho}},
			{Update: &types.Update{TableName: aws.String(m.tabela), Key: chave(pkDoErro(g.ID), "ERRO"),
				UpdateExpression:          aws.String("ADD empresasAfetadas :um"),
				ConditionExpression:       aws.String("attribute_exists(PK)"),
				ExpressionAttributeValues: map[string]types.AttributeValue{":um": n(1)}}},
		}})
		if err != nil && !dynamo.CondicaoFalhou(err) {
			return err
		}
	}
	return nil
}

// gravarErros grava a fila de erros (CapturaDeErros.gravar + GravarErrosUseCase do Java).
func (m *Modulo) gravarErros(ctx context.Context) {
	c := m.erros
	c.gravando.Lock()
	defer c.gravando.Unlock()
	lote, perdidos := c.retirar()
	if perdidos > 0 {
		slog.WarnContext(ctx, "Console de Operação: fila de erros cheia, erro(s) descartado(s)", "quantidade", perdidos)
	}
	if len(lote) == 0 {
		return
	}
	hora := m.relogio.Agora().UTC().Truncate(time.Hour)
	if hora.After(c.horaDoTeto) {
		c.horaDoTeto, c.novosNaHora = hora, 0
	}
	permitidos := max(0, novosErrosDoFrontPorHora-c.novosNaHora)
	fora := m.excluidas.recentes()
	novos := 0
	var excedentes []resumo
	for _, r := range agrupar(lote) {
		_, existe, err := m.buscarPorFingerprint(ctx, r.amostra.fingerprint)
		if err != nil {
			slog.WarnContext(ctx, "Console de Operação: erro(s) capturado(s) descartado(s), falha ao gravar",
				"quantidade", r.quantidade, "erro", err.Error())
			continue
		}
		if !existe && r.doFront() && novos >= permitidos {
			excedentes = append(excedentes, r)
			continue
		}
		criado, err := m.somarResumo(ctx, r.semAsEmpresas(fora))
		if err != nil {
			slog.WarnContext(ctx, "Console de Operação: erro(s) capturado(s) descartado(s), falha ao gravar",
				"quantidade", r.quantidade, "erro", err.Error())
			continue
		}
		if criado && r.doFront() {
			novos++
		}
	}
	c.novosNaHora += novos
	if len(excedentes) > 0 {
		excedente := excedenteDoFront(excedentes).semAsEmpresas(fora)
		if _, err := m.somarResumo(ctx, excedente); err != nil {
			slog.WarnContext(ctx, "Console de Operação: excedente de erros do navegador descartado", "erro", err.Error())
		}
		slog.WarnContext(ctx, "Console de Operação: teto de erro(s) novo(s) do navegador por hora atingido, "+
			"ocorrência(s) somada(s) no grupo de excedente", "teto", novosErrosDoFrontPorHora,
			"quantidade", excedente.quantidade)
	}
	if err := m.somarPorEmpresaEDia(ctx, lote, fora); err != nil {
		slog.WarnContext(ctx, "Console de Operação: contagem de erros por empresa descartada", "erro", err.Error())
	}
}

// somarResumo soma o resumo no grupo do fingerprint (cria se não existe); devolve se criou.
func (m *Modulo) somarResumo(ctx context.Context, r resumo) (bool, error) {
	for tentativa := 0; ; tentativa++ {
		g, existe, err := m.buscarPorFingerprint(ctx, r.amostra.fingerprint)
		if err != nil {
			return false, err
		}
		criado := false
		if !existe {
			g = novoGrupo(uuid.NewString(), r)
			if criado, err = m.inserirGrupo(ctx, g); err != nil {
				return false, err
			}
			if !criado {
				continue // outro gravou o mesmo fingerprint agora: soma no dele
			}
		} else {
			g.registrar(r)
			if err = m.atualizarGrupo(ctx, g); errors.Is(err, errVersaoDoGrupo) && tentativa < 3 {
				continue
			} else if err != nil {
				return false, err
			}
		}
		return criado, m.adicionarEmpresas(ctx, g, r.empresas)
	}
}

// somarPorEmpresaEDia soma as ocorrências por empresa, dia (São Paulo) e módulo (o da requisição ou o do prefixo da
// rota).
func (m *Modulo) somarPorEmpresaEDia(ctx context.Context, lote []erroCapturado, fora map[string]bool) error {
	type chaveDoDia struct{ empresa, dia, modulo string }
	contagens := map[chaveDoDia]int64{}
	for _, o := range lote {
		if o.empresaID == "" || fora[o.empresaID] {
			continue
		}
		modulo := o.modulo
		if vazio(modulo) {
			modulo = catalogo.ModuloDoCaminho(o.rota)
		}
		contagens[chaveDoDia{o.empresaID, o.instante.In(fuso).Format(formatoDeDia), modulo}]++
	}
	for k, q := range contagens {
		id, err := uuid.Parse(k.empresa)
		if err != nil {
			continue
		}
		dia, _ := time.ParseInLocation(formatoDeDia, k.dia, fuso)
		if _, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
			TableName:        aws.String(m.tabela),
			Key:              chave(dynamo.DaEmpresa(tenant.DaRotina(id)), "ERRODIA#"+k.dia+"#"+k.modulo),
			UpdateExpression: aws.String("ADD quantidade :q SET dia = :dia, modulo = :modulo, expiraEm = :expira"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":q": n(q), ":dia": s(k.dia),
				":modulo": s(k.modulo), ":expira": n(expira(dia, retencaoDeErros+1))},
		}); err != nil {
			return err
		}
	}
	return nil
}

// grupos lê todos os grupos (GSI1 ERROS: a lista é pequena, os filtros são em memória).
func (m *Modulo) grupos(ctx context.Context) ([]grupoDeErro, error) {
	itens, err := m.indice(ctx, dynamo.Global("ERROS"))
	if err != nil {
		return nil, err
	}
	var lista []grupoDeErro
	err = attributevalue.UnmarshalListOfMaps(itens, &lista)
	return lista, err
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/erros, GET /operacao/erros/{id}, PUT /operacao/erros/{id}/status

type respostaDoErro struct {
	ID               string    `json:"id"`
	Origem           string    `json:"origem"`
	Tipo             string    `json:"tipo"`
	Mensagem         *string   `json:"mensagem"`
	Rota             *string   `json:"rota"`
	Modulo           *string   `json:"modulo"`
	Ocorrencias      int64     `json:"ocorrencias"`
	EmpresasAfetadas int64     `json:"empresasAfetadas"`
	PrimeiraVez      *Instante `json:"primeiraVez"`
	UltimaVez        *Instante `json:"ultimaVez"`
	Status           string    `json:"status"`
	UltimaVersao     *string   `json:"ultimaVersao"`
}

func nulo(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func (g grupoDeErro) resposta() respostaDoErro {
	return respostaDoErro{ID: g.ID, Origem: g.Origem, Tipo: g.Tipo, Mensagem: nulo(g.Mensagem), Rota: nulo(g.Rota),
		Modulo: nulo(g.Modulo), Ocorrencias: g.Ocorrencias, EmpresasAfetadas: g.EmpresasAfetadas,
		PrimeiraVez: instante(deMs(g.PrimeiraVez)), UltimaVez: instante(deMs(g.UltimaVez)), Status: g.Status,
		UltimaVersao: nulo(g.ultimaVersao())}
}

func (m *Modulo) listarErros(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	status, origem, busca := "", "", ""
	if v := q.Get("status"); !vazio(v) {
		status = strings.ToUpper(strings.TrimSpace(v))
		if status != statusAberto && status != statusResolvido && status != statusIgnorado {
			return dadosInvalidos("status inválido: use ABERTO, RESOLVIDO ou IGNORADO")
		}
	}
	if v := q.Get("origem"); !vazio(v) {
		origem = strings.ToUpper(strings.TrimSpace(v))
		if origem != origemBackend && origem != origemFront {
			return dadosInvalidos("origem inválida: use BACKEND ou FRONT")
		}
	}
	if v := q.Get("busca"); !vazio(v) {
		busca = cortar(strings.TrimSpace(v), maximoDaBusca)
	}
	p, err := lerPaginacao(q, "ultimaVez,desc", "ultimaVez", "primeiraVez", "ocorrencias", "empresasAfetadas")
	if err != nil {
		return err
	}
	todos, err := m.grupos(r.Context())
	if err != nil {
		return err
	}
	trecho := strings.ToLower(busca)
	var filtrados []grupoDeErro
	for _, g := range todos {
		if (status != "" && g.Status != status) || (origem != "" && g.Origem != origem) {
			continue
		}
		if busca != "" && !strings.Contains(strings.ToLower(g.Tipo), trecho) &&
			!strings.Contains(strings.ToLower(g.Mensagem), trecho) && !strings.Contains(strings.ToLower(g.Rota), trecho) &&
			g.Fingerprint != busca {
			continue
		}
		filtrados = append(filtrados, g)
	}
	return web.JSON(w, http.StatusOK, paginar(filtrados, p, func(a, b grupoDeErro, campo string) int {
		switch campo {
		case "primeiraVez":
			return compararInt(a.PrimeiraVez, b.PrimeiraVez)
		case "ocorrencias":
			return compararInt(a.Ocorrencias, b.Ocorrencias)
		case "empresasAfetadas":
			return compararInt(a.EmpresasAfetadas, b.EmpresasAfetadas)
		}
		return compararInt(a.UltimaVez, b.UltimaVez)
	}, func(a, b grupoDeErro) int { return strings.Compare(a.ID, b.ID) }, grupoDeErro.resposta))
}

type respostaDoDetalhe struct {
	ID                string           `json:"id"`
	Fingerprint       string           `json:"fingerprint"`
	Origem            string           `json:"origem"`
	Tipo              string           `json:"tipo"`
	Mensagem          *string          `json:"mensagem"`
	Stack             *string          `json:"stack"`
	UltimoRequestID   *string          `json:"ultimoRequestId"`
	Rota              *string          `json:"rota"`
	Modulo            *string          `json:"modulo"`
	Ocorrencias       int64            `json:"ocorrencias"`
	PrimeiraVez       *Instante        `json:"primeiraVez"`
	UltimaVez         *Instante        `json:"ultimaVez"`
	Versoes           []string         `json:"versoes"`
	Status            string           `json:"status"`
	ResolvidoNaVersao *string          `json:"resolvidoNaVersao"`
	ResolvidoEm       *Instante        `json:"resolvidoEm"`
	NovoDesde         *Instante        `json:"novoDesde"`
	EmpresasAfetadas  int64            `json:"empresasAfetadas"`
	Empresas          []empresaAfetada `json:"empresas"`
	// StackOriginal: o Java desminificava com os source maps do front; aqui não há source maps (sempre null).
	StackOriginal *string `json:"stackOriginal"`
}

type empresaAfetada struct {
	ID          string  `json:"id"`
	RazaoSocial *string `json:"razaoSocial"`
}

func (m *Modulo) detalhe(ctx context.Context, id string) (respostaDoDetalhe, error) {
	g, existe, err := m.buscarGrupo(ctx, id)
	if err != nil {
		return respostaDoDetalhe{}, err
	}
	if !existe {
		return respostaDoDetalhe{}, naoEncontrado("ERRO_NAO_ENCONTRADO", "Grupo de erro não encontrado: "+id)
	}
	itens, err := m.particao(ctx, pkDoErro(id), "AFETADA#", "AFETADA#~")
	if err != nil {
		return respostaDoDetalhe{}, err
	}
	ids := make([]string, 0, len(itens))
	for _, item := range itens {
		ids = append(ids, texto(item, "empresaId"))
	}
	sort.Strings(ids)
	total := int64(len(ids))
	if len(ids) > maximoDeEmpresasNoErro {
		ids = ids[:maximoDeEmpresasNoErro]
	}
	nomes := map[string]string{}
	if len(ids) > 0 {
		empresas, err := m.plataforma.Empresas(ctx)
		if err != nil {
			return respostaDoDetalhe{}, err
		}
		for _, e := range empresas {
			nomes[e.ID] = e.RazaoSocial
		}
	}
	afetadas := make([]empresaAfetada, 0, len(ids))
	for _, e := range ids {
		afetadas = append(afetadas, empresaAfetada{ID: e, RazaoSocial: nulo(nomes[e])})
	}
	versoes := g.Versoes
	if versoes == nil {
		versoes = []string{}
	}
	return respostaDoDetalhe{ID: g.ID, Fingerprint: g.Fingerprint, Origem: g.Origem, Tipo: g.Tipo,
		Mensagem: nulo(g.Mensagem), Stack: nulo(g.Stack), UltimoRequestID: nulo(g.UltimoRequestID), Rota: nulo(g.Rota),
		Modulo: nulo(g.Modulo), Ocorrencias: g.Ocorrencias, PrimeiraVez: instante(deMs(g.PrimeiraVez)),
		UltimaVez: instante(deMs(g.UltimaVez)), Versoes: versoes, Status: g.Status,
		ResolvidoNaVersao: nulo(g.ResolvidoNaVersao), ResolvidoEm: instante(deMs(g.ResolvidoEm)),
		NovoDesde: instante(deMs(g.NovoDesde)), EmpresasAfetadas: total, Empresas: afetadas}, nil
}

func (m *Modulo) buscarErro(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	d, err := m.detalhe(r.Context(), id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, d)
}

type pedidoDeStatus struct {
	Status string `json:"status" validate:"naovazio" msg:"naovazio:status é obrigatório (ABERTO, RESOLVIDO ou IGNORADO)"`
}

func (m *Modulo) alterarStatusDoErro(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var pedido pedidoDeStatus
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	novo := strings.ToUpper(strings.TrimSpace(pedido.Status))
	if novo != statusAberto && novo != statusResolvido && novo != statusIgnorado {
		return dadosInvalidos("status inválido: use ABERTO, RESOLVIDO ou IGNORADO")
	}
	ctx := r.Context()
	for tentativa := 0; ; tentativa++ {
		g, existe, err := m.buscarGrupo(ctx, id)
		if err != nil {
			return err
		}
		if !existe {
			return naoEncontrado("ERRO_NAO_ENCONTRADO", "Grupo de erro não encontrado: "+id)
		}
		g.alterarStatus(novo, m.cfg.Versao, m.relogio.Agora())
		err = m.atualizarGrupo(ctx, g)
		if errors.Is(err, errVersaoDoGrupo) && tentativa < 3 {
			continue
		}
		if err != nil {
			return err
		}
		break
	}
	d, err := m.detalhe(ctx, id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, d)
}

// ---------------------------------------------------------------------------------------------------------------
// POST /erros-front (ErrosFrontController + LimiteDeCorpoErrosFrontFilter do Java)

const maximoDoCorpoDoNavegador = 10_240

var idDaRequisicao = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

type pedidoDeErroDoFront struct {
	Mensagem  string `json:"mensagem" validate:"naovazio,max=1000" msg:"naovazio:mensagem é obrigatória|max:mensagem: no máximo 1000 caracteres"`
	Tipo      string `json:"tipo" validate:"max=200" msg:"max:tipo: no máximo 200 caracteres"`
	Stack     string `json:"stack" validate:"max=4500" msg:"max:stack: no máximo 4500 caracteres"`
	URL       string `json:"url" validate:"max=1000" msg:"max:url: no máximo 1000 caracteres"`
	Rota      string `json:"rota" validate:"max=500" msg:"max:rota: no máximo 500 caracteres"`
	Versao    string `json:"versao" validate:"max=64" msg:"max:versao: no máximo 64 caracteres"`
	RequestID string `json:"requestId"`
}

// corpoGrandeDemais é o 413 dos filtros de corpo do Java.
func corpoGrandeDemais(w http.ResponseWriter, r *http.Request, maximo int) {
	p := erros.PorStatus(http.StatusRequestEntityTooLarge, "Corpo grande demais",
		"Corpo acima de "+itoa(maximo)+" bytes.", r.URL.Path)
	p.Codigo = "COMUM.CORPO_GRANDE_DEMAIS"
	web.Problema(w, p)
}

// lerCorpoLimitado lê o corpo até maximo bytes; falso = passou (o 413 já foi escrito).
func lerCorpoLimitado(w http.ResponseWriter, r *http.Request, maximo int) ([]byte, bool) {
	if r.ContentLength > int64(maximo) {
		corpoGrandeDemais(w, r, maximo)
		return nil, false
	}
	corpo := make([]byte, 0, min(max(r.ContentLength, 0), int64(maximo))+1)
	buffer := make([]byte, 4096)
	for len(corpo) <= maximo {
		k, err := r.Body.Read(buffer)
		corpo = append(corpo, buffer[:k]...)
		if err != nil {
			break
		}
	}
	if len(corpo) > maximo {
		corpoGrandeDemais(w, r, maximo)
		return nil, false
	}
	return corpo, true
}

func (m *Modulo) registrarErroDoFront(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.limites.Consumir(ctx, "erros-front:"+web.IPDoCliente(r), 30, time.Minute); err != nil {
		return err
	}
	corpo, ok := lerCorpoLimitado(w, r, maximoDoCorpoDoNavegador)
	if !ok {
		return nil
	}
	var pedido pedidoDeErroDoFront
	err := lerJSONDe(corpo, &pedido)
	var invalidos *web.CamposInvalidos
	if err != nil && !errors.As(err, &invalidos) {
		return err
	}
	if pedido.RequestID != "" && !idDaRequisicao.MatchString(pedido.RequestID) {
		if invalidos == nil {
			invalidos = &web.CamposInvalidos{}
		}
		invalidos.Campos = append(invalidos.Campos, erros.CampoInvalido{Campo: "requestId", Mensagem: "requestId inválido"})
	}
	if invalidos != nil {
		return invalidos
	}
	tipo := pedido.Tipo
	if tipo == "" {
		tipo = "Error"
	}
	empresa := ""
	if e, ok := tenant.DoContexto(ctx); ok {
		empresa = e.String()
	}
	m.erros.registrar(doFront(tipo, pedido.Mensagem, pedido.Stack, pedido.URL, pedido.Rota, pedido.Versao,
		pedido.RequestID, empresa, m.relogio.Agora()))
	w.WriteHeader(http.StatusNoContent)
	return nil
}
