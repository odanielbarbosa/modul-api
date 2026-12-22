package operacao

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/visita"
)

// Visitas do site (POST /site/eventos, público): o que a pessoa faz antes de se cadastrar, para o começo do funil das
// campanhas. Não guarda IP nem o endereço completo da página de onde ela veio. O visitante só tem identificador que
// dura (cookie) se aceitou os cookies de medição; sem o aceite, vale a sessão, que acaba com a página.

const (
	eventoVisita       = "landing_view"
	eventoRolagem      = "scroll_depth"
	eventoCliqueNoCTA  = "cta_click"
	eventoPlanos       = "plan_view"
	eventoAbriu        = "signup_start"
	eventoErro         = "signup_error"
	rotaEventosDoSite  = "/site/eventos"
	retencaoDeVisitas  = 395 // 13 meses, para comparar com a mesma época do ano anterior
	visitasPorHora     = 5000
	formatoDeMes       = "2006-01"
	maximoDaReferencia = 100
)

var eventosDoSite = map[string]bool{eventoVisita: true, eventoRolagem: true, eventoCliqueNoCTA: true, eventoPlanos: true,
	eventoAbriu: true, eventoErro: true}

var (
	detalheDoEvento = regexp.MustCompile(`^[A-Za-z0-9_.-]{0,60}$`)
	robo            = regexp.MustCompile(`(?i)bot\b|bot/|crawl|spider|slurp|headless|lighthouse|facebookexternalhit|preview|curl|python|wget`)
)

type visitaDoSite struct {
	id, evento, visitante, sessao, caminho, referencia, detalhe string
	fonte, midia, campanha, anuncio                             string
	dispositivo, navegador, sistema                             string
	largura, altura                                             int
	em                                                          time.Time
}

type capturaDeVisitas struct {
	mu          sync.Mutex
	pendentes   []visitaDoSite
	hora        time.Time
	naHora      int
	descartadas int
}

func (c *capturaDeVisitas) registrar(v visitaDoSite) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if hora := v.em.Truncate(time.Hour); hora.After(c.hora) {
		c.hora, c.naHora = hora, 0
	}
	if c.naHora >= visitasPorHora {
		c.descartadas++
		return
	}
	c.naHora++
	c.pendentes = append(c.pendentes, v)
}

func (c *capturaDeVisitas) retirar() ([]visitaDoSite, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lote, perdidas := c.pendentes, c.descartadas
	c.pendentes, c.descartadas = nil, 0
	return lote, perdidas
}

func pkDasVisitas(mes string) string { return dynamo.Global("VISITAS", mes) }

func (m *Modulo) gravarVisitas(ctx context.Context) {
	lote, perdidas := m.visitas.retirar()
	if perdidas > 0 {
		slog.WarnContext(ctx, "Campanhas: visitas do site descartadas (limite por hora)", "quantidade", perdidas)
	}
	for _, v := range lote {
		dia := v.em.In(fuso)
		// a chave leva o id do evento: o navegador que manda de novo não conta duas vezes
		item := chave(pkDasVisitas(dia.Format(formatoDeMes)), dia.Format(formatoDeDia)+"#"+v.id)
		for nome, valor := range map[string]string{"evento": v.evento, "visitante": v.visitante, "sessao": v.sessao,
			"caminho": v.caminho, "referencia": v.referencia, "detalhe": v.detalhe, "fonte": v.fonte, "midia": v.midia,
			"campanha": v.campanha, "anuncio": v.anuncio, "dispositivo": v.dispositivo, "navegador": v.navegador,
			"sistema": v.sistema} {
			if valor != "" {
				item[nome] = s(valor)
			}
		}
		item["em"], item["expiraEm"] = n(ms(v.em)), n(expira(v.em, retencaoDeVisitas))
		item["largura"], item["altura"] = n(int64(v.largura)), n(int64(v.altura))
		if _, err := m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item}); err != nil {
			slog.WarnContext(ctx, "Campanhas: visita do site descartada, falha ao gravar", "erro", err.Error())
		}
	}
}

