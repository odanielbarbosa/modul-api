package operacao

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/email"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Alertas por e-mail (RegraDeAlerta, ConfiguracaoDeAlertas, AvaliarAlertasUseCase, EmailDeAlerta,
// ResumoDiarioDeOperacao do Java): regras fixas que o operador liga/desliga e ajusta, avaliadas a cada minuto, com
// anti-spam por regra, o resumo diário e o histórico de disparos.

type regraDeAlerta struct {
	codigo, nome, descricao string
	limitePadrao            int // 0 = sem limite (ERRO_NOVO)
	limiteMinimo            int
	limiteMaximo            int
	unidade                 string
	usaMinimo               bool
}

func (r regraDeAlerta) temLimite() bool { return r.limitePadrao != 0 }

const (
	regraErroNovo       = "ERRO_NOVO"
	regraTaxaDeErro     = "TAXA_DE_ERRO"
	regraBackupAtrasado = "BACKUP_ATRASADO"
	regraDisco          = "DISCO"
	regraSaudeDown      = "SAUDE_DOWN"

	janelaDaTaxaDeErro        = 5
	minimoDeRequisicoesPadrao = 20
	minimoDeRequisicoesMaximo = 1_000_000
	intervaloPadrao           = 60
	intervaloMaximo           = 1440
	horaPadraoDoResumo        = 8
	maximoDeDestinatarios     = 20
	errosPorAlerta            = 50
	errosListados             = 10
	errosNoResumo             = 5
	maximoDoDetalhe           = 2000
	retencaoDeDisparos        = 90
	prefixoDoAssunto          = "[ModulAI Operação] "
)

var regrasDeAlerta = []regraDeAlerta{
	{regraErroNovo, "Erro novo", "Erro que nunca tinha aparecido ou que voltou numa versão diferente da que o resolveu.",
		0, 0, 0, "", false},
	{regraTaxaDeErro, "Taxa de erro",
		"Respostas 5xx acima do limite nos últimos 5 minutos (com um mínimo de requisições).", 5, 1, 100, "%", true},
	{regraBackupAtrasado, "Backup atrasado", "Horas desde o último backup com sucesso.", 26, 1, 720, "horas", false},
	{regraDisco, "Disco cheio", "Uso do disco do servidor acima do limite.", 85, 1, 99, "%", false},
	{regraSaudeDown, "Saúde fora do ar",
		"Minutos seguidos com a aplicação, o banco ou o disco fora do ar (DOWN).", 3, 1, 60, "minutos", false},
}

func regraPeloCodigo(codigo string) (regraDeAlerta, bool) {
	c := strings.ToUpper(strings.TrimSpace(codigo))
	for _, r := range regrasDeAlerta {
		if r.codigo == c {
			return r, true
		}
	}
	return regraDeAlerta{}, false
}

// configuracaoDaRegra é como o operador deixou a regra; ultimoDisparo é estado do avaliador.
type configuracaoDaRegra struct {
	regra         regraDeAlerta
	ligada        bool
	limite        *int
	minimo        *int
	intervalo     int
	ultimoDisparo time.Time
}

func inteiro(v int) *int { return &v }

func (r regraDeAlerta) padrao() configuracaoDaRegra {
	c := configuracaoDaRegra{regra: r, ligada: true, intervalo: intervaloPadrao}
	if r.temLimite() {
		c.limite = inteiro(r.limitePadrao)
	}
	if r.usaMinimo {
		c.minimo = inteiro(minimoDeRequisicoesPadrao)
	}
	return c
}

// validar é o construtor do ConfiguracaoDaRegra: limite e mínimo que a regra não usa somem.
func (c configuracaoDaRegra) validar() (configuracaoDaRegra, error) {
	r := c.regra
	if r.temLimite() {
		if c.limite == nil || *c.limite < r.limiteMinimo || *c.limite > r.limiteMaximo {
			return c, dadosInvalidos(fmt.Sprintf("limite de %s deve estar entre %d e %d (%s)", r.codigo,
				r.limiteMinimo, r.limiteMaximo, r.unidade))
		}
	} else {
		c.limite = nil
	}
	if r.usaMinimo {
		if c.minimo == nil || *c.minimo < 1 || *c.minimo > minimoDeRequisicoesMaximo {
			return c, dadosInvalidos(fmt.Sprintf("minimoDeRequisicoes de %s deve estar entre 1 e %d", r.codigo,
				minimoDeRequisicoesMaximo))
		}
	} else {
		c.minimo = nil
	}
	if c.intervalo < 1 || c.intervalo > intervaloMaximo {
		return c, dadosInvalidos(fmt.Sprintf("intervaloMinutos de %s deve estar entre 1 e %d", r.codigo,
			intervaloMaximo))
	}
	return c, nil
}

func (c configuracaoDaRegra) podeDisparar(agora time.Time) bool {
	return c.ligada && (c.ultimoDisparo.IsZero() ||
		!agora.Before(c.ultimoDisparo.Add(time.Duration(c.intervalo)*time.Minute)))
}

func (c configuracaoDaRegra) valorDoLimite() int {
	if c.limite == nil {
		return 0
	}
	return *c.limite
}