type pedidoDeEventoDoSite struct {
	EventoID   string        `json:"eventoId" validate:"uuid" msg:"uuid:eventoId deve ser um UUID"`
	Evento     string        `json:"evento" validate:"naovazio,max=40" msg:"naovazio:evento é obrigatório|max:evento: no máximo 40 caracteres"`
	SessaoID   string        `json:"sessaoId" validate:"uuid" msg:"uuid:sessaoId deve ser um UUID"`
	Caminho    string        `json:"caminho" validate:"max=300" msg:"max:caminho: no máximo 300 caracteres"`
	Referencia string        `json:"referencia" validate:"max=2000" msg:"max:referencia: no máximo 2000 caracteres"`
	Detalhe    string        `json:"detalhe" validate:"max=60" msg:"max:detalhe: no máximo 60 caracteres"`
	Largura    int           `json:"largura" validate:"gte=0,lte=20000" msg:"gte,lte:largura inválida"`
	Altura     int           `json:"altura" validate:"gte=0,lte=20000" msg:"gte,lte:altura inválida"`
	Origem     *visita.Toque `json:"origem"`
	// Aceitou os cookies de medição. Falso = nada fica guardado no navegador.
	Aceitou bool `json:"aceitou"`
}

func (m *Modulo) registrarEventoDoSite(w http.ResponseWriter, r *http.Request) error {
	corpo, ok, err := m.telemetria(w, r)
	if err != nil || !ok {
		return err
	}
	var p pedidoDeEventoDoSite
	if err := lerJSONDe(corpo, &p); err != nil {
		return err
	}
	if !eventosDoSite[p.Evento] {
		return dadosInvalidos("evento desconhecido")
	}
	if !detalheDoEvento.MatchString(p.Detalhe) {
		return dadosInvalidos("detalhe inválido: use um código, sem dado pessoal")
	}
	agente := r.UserAgent()
	if agente == "" || robo.MatchString(agente) {
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	agora := m.relogio.Agora()
	toque := p.Origem.Limpo()
	if toque != nil {
		toque.Em = ms(agora)
	}
	var visitante visita.Visitante
	if p.Aceitou {
		visitante = visita.Registrar(w, visita.Ler(r), toque, m.cfg.CookieSeguro)
		if toque == nil {
			toque = visitante.Ultimo
		}
	} else {
		visita.Esquecer(w, r, m.cfg.CookieSeguro)
	}
	v := visitaDoSite{id: strings.ToLower(p.EventoID), evento: p.Evento, visitante: visitante.ID,
		sessao: strings.ToLower(p.SessaoID), caminho: rotaDoWebVital(p.Caminho), referencia: siteDeOrigem(p.Referencia),
		detalhe: p.Detalhe, largura: p.Largura, altura: p.Altura, em: agora}
	v.dispositivo, v.navegador, v.sistema = aparelho(agente)
	if toque != nil {
		v.fonte = fonteDaOrigem(Origem{Fonte: toque.Fonte, DaMeta: toque.Fbclid != "", DoGoogle: toque.Gclid != ""})
		v.midia, v.campanha, v.anuncio = toque.Midia, toque.Campanha, toque.Conteudo
	}
	m.visitas.registrar(v)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// siteDeOrigem é só o domínio de onde a pessoa veio (o endereço completo pode ter dado pessoal).
func siteDeOrigem(referencia string) string {
	u, err := url.Parse(strings.TrimSpace(referencia))
	if err != nil {
		return ""
	}
	return cortar(strings.ToLower(u.Hostname()), maximoDaReferencia)
}

// aparelho lê do user-agent o tipo do aparelho, o navegador (com o de dentro do Instagram e do Facebook) e o sistema.
func aparelho(agente string) (dispositivo, navegador, sistema string) {
	tem := func(partes ...string) bool {
		for _, p := range partes {
			if strings.Contains(agente, p) {
				return true
			}
		}
		return false
	}
	switch {
	case tem("iPad", "Tablet") || (tem("Android") && !tem("Mobile")):
		dispositivo = "tablet"
	case tem("Mobi", "iPhone"):
		dispositivo = "celular"
	default:
		dispositivo = "computador"
	}
	switch {
	case tem("Instagram"):
		navegador = "instagram"
	case tem("FBAN", "FBAV"):
		navegador = "facebook"
	case tem("Edg"):
		navegador = "edge"
	case tem("SamsungBrowser"):
		navegador = "samsung"
	case tem("Firefox", "FxiOS"):
		navegador = "firefox"
	case tem("Chrome", "CriOS"):
		navegador = "chrome"
	case tem("Safari"):
		navegador = "safari"
	default:
		navegador = "outro"
	}
	switch {
	case tem("iPhone", "iPad"):
		sistema = "ios"
	case tem("Android"):
		sistema = "android"
	case tem("Windows"):
		sistema = "windows"
	case tem("Mac OS"):
		sistema = "macos"
	case tem("Linux"):
		sistema = "linux"
	default:
		sistema = "outro"
	}
	return dispositivo, navegador, sistema
}

type visitasDaCampanha struct {
	Fonte    string `json:"fonte"`
	Midia    string `json:"midia"`
	Campanha string `json:"campanha"`
	Anuncio  string `json:"anuncio"`
	// Pessoas diferentes em cada passo (o visitante que aceitou os cookies; sem o aceite, a sessão).
	Visitantes       int `json:"visitantes"`
	RolaramMetade    int `json:"rolaramMetade"`
	ViramPlanos      int `json:"viramPlanos"`
	Clicaram         int `json:"clicaram"`
	AbriramCadastro  int `json:"abriramCadastro"`
	ComErroAoEnviar  int `json:"comErroAoEnviar"`
	pessoasPorEvento map[string]map[string]bool
}

// visitasDoPeriodo soma as visitas do site por link, de um dia (de = "" vale desde o começo) até outro.
func (m *Modulo) visitasDoPeriodo(ctx context.Context, de, ate string) ([]*visitasDaCampanha, error) {
	fim, err := time.ParseInLocation(formatoDeDia, ate, fuso)
	if err != nil {
		return nil, err
	}
	if minimo := fim.AddDate(0, 0, -retencaoDeVisitas).Format(formatoDeDia); de < minimo {
		de = minimo
	}
	grupos := map[string]*visitasDaCampanha{}
	lista := []*visitasDaCampanha{}
	mes, err := time.ParseInLocation(formatoDeMes, de[:len(formatoDeMes)], fuso)
	if err != nil {
		return nil, err
	}
	var itens []map[string]types.AttributeValue
	// quem aceita os cookies no meio da visita passa a ter visitante: a sessão inteira é dele
	visitanteDaSessao := map[string]string{}
	for ; !mes.After(fim); mes = mes.AddDate(0, 1, 0) {
		doMes, err := m.particao(ctx, pkDasVisitas(mes.Format(formatoDeMes)), de, ate+"#~")
		if err != nil {
			return nil, err
		}
		itens = append(itens, doMes...)
	}
	for _, item := range itens {
		if v := texto(item, "visitante"); v != "" {
			visitanteDaSessao[texto(item, "sessao")] = v
		}
	}
	for _, item := range itens {
		g := visitasDaCampanha{Fonte: texto(item, "fonte"), Midia: texto(item, "midia"),
			Campanha: texto(item, "campanha"), Anuncio: texto(item, "anuncio")}
		k := strings.ToLower(strings.Join([]string{g.Fonte, g.Midia, g.Campanha, g.Anuncio}, "\x00"))
		grupo := grupos[k]
		if grupo == nil {
			grupo = &g
			grupo.pessoasPorEvento = map[string]map[string]bool{}
			grupos[k] = grupo
			lista = append(lista, grupo)
		}
		pessoa := texto(item, "sessao")
		if v := visitanteDaSessao[pessoa]; v != "" {
			pessoa = v
		}
		grupo.contar(item, pessoa)
	}
	return lista, nil
}

func (g *visitasDaCampanha) contar(item map[string]types.AttributeValue, pessoa string) {
	primeiraVez := func(passo string) bool {
		if g.pessoasPorEvento[passo] == nil {
			g.pessoasPorEvento[passo] = map[string]bool{}
		}
		nova := !g.pessoasPorEvento[passo][pessoa]
		g.pessoasPorEvento[passo][pessoa] = true
		return nova
	}
	if primeiraVez("") {
		g.Visitantes++
	}
	evento := texto(item, "evento")
	if evento == eventoRolagem && texto(item, "detalhe") != "50" {
		return
	}
	if !primeiraVez(evento) {
		return
	}
	switch evento {
	case eventoRolagem:
		g.RolaramMetade++
	case eventoPlanos:
		g.ViramPlanos++
	case eventoCliqueNoCTA:
		g.Clicaram++
	case eventoAbriu:
		g.AbriramCadastro++
	case eventoErro:
		g.ComErroAoEnviar++
	}
}