type configuracaoDeAlertas struct {
	regras         []configuracaoDaRegra // na ordem de regrasDeAlerta
	resumoLigado   bool
	resumoHora     int
	destinatarios  []string
	ultimoResumoEm string // dia (AAAA-MM-DD, fuso de São Paulo); vazio = nunca
	versao         int64
}

func configuracaoPadrao() configuracaoDeAlertas {
	c := configuracaoDeAlertas{resumoHora: horaPadraoDoResumo, destinatarios: []string{}}
	for _, r := range regrasDeAlerta {
		c.regras = append(c.regras, r.padrao())
	}
	return c
}

func (c configuracaoDeAlertas) regra(codigo string) configuracaoDaRegra {
	for _, r := range c.regras {
		if r.regra.codigo == codigo {
			return r
		}
	}
	r, _ := regraPeloCodigo(codigo)
	return r.padrao()
}

var padraoDeDestinatario = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func normalizarDestinatarios(emails []string) ([]string, error) {
	vistos := map[string]bool{}
	lista := []string{}
	for _, e := range emails {
		limpo := strings.ToLower(strings.TrimSpace(e))
		if !padraoDeDestinatario.MatchString(limpo) || len([]rune(limpo)) > 200 {
			return nil, dadosInvalidos("destinatário inválido: informe e-mails válidos")
		}
		if !vistos[limpo] {
			vistos[limpo] = true
			lista = append(lista, limpo)
		}
	}
	if len(lista) > maximoDeDestinatarios {
		return nil, dadosInvalidos("no máximo " + itoa(maximoDeDestinatarios) + " destinatários")
	}
	return lista, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Gravação: ALERTAS / CONFIG. Os disparos (disparo_<REGRA>) e o último resumo ficam fora do formulário, para o
// avaliador não brigar com a edição (que confere a versão).

type regraSalva struct {
	Ligada    bool `dynamodbav:"ligada"`
	Limite    *int `dynamodbav:"limite,omitempty"`
	Minimo    *int `dynamodbav:"minimo,omitempty"`
	Intervalo int  `dynamodbav:"intervalo"`
}

type configuracaoSalva struct {
	Versao         int64                 `dynamodbav:"versao"`
	ResumoLigado   bool                  `dynamodbav:"resumoLigado"`
	ResumoHora     int                   `dynamodbav:"resumoHora"`
	Destinatarios  []string              `dynamodbav:"destinatarios"`
	Regras         map[string]regraSalva `dynamodbav:"regras"`
	UltimoResumoEm string                `dynamodbav:"ultimoResumoEm"`
}

func chaveDosAlertas() map[string]types.AttributeValue {
	return chave(dynamo.Global("ALERTAS"), "CONFIG")
}

func (m *Modulo) carregarAlertas(ctx context.Context) (configuracaoDeAlertas, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(m.tabela), Key: chaveDosAlertas(),
		ConsistentRead: aws.Bool(true)})
	if err != nil {
		return configuracaoDeAlertas{}, err
	}
	c := configuracaoPadrao()
	if out.Item == nil {
		return c, nil
	}
	var salva configuracaoSalva
	if err := attributevalue.UnmarshalMap(out.Item, &salva); err != nil {
		return c, err
	}
	c.versao, c.resumoLigado, c.resumoHora, c.ultimoResumoEm = salva.Versao, salva.ResumoLigado, salva.ResumoHora,
		salva.UltimoResumoEm
	if salva.Destinatarios != nil {
		c.destinatarios = salva.Destinatarios
	}
	for i, padrao := range c.regras {
		codigo := padrao.regra.codigo
		if r, ok := salva.Regras[codigo]; ok {
			lida, err := configuracaoDaRegra{regra: padrao.regra, ligada: r.Ligada, limite: r.Limite, minimo: r.Minimo,
				intervalo: r.Intervalo}.validar()
			if err != nil {
				slog.WarnContext(ctx, "Console de Operação: regra de alerta ignorada", "regra", codigo, "erro", err.Error())
			} else {
				c.regras[i] = lida
			}
		}
		if d := numero(out.Item, "disparo_"+codigo); d > 0 {
			c.regras[i].ultimoDisparo = deMs(d)
		}
	}
	return c, nil
}

// salvarAlertas grava o formulário se a versão ainda é a lida (409 se não).
func (m *Modulo) salvarAlertas(ctx context.Context, c configuracaoDeAlertas) error {
	regras := map[string]regraSalva{}
	for _, r := range c.regras {
		regras[r.regra.codigo] = regraSalva{Ligada: r.ligada, Limite: r.limite, Minimo: r.minimo, Intervalo: r.intervalo}
	}
	mapa, err := attributevalue.Marshal(regras)
	if err != nil {
		return err
	}
	destinatarios, err := attributevalue.Marshal(c.destinatarios)
	if err != nil {
		return err
	}
	condicao := "attribute_not_exists(PK) OR versao = :versao"
	if c.versao > 0 {
		condicao = "versao = :versao"
	}
	_, err = m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: chaveDosAlertas(),
		UpdateExpression: aws.String("SET versao = :nova, resumoLigado = :ligado, resumoHora = :hora, " +
			"destinatarios = :para, regras = :regras"),
		ConditionExpression: aws.String(condicao),
		ExpressionAttributeValues: map[string]types.AttributeValue{":versao": n(c.versao), ":nova": n(c.versao + 1),
			":ligado": &types.AttributeValueMemberBOOL{Value: c.resumoLigado}, ":hora": n(int64(c.resumoHora)),
			":para": destinatarios, ":regras": mapa},
	})
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	return err
}

func (m *Modulo) registrarDisparoDaRegra(ctx context.Context, codigo string, agora time.Time) error {
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: chaveDosAlertas(),
		UpdateExpression:          aws.String("SET #d = :agora, versao = if_not_exists(versao, :zero)"),
		ExpressionAttributeNames:  map[string]string{"#d": "disparo_" + codigo},
		ExpressionAttributeValues: map[string]types.AttributeValue{":agora": n(ms(agora)), ":zero": n(0)},
	})
	return err
}

func (m *Modulo) registrarResumoEnviado(ctx context.Context, dia string) error {
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: chaveDosAlertas(),
		UpdateExpression:          aws.String("SET ultimoResumoEm = :dia, versao = if_not_exists(versao, :zero)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":dia": s(dia), ":zero": n(0)},
	})
	return err
}

// ---------------------------------------------------------------------------------------------------------------
// Destinatários: a lista configurada ou os operadores ativos com OPERACAO_EDITAR (a última lida fica em memória,
// para quando o banco cair).

func (m *Modulo) destinatariosDe(ctx context.Context, c configuracaoDeAlertas) []string {
	if len(c.destinatarios) > 0 {
		return c.destinatarios
	}
	operadores, err := m.plataforma.Operadores(ctx)
	m.alertas.mu.Lock()
	defer m.alertas.mu.Unlock()
	if err != nil {
		slog.WarnContext(ctx, "Console de Operação: não leu os operadores (destinatários dos alertas), usa a última lista",
			"erro", err.Error())
		return m.alertas.ultimosOperadores
	}
	lista := []string{}
	for _, u := range operadores {
		if !u.Ativo {
			continue
		}
		for _, a := range u.Acessos {
			if a == acessoEditar {
				lista = append(lista, strings.ToLower(u.Email))
				break
			}
		}
	}
	sort.Strings(lista)
	m.alertas.ultimosOperadores = lista
	return lista
}

// ---------------------------------------------------------------------------------------------------------------
// E-mail e histórico

type alerta struct {
	tipo, assunto string
	linhas        []string
}

func (a alerta) detalhe() string {
	return limitarComMarca(strings.Join(a.linhas, "\n"), maximoDoDetalhe)
}

var escapeHTML = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")

func htmlDoAlerta(a alerta, urlDoConsole string) string {
	var linhas strings.Builder
	for _, l := range a.linhas {
		linhas.WriteString(`<li style="margin:0 0 6px 0;">` + escapeHTML.Replace(l) + "</li>")
	}
	return `<!DOCTYPE html>
<html lang="pt-BR">
<head><meta charset="UTF-8"></head>
<body style="margin:0;padding:24px;background-color:#F8FAFC;font-family:'Segoe UI',Helvetica,Arial,sans-serif;color:#101828;">
  <div style="max-width:600px;margin:0 auto;background-color:#ffffff;border-radius:12px;padding:24px;">
    <p style="margin:0 0 4px 0;font-size:11px;font-weight:700;letter-spacing:1px;text-transform:uppercase;color:#1D4ED8;">Console de Opera&ccedil;&atilde;o</p>
    <h1 style="margin:0 0 16px 0;font-size:20px;">` + escapeHTML.Replace(a.assunto) + `</h1>
    <ul style="margin:0 0 20px 0;padding-left:20px;font-size:14px;line-height:1.5;">` + linhas.String() + `</ul>
    <a href="` + escapeHTML.Replace(urlDoConsole) + `" style="display:inline-block;background-color:#1D4ED8;color:#ffffff;text-decoration:none;padding:10px 16px;border-radius:8px;font-size:14px;">Abrir o Console</a>
  </div>
</body>
</html>
`
}

type disparoDeAlerta struct {
	PK            string `dynamodbav:"PK"`
	SK            string `dynamodbav:"SK"`
	GSI1PK        string `dynamodbav:"GSI1PK"`
	GSI1SK        string `dynamodbav:"GSI1SK"`
	ID            string `dynamodbav:"id"`
	Tipo          string `dynamodbav:"tipo"`
	DisparadoEm   int64  `dynamodbav:"disparadoEm"`
	Assunto       string `dynamodbav:"assunto"`
	Detalhe       string `dynamodbav:"detalhe,omitempty"`
	Destinatarios int    `dynamodbav:"destinatarios"`
	ExpiraEm      int64  `dynamodbav:"expiraEm"`
}

// enviarAlerta põe um e-mail por destinatário na fila e grava o disparo (falha no histórico não segura o e-mail).
func (m *Modulo) enviarAlerta(ctx context.Context, a alerta, para []string) (disparoDeAlerta, error) {
	assunto, html := prefixoDoAssunto+a.assunto, htmlDoAlerta(a, m.cfg.URLDoConsole)
	for _, destinatario := range para {
		if err := m.fila.Publicar(ctx, email.Tipo, email.Mensagem{Para: destinatario, Assunto: assunto,
			CorpoHTML: html}); err != nil {
			return disparoDeAlerta{}, err
		}
	}
	agora := m.relogio.Agora()
	id := uuid.NewString()
	d := disparoDeAlerta{PK: dynamo.Global("DISPARO", id), SK: "DISPARO", GSI1PK: dynamo.Global("DISPAROS"),
		GSI1SK: chaveDeInstante(agora) + "#" + id, ID: id, Tipo: a.tipo, DisparadoEm: ms(agora), Assunto: a.assunto,
		Detalhe: a.detalhe(), Destinatarios: len(para), ExpiraEm: expira(agora, retencaoDeDisparos)}
	item, err := attributevalue.MarshalMap(d)
	if err == nil {
		_, err = m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item})
	}
	if err != nil {
		slog.WarnContext(ctx, "Console de Operação: alerta enviado, mas não ficou no histórico", "tipo", a.tipo,
			"erro", err.Error())
	}
	slog.InfoContext(ctx, "Console de Operação: alerta enviado", "tipo", a.tipo, "destinatarios", len(para))
	return d, nil
}

// numeroDoTexto é o Formatos.numero do Java: inteiro sem casas; senão com vírgula.
func numeroDoTexto(v float64) string {
	if v == math.Trunc(v) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strings.Replace(strconv.FormatFloat(v, 'f', -1, 64), ".", ",", 1)
}

// dataHora é o Formatos.dataHora do Java (fuso de São Paulo).
func dataHora(t time.Time) string {
	if t.IsZero() {
		return "nunca"
	}
	return t.In(fuso).Format("02/01/2006 15:04")
}

// descreverErro: [BACKEND] tipo: mensagem (módulo, rota) — N ocorrência(s).
func descreverErro(g grupoDeErro) string {
	texto := "[" + g.Origem + "] " + g.Tipo
	if !vazio(g.Mensagem) {
		texto += ": " + limitarComMarca(g.Mensagem, 200)
	}
	var onde []string
	if g.Modulo != "" {
		onde = append(onde, g.Modulo)
	}
	if g.Rota != "" {
		onde = append(onde, g.Rota)
	}
	if len(onde) > 0 {
		texto += " (" + strings.Join(onde, ", ") + ")"
	}
	return texto + " — " + strconv.FormatInt(g.Ocorrencias, 10) + " ocorrência(s)"
}

// ---------------------------------------------------------------------------------------------------------------
// Avaliador (a cada minuto, sob trava)

type avaliador struct {
	mu                sync.Mutex
	minutosForaDoAr   int
	ultima            *configuracaoDeAlertas
	ultimosOperadores []string
}

// avaliarAlertas confere cada regra ligada e fora do anti-spam; depois o resumo diário. Nunca falha: uma regra que
// falha não impede as outras.
func (m *Modulo) avaliarAlertas(ctx context.Context) []disparoDeAlerta {
	agora := m.relogio.Agora()
	saude := m.saude.medir(ctx)
	m.alertas.mu.Lock()
	if saude.foraDoAr() {
		m.alertas.minutosForaDoAr++
	} else {
		m.alertas.minutosForaDoAr = 0
	}
	foraDoAr := m.alertas.minutosForaDoAr
	m.alertas.mu.Unlock()

	configuracao, err := m.carregarAlertas(ctx)
	bancoDePe := err == nil
	m.alertas.mu.Lock()
	if bancoDePe {
		m.alertas.ultima = &configuracao
	} else {
		slog.WarnContext(ctx, "Console de Operação: configuração de alertas não lida, usa a última", "erro", err.Error())
		if m.alertas.ultima == nil {
			padrao := configuracaoPadrao()
			m.alertas.ultima = &padrao
		}
		configuracao = *m.alertas.ultima
	}
	m.alertas.mu.Unlock()

	var para []string
	if bancoDePe {
		para = m.destinatariosDe(ctx, configuracao)
	}
	var disparos []disparoDeAlerta
	for i, regra := range configuracao.regras {
		if !regra.podeDisparar(agora) {
			continue
		}
		var novos []grupoDeErro
		var a *alerta
		var err error
		switch regra.regra.codigo {
		case regraErroNovo:
			if novos, err = m.novosParaAlertar(ctx, agora.Add(-24*time.Hour)); err == nil {
				a = errosNovos(novos)
			}
		case regraTaxaDeErro:
			a, err = m.taxaDeErro(ctx, regra, agora)
		case regraBackupAtrasado:
			a, err = m.alertaDeBackup(ctx, regra, agora)
		case regraDisco:
			a = alertaDeDisco(regra, saude)
		case regraSaudeDown:
			a = alertaDeSaude(regra, saude, foraDoAr)
		}
		if err != nil {
			slog.WarnContext(ctx, "Console de Operação: regra de alerta não avaliada", "regra", regra.regra.codigo,
				"erro", err.Error())
			continue
		}
		if a == nil {
			continue
		}
		if para == nil {
			para = m.destinatariosDe(ctx, configuracao)
		}
		if len(para) == 0 {
			slog.WarnContext(ctx, "Console de Operação: alerta sem destinatário (nenhum configurado nem operador ativo)",
				"regra", regra.regra.codigo)
			continue
		}
		d, err := m.enviarAlerta(ctx, *a, para)
		if err != nil {
			slog.WarnContext(ctx, "Console de Operação: alerta não enviado", "regra", regra.regra.codigo,
				"erro", err.Error())
			continue
		}
		disparos = append(disparos, d)
		configuracao.regras[i].ultimoDisparo = agora
		m.alertas.mu.Lock()
		copia := configuracao
		m.alertas.ultima = &copia
		m.alertas.mu.Unlock()
		if err := m.registrarDisparoDaRegra(ctx, regra.regra.codigo, agora); err != nil {
			slog.WarnContext(ctx, "Console de Operação: disparo não registrado", "regra", regra.regra.codigo,
				"erro", err.Error())
		}
		if len(novos) > 0 {
			m.marcarAlertados(ctx, novos, agora)
		}
	}
	if d, ok := m.resumoDiario(ctx, configuracao, agora, para); ok {
		disparos = append(disparos, d)
	}
	return disparos
}

// novosParaAlertar: abertos, novos (criados ou reabertos) desde, e não alertados desde que ficaram novos.
func (m *Modulo) novosParaAlertar(ctx context.Context, desde time.Time) ([]grupoDeErro, error) {
	todos, err := m.grupos(ctx)
	if err != nil {
		return nil, err
	}
	var novos []grupoDeErro
	for _, g := range todos {
		if g.Status == statusAberto && g.NovoDesde >= ms(desde) && (g.AlertadoEm == 0 || g.AlertadoEm < g.NovoDesde) {
			novos = append(novos, g)
		}
	}
	sort.Slice(novos, func(i, j int) bool {
		if novos[i].NovoDesde != novos[j].NovoDesde {
			return novos[i].NovoDesde < novos[j].NovoDesde
		}
		return novos[i].ID < novos[j].ID
	})
	if len(novos) > errosPorAlerta {
		novos = novos[:errosPorAlerta]
	}
	return novos, nil
}

// marcarAlertados sobe a versão do grupo: a gravação que leu antes refaz (e não apaga o alertadoEm).
func (m *Modulo) marcarAlertados(ctx context.Context, grupos []grupoDeErro, agora time.Time) {
	for _, g := range grupos {
		_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String(m.tabela), Key: chave(pkDoErro(g.ID), "ERRO"),
			UpdateExpression:          aws.String("SET alertadoEm = :quando, versao = versao + :um"),
			ConditionExpression:       aws.String("attribute_exists(PK)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":quando": n(max(ms(agora), g.NovoDesde)), ":um": n(1)},
		})
		if err != nil && !dynamo.CondicaoFalhou(err) {
			slog.WarnContext(ctx, "Console de Operação: grupo de erro não marcado como alertado", "erro", err.Error())
		}
	}
}

func errosNovos(novos []grupoDeErro) *alerta {
	if len(novos) == 0 {
		return nil
	}
	var linhas []string
	for i, g := range novos {
		if i == errosListados {
			break
		}
		linhas = append(linhas, descreverErro(g))
	}
	if len(novos) > errosListados {
		linhas = append(linhas, "… e mais "+itoa(len(novos)-errosListados)+" no Console.")
	}
	assunto := itoa(len(novos)) + " erros novos"
	if len(novos) == 1 {
		assunto = "Erro novo: " + novos[0].Tipo
	}
	return &alerta{tipo: regraErroNovo, assunto: limitarComMarca(assunto, 150), linhas: linhas}
}

func (m *Modulo) taxaDeErro(ctx context.Context, regra configuracaoDaRegra, agora time.Time) (*alerta, error) {
	fim := agora.Truncate(time.Minute)
	inicio := fim.Add(-janelaDaTaxaDeErro * time.Minute)
	med, err := m.somarMinutos(ctx, inicio, fim)
	if err != nil {
		return nil, err
	}
	taxa := percentual(med.Erros5xx, med.Total)
	if med.Total < int64(*regra.minimo) || taxa < float64(regra.valorDoLimite()) {
		return nil, nil
	}
	return &alerta{tipo: regraTaxaDeErro,
		assunto: "Taxa de erro em " + numeroDoTexto(taxa) + "% nos últimos 5 minutos",
		linhas: []string{
			fmt.Sprintf("%d de %d requisições responderam 5xx entre %s e %s (limite: %d%%).", med.Erros5xx, med.Total,
				dataHora(inicio), dataHora(fim), regra.valorDoLimite()),
			"p95 na janela: " + strconv.FormatInt(med.p95(), 10) + " ms.",
		}}, nil
}

func (m *Modulo) alertaDeBackup(ctx context.Context, regra configuracaoDaRegra, agora time.Time) (*alerta, error) {
	if m.cfg.TokenDeBackup == "" {
		return nil, nil
	}
	sb, err := m.situacaoDosBackups(ctx)
	if err != nil {
		return nil, err
	}
	primeiro, err := m.primeiroDeploy(ctx)
	if err != nil {
		return nil, err
	}
	var doBackup *alerta
	referencia := sb.referencia(primeiro)
	if backupAtrasado(referencia, agora, regra.valorDoLimite()) {
		horas := int64(agora.Sub(referencia) / time.Hour)
		linha := fmt.Sprintf("Nenhum backup com sucesso registrado desde %s (limite: %d h). Confira o cron e o "+
			"BACKUP_NOTIFICAR_URL do backup.sh.", dataHora(referencia), regra.valorDoLimite())
		if sb.ultimoOk != nil {
			linha = fmt.Sprintf("Último backup com sucesso: %s (há %d h; limite: %d h).", dataHora(referencia), horas,
				regra.valorDoLimite())
		}
		linhas := []string{linha}
		if sb.ultimo != nil && sb.ultimo.Situacao != "OK" {
			linhas = append(linhas, "A última execução falhou em "+dataHora(deMs(sb.ultimo.Fim))+".")
		}
		doBackup = &alerta{tipo: regraBackupAtrasado, assunto: fmt.Sprintf("Backup atrasado: %d h sem sucesso", horas),
			linhas: linhas}
	}
	if !sb.restoreAtrasado(agora) {
		return doBackup, nil
	}
	linhaDoRestore := "Nenhum teste de restore com sucesso (o último falhou em " + dataHora(deMs(sb.ultimoRestore.Fim)) +
		")."
	if sb.ultimoRestoreOk != nil {
		linhaDoRestore = fmt.Sprintf("Último teste de restore com sucesso: %s (limite: %d dias). Confira o cron do "+
			"testar-restore.sh.", dataHora(deMs(sb.ultimoRestoreOk.Fim)), diasParaORestoreAtrasar)
	}
	if doBackup != nil {
		doBackup.linhas = append(doBackup.linhas, linhaDoRestore)
		return doBackup, nil
	}
	return &alerta{tipo: regraBackupAtrasado, assunto: "Teste de restore atrasado", linhas: []string{linhaDoRestore}}, nil
}

func alertaDeDisco(regra configuracaoDaRegra, sd saude) *alerta {
	usado := sd.discoUsadoPercentual()
	if usado == nil || *usado < float64(regra.valorDoLimite()) {
		return nil
	}
	return &alerta{tipo: regraDisco, assunto: "Disco em " + numeroDoTexto(*usado) + "% de uso",
		linhas: []string{fmt.Sprintf("Livre: %d MB de %d MB (limite: %d%% usado).", *sd.livre/(1024*1024),
			*sd.total/(1024*1024), regra.valorDoLimite())}}
}

func alertaDeSaude(regra configuracaoDaRegra, sd saude, foraDoAr int) *alerta {
	if foraDoAr < regra.valorDoLimite() {
		return nil
	}
	return &alerta{tipo: regraSaudeDown, assunto: "Saúde fora do ar há " + itoa(foraDoAr) + " minutos",
		linhas: []string{fmt.Sprintf("Aplicação: %s · banco: %s · disco: %s (limite: %d minutos seguidos).", sd.app,
			sd.banco, sd.disco, regra.valorDoLimite())}}
}

// resumoDevido: ligado, já passou da hora (São Paulo) e ainda não saiu hoje.
func (c configuracaoDeAlertas) resumoDevido(agora time.Time) bool {
	local := agora.In(fuso)
	return c.resumoLigado && local.Hour() >= c.resumoHora &&
		(c.ultimoResumoEm == "" || c.ultimoResumoEm < local.Format(formatoDeDia))
}

func (m *Modulo) resumoDiario(ctx context.Context, c configuracaoDeAlertas, agora time.Time, para []string) (
	disparoDeAlerta, bool) {
	if !c.resumoDevido(agora) {
		return disparoDeAlerta{}, false
	}
	if para == nil {
		para = m.destinatariosDe(ctx, c)
	}
	if len(para) == 0 {
		return disparoDeAlerta{}, false
	}
	a, err := m.montarResumoDiario(ctx, agora)
	var d disparoDeAlerta
	if err == nil {
		d, err = m.enviarAlerta(ctx, a, para)
	}
	if err != nil {
		slog.WarnContext(ctx, "Console de Operação: resumo diário não enviado", "erro", err.Error())
		return disparoDeAlerta{}, false
	}
	dia := agora.In(fuso).Format(formatoDeDia)
	m.alertas.mu.Lock()
	if m.alertas.ultima != nil {
		m.alertas.ultima.ultimoResumoEm = dia
	}
	m.alertas.mu.Unlock()
	if err := m.registrarResumoEnviado(ctx, dia); err != nil {
		slog.WarnContext(ctx, "Console de Operação: resumo diário não registrado", "erro", err.Error())
	}
	return d, true
}

func (m *Modulo) montarResumoDiario(ctx context.Context, agora time.Time) (alerta, error) {
	minuto := agora.Truncate(time.Minute)
	desde := minuto.Add(-24 * time.Hour)
	med, err := m.somarMinutos(ctx, desde, minuto)
	if err != nil {
		return alerta{}, err
	}
	uptime, err := m.disponibilidade(ctx, desde, minuto)
	if err != nil {
		return alerta{}, err
	}
	linhas := []string{fmt.Sprintf("Requisições: %d · 5xx: %s%% · p95: %d ms", med.Total,
		numeroDoTexto(percentual(med.Erros5xx, med.Total)), med.p95())}
	if uptime == nil {
		linhas = append(linhas, "Uptime: sem batimentos")
	} else {
		linhas = append(linhas, "Uptime: "+numeroDoTexto(*uptime)+"%")
	}
	grupos, err := m.grupos(ctx)
	if err != nil {
		return alerta{}, err
	}
	var abertos, novos int64
	var frequentes []grupoDeErro
	for _, g := range grupos {
		if g.Status == statusAberto {
			abertos++
		}
		if g.NovoDesde >= ms(desde) {
			novos++
		}
		if g.UltimaVez >= ms(desde) && g.Status != statusIgnorado {
			frequentes = append(frequentes, g)
		}
	}
	linhas = append(linhas, fmt.Sprintf("Erros abertos: %d · novos ou reabertos: %d", abertos, novos))
	sort.Slice(frequentes, func(i, j int) bool {
		if frequentes[i].Ocorrencias != frequentes[j].Ocorrencias {
			return frequentes[i].Ocorrencias > frequentes[j].Ocorrencias
		}
		return frequentes[i].ID < frequentes[j].ID
	})
	for i, g := range frequentes {
		if i == errosNoResumo {
			break
		}
		linhas = append(linhas, "Erro "+descreverErro(g))
	}
	hora := minuto.Truncate(time.Hour)
	eventos, err := m.eventosEntre(ctx, hora.Add(-24*time.Hour), hora.Add(time.Hour))
	if err != nil {
		return alerta{}, err
	}
	porTipo := contar(eventos, func(l linhaDeSeguranca) string { return l.tipo }, 0)
	if len(porTipo) == 0 {
		linhas = append(linhas, "Segurança: nenhum evento")
	} else {
		var partes []string
		for _, c := range porTipo {
			partes = append(partes, c.Valor+" "+strconv.FormatInt(c.Quantidade, 10))
		}
		linhas = append(linhas, "Segurança: "+strings.Join(partes, " · "))
	}
	sb, err := m.situacaoDosBackups(ctx)
	if err != nil {
		return alerta{}, err
	}
	if sb.ultimo == nil {
		linhas = append(linhas, "Último backup: nenhum registrado")
	} else {
		linhas = append(linhas, "Último backup: "+sb.ultimo.Situacao+" em "+dataHora(deMs(sb.ultimo.Fim)))
	}
	return alerta{tipo: "RESUMO_DIARIO", assunto: "Resumo diário de " + dataHora(agora)[:10], linhas: linhas}, nil
}

// ---------------------------------------------------------------------------------------------------------------
// GET/PUT /operacao/alertas, POST /operacao/alertas/teste, GET /operacao/alertas/disparos

type regraConfigurada struct {
	Regra               string    `json:"regra"`
	Nome                string    `json:"nome"`
	Descricao           string    `json:"descricao"`
	Ligada              bool      `json:"ligada"`
	Limite              *int      `json:"limite"`
	LimiteMinimo        *int      `json:"limiteMinimo"`
	LimiteMaximo        *int      `json:"limiteMaximo"`
	Unidade             *string   `json:"unidade"`
	MinimoDeRequisicoes *int      `json:"minimoDeRequisicoes"`
	IntervaloMinutos    int       `json:"intervaloMinutos"`
	UltimoDisparoEm     *Instante `json:"ultimoDisparoEm"`
}

type respostaDeAlertas struct {
	Regras                []regraConfigurada `json:"regras"`
	ResumoDiarioLigado    bool               `json:"resumoDiarioLigado"`
	ResumoDiarioHora      int                `json:"resumoDiarioHora"`
	Destinatarios         []string           `json:"destinatarios"`
	DestinatariosEfetivos []string           `json:"destinatariosEfetivos"`
	EmailConfigurado      bool               `json:"emailConfigurado"`
	Versao                int64              `json:"versao"`
}

func (m *Modulo) respostaDeAlertas(ctx context.Context) (respostaDeAlertas, error) {
	c, err := m.carregarAlertas(ctx)
	if err != nil {
		return respostaDeAlertas{}, err
	}
	r := respostaDeAlertas{ResumoDiarioLigado: c.resumoLigado, ResumoDiarioHora: c.resumoHora,
		Destinatarios: c.destinatarios, DestinatariosEfetivos: m.destinatariosDe(ctx, c),
		EmailConfigurado: m.cfg.EmailConfigurado, Versao: c.versao}
	for _, regra := range c.regras {
		rc := regraConfigurada{Regra: regra.regra.codigo, Nome: regra.regra.nome, Descricao: regra.regra.descricao,
			Ligada: regra.ligada, Limite: regra.limite, MinimoDeRequisicoes: regra.minimo,
			IntervaloMinutos: regra.intervalo, UltimoDisparoEm: instanteNulo(regra.ultimoDisparo)}
		if regra.regra.temLimite() {
			rc.LimiteMinimo, rc.LimiteMaximo = inteiro(regra.regra.limiteMinimo), inteiro(regra.regra.limiteMaximo)
			rc.Unidade = nuloSeVazio(regra.regra.unidade)
		}
		r.Regras = append(r.Regras, rc)
	}
	return r, nil
}

func (m *Modulo) consultarAlertas(w http.ResponseWriter, r *http.Request) error {
	resposta, err := m.respostaDeAlertas(r.Context())
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type pedidoDeAlertas struct {
	Regras []*struct {
		Regra               string `json:"regra" validate:"naovazio" msg:"naovazio:regra é obrigatória"`
		Ligada              *bool  `json:"ligada" validate:"required" msg:"required:ligada é obrigatório"`
		Limite              *int   `json:"limite"`
		MinimoDeRequisicoes *int   `json:"minimoDeRequisicoes"`
		IntervaloMinutos    *int   `json:"intervaloMinutos" validate:"required,min=1,max=1440" msg:"required:intervaloMinutos é obrigatório|min,max:intervaloMinutos: de 1 a 1440"`
	} `json:"regras" validate:"required,max=20,dive,required" msg:"required:regras é obrigatório|max:regras: no máximo 20"`
	ResumoDiarioLigado *bool    `json:"resumoDiarioLigado" validate:"required" msg:"required:resumoDiarioLigado é obrigatório"`
	ResumoDiarioHora   *int     `json:"resumoDiarioHora" validate:"required,min=0,max=23" msg:"required:resumoDiarioHora é obrigatória|min,max:resumoDiarioHora: de 0 a 23"`
	Destinatarios      []string `json:"destinatarios" validate:"required,max=20,dive,naovazio,email" msg:"required:destinatarios é obrigatório (vazio = operadores)|max:no máximo 20 destinatários|naovazio:destinatário vazio|email:destinatário inválido"`
	Versao             *int64   `json:"versao" validate:"required" msg:"required:versao é obrigatória"`
}

func (m *Modulo) alterarAlertas(w http.ResponseWriter, r *http.Request) error {
	var pedido pedidoDeAlertas
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	atual, err := m.carregarAlertas(r.Context())
	if err != nil {
		return err
	}
	if *pedido.Versao != atual.versao {
		return erros.VersaoDesatualizada
	}
	nova := atual
	nova.regras = append([]configuracaoDaRegra(nil), atual.regras...)
	vistas := map[string]bool{}
	for _, p := range pedido.Regras {
		regra, ok := regraPeloCodigo(p.Regra)
		if !ok {
			return dadosInvalidos("regra de alerta desconhecida: " + p.Regra)
		}
		if vistas[regra.codigo] {
			return dadosInvalidos("regra de alerta repetida: " + regra.codigo)
		}
		vistas[regra.codigo] = true
		for i, c := range nova.regras {
			if c.regra.codigo == regra.codigo {
				alterada, err := configuracaoDaRegra{regra: regra, ligada: *p.Ligada, limite: p.Limite,
					minimo: p.MinimoDeRequisicoes, intervalo: *p.IntervaloMinutos, ultimoDisparo: c.ultimoDisparo}.validar()
				if err != nil {
					return err
				}
				nova.regras[i] = alterada
			}
		}
	}
	nova.resumoLigado, nova.resumoHora = *pedido.ResumoDiarioLigado, *pedido.ResumoDiarioHora
	if nova.destinatarios, err = normalizarDestinatarios(pedido.Destinatarios); err != nil {
		return err
	}
	if err := m.salvarAlertas(r.Context(), nova); err != nil {
		return err
	}
	resposta, err := m.respostaDeAlertas(r.Context())
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

var errSemDestinatarios = erros.Novo(erros.RegraDeNegocio, "OPERACAO.SEM_DESTINATARIOS",
	"Nenhum destinatário para os alertas: configure a lista ou dê OPERACAO_EDITAR a um usuário ativo.")

func (m *Modulo) enviarAlertaDeTeste(w http.ResponseWriter, r *http.Request) error {
	c, err := m.carregarAlertas(r.Context())
	if err != nil {
		return err
	}
	para := m.destinatariosDe(r.Context(), c)
	if len(para) == 0 {
		return errSemDestinatarios
	}
	smtp := "Sem SMTP configurado (spring.mail.host): este e-mail só foi para o log."
	if m.cfg.EmailConfigurado {
		smtp = "Enviado pelo servidor SMTP configurado."
	}
	d, err := m.enviarAlerta(r.Context(), alerta{tipo: "TESTE", assunto: "E-mail de teste", linhas: []string{
		"Se você recebeu este e-mail, os alertas do Console de Operação chegam até você.", smtp}}, para)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, struct {
		DisparadoEm   *Instante `json:"disparadoEm"`
		Destinatarios []string  `json:"destinatarios"`
	}{instante(deMs(d.DisparadoEm)), para})
}

type respostaDeDisparo struct {
	ID            string    `json:"id"`
	Tipo          string    `json:"tipo"`
	DisparadoEm   *Instante `json:"disparadoEm"`
	Assunto       string    `json:"assunto"`
	Detalhe       *string   `json:"detalhe"`
	Destinatarios int       `json:"destinatarios"`
}

func (d disparoDeAlerta) resposta() respostaDeDisparo {
	return respostaDeDisparo{ID: d.ID, Tipo: d.Tipo, DisparadoEm: instante(deMs(d.DisparadoEm)), Assunto: d.Assunto,
		Detalhe: nuloSeVazio(d.Detalhe), Destinatarios: d.Destinatarios}
}

func (m *Modulo) listarDisparos(w http.ResponseWriter, r *http.Request) error {
	p, err := lerPaginacao(r.URL.Query(), "disparadoEm,desc", "disparadoEm", "tipo")
	if err != nil {
		return err
	}
	itens, err := m.indice(r.Context(), dynamo.Global("DISPAROS"))
	if err != nil {
		return err
	}
	var lista []disparoDeAlerta
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, paginar(lista, p, func(a, b disparoDeAlerta, campo string) int {
		if campo == "tipo" {
			return strings.Compare(a.Tipo, b.Tipo)
		}
		return compararInt(a.DisparadoEm, b.DisparadoEm)
	}, func(a, b disparoDeAlerta) int { return strings.Compare(a.ID, b.ID) }, disparoDeAlerta.resposta))
}
