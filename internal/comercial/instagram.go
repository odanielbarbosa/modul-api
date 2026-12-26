package comercial

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// PerfilDoInstagram é um perfil que a busca sugeriu, com o que o buscador mostra dele. É só uma sugestão: nada aqui é
// guardado (os termos do Brave não deixam guardar os resultados); vai para o funil o perfil que a pessoa conferiu.
type PerfilDoInstagram struct {
	Usuario    string // sem o @
	Nome       string // vazio = o buscador só conhece o @
	Bio        string
	Seguidores int64  // zero = não apareceu
	Whatsapp   string // o celular que está na bio (55 + DDD + 9 dígitos)
	Telefone   string // o fixo que está na bio
}

// PaginaDePerfis da busca.
type PaginaDePerfis struct {
	Perfis  []PerfilDoInstagram
	TemMais bool
}

// BuscaDePerfis acha perfis do Instagram por um texto ("construtora Blumenau SC"). pagina começa em zero.
type BuscaDePerfis interface {
	Perfis(ctx context.Context, texto string, pagina int) (PaginaDePerfis, error)
}

// ---------------------------------------------------------------------------------------------------------------
// Brave Search API

const (
	urlPadraoDoBrave       = "https://api.search.brave.com/res/v1/web/search"
	tempoDaBuscaDePerfis   = 10 * time.Second
	resultadosPorPagina    = 20
	ultimaPaginaDePerfis   = 9 // o offset máximo do Brave
	tamanhoMaximoDoTermo   = 80
	respostaMaximaDoBrave  = 4 << 20
	segundosParaTentarMais = 10
)

// Brave é a BuscaDePerfis pela Brave Search API (web search com site:instagram.com). Não entra no Instagram: lê o que
// o buscador já tem indexado. Sem cache, porque os termos proíbem guardar os resultados.
type Brave struct {
	url, chave string
	http       *http.Client
}

// NovoBrave cria a busca; endereco vazio = o oficial.
func NovoBrave(endereco, chave string) *Brave {
	if strings.TrimSpace(endereco) == "" {
		endereco = urlPadraoDoBrave
	}
	return &Brave{url: endereco, chave: chave, http: &http.Client{Timeout: tempoDaBuscaDePerfis}}
}

var (
	errBuscaDePerfisForaDoAr = func() error {
		e := erros.Novo(erros.Indisponivel, prefixoDosCodigos+"INSTAGRAM_INDISPONIVEL",
			"A busca no Instagram não respondeu agora. Tente de novo em alguns segundos.")
		e.TentarDeNovoEm = segundosParaTentarMais
		return e
	}
	errBuscaDePerfisRecusada = func() error {
		return regra("INSTAGRAM_RECUSADO",
			"O buscador recusou a chave ou o crédito do mês acabou. Confira a conta da Brave Search API.")
	}
)

// Perfis busca uma página.
func (b *Brave) Perfis(ctx context.Context, texto string, pagina int) (PaginaDePerfis, error) {
	q := url.Values{}
	q.Set("q", "site:instagram.com "+texto)
	q.Set("country", "BR")
	q.Set("search_lang", "pt-br")
	q.Set("count", strconv.Itoa(resultadosPorPagina))
	q.Set("offset", strconv.Itoa(pagina))
	q.Set("result_filter", "web")
	q.Set("text_decorations", "false")
	q.Set("spellcheck", "false") // "Palavesini" viraria "palavecino"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.url+"?"+q.Encode(), nil)
	if err != nil {
		return PaginaDePerfis{}, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", b.chave)
	resp, err := b.http.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "busca de perfis (Brave) fora do alcance", "erro", err.Error())
		return PaginaDePerfis{}, errBuscaDePerfisForaDoAr()
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		slog.WarnContext(ctx, "busca de perfis (Brave) respondeu erro", "status", resp.StatusCode)
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusUnprocessableEntity:
			return PaginaDePerfis{}, errBuscaDePerfisRecusada()
		}
		return PaginaDePerfis{}, errBuscaDePerfisForaDoAr()
	}
	var corpo struct {
		Query struct {
			TemMais bool `json:"more_results_available"`
		} `json:"query"`
		Web struct {
			Results []resultadoDoBuscador `json:"results"`
		} `json:"web"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, respostaMaximaDoBrave)).Decode(&corpo); err != nil {
		slog.WarnContext(ctx, "busca de perfis (Brave) fora do formato", "erro", err.Error())
		return PaginaDePerfis{}, errBuscaDePerfisForaDoAr()
	}
	return PaginaDePerfis{Perfis: perfisDe(corpo.Web.Results),
		TemMais: corpo.Query.TemMais && pagina < ultimaPaginaDePerfis}, nil
}

type resultadoDoBuscador struct {
	Titulo    string `json:"title"`
	URL       string `json:"url"`
	Descricao string `json:"description"`
}

var (
	// "MayBelly Incorporadora (@maybellyincorporadora) • Instagram photos and videos"
	tituloDoPerfil = regexp.MustCompile(`^(.*?)\s*\(@([A-Za-z0-9._]{1,30})\)`)
	// "5,798 Followers, ...", "23K followers", "12,3 mil seguidores"
	seguidoresDoPerfil = regexp.MustCompile(`(?i)([\d.,]+)\s?(k|mil|mi|m)?\s+(?:followers|seguidores)`)
	// ... on Instagram: "a bio"
	bioDoPerfil   = regexp.MustCompile(`(?is)(?:on|no) Instagram:\s*["“](.*?)["”]?\s*$`)
	telefoneNaBio = regexp.MustCompile(
		`(?:^|\D)(?:\+?55[\s.-]*)?\(?0?([1-9][1-9])\)?[\s.-]*((?:9[\s.-]*)?\d{4})[\s.-]*(\d{4})(?:\D|$)`)
	marcacaoHTML = regexp.MustCompile(`<[^>]*>`)
)

// naoSaoPerfis são os primeiros pedaços do endereço que o Instagram usa para outra coisa.
var naoSaoPerfis = map[string]bool{"p": true, "reel": true, "reels": true, "tv": true, "explore": true, "stories": true,
	"accounts": true, "about": true, "legal": true, "popular": true, "directory": true, "web": true, "developer": true}

// perfisDe junta os resultados por perfil, na ordem do buscador: posts e reels de um perfil contam para ele.
func perfisDe(resultados []resultadoDoBuscador) []PerfilDoInstagram {
	perfis := []PerfilDoInstagram{}
	posicao := map[string]int{}
	for _, r := range resultados {
		p, ok := perfilDoResultado(r)
		if !ok {
			continue
		}
		i, repetido := posicao[p.Usuario]
		if !repetido {
			posicao[p.Usuario] = len(perfis)
			perfis = append(perfis, p)
			continue
		}
		atual := &perfis[i]
		if atual.Nome == "" {
			atual.Nome = p.Nome
		}
		if atual.Seguidores == 0 {
			atual.Seguidores = p.Seguidores
		}
		if atual.Bio == "" {
			atual.Bio, atual.Whatsapp, atual.Telefone = p.Bio, p.Whatsapp, p.Telefone
		}
	}
	return perfis
}

func perfilDoResultado(r resultadoDoBuscador) (PerfilDoInstagram, bool) {
	u, err := url.Parse(r.URL)
	if err != nil {
		return PerfilDoInstagram{}, false
	}
	switch strings.ToLower(u.Hostname()) {
	case "instagram.com", "www.instagram.com", "m.instagram.com":
	default:
		return PerfilDoInstagram{}, false
	}
	partes := strings.Split(strings.Trim(u.Path, "/"), "/")
	usuario := strings.ToLower(partes[0])
	if naoSaoPerfis[usuario] || !usuarioDoInstagram.MatchString(usuario) {
		return PerfilDoInstagram{}, false
	}
	p := PerfilDoInstagram{Usuario: usuario}
	if g := tituloDoPerfil.FindStringSubmatch(textoLimpo(r.Titulo)); g != nil && strings.EqualFold(g[2], usuario) {
		p.Nome = strings.TrimSpace(g[1])
	}
	descricao := textoLimpo(r.Descricao)
	if g := seguidoresDoPerfil.FindStringSubmatch(descricao); g != nil {
		p.Seguidores = quantos(g[1], g[2])
	}
	// Num post, o texto entre aspas é a legenda, não a bio.
	if len(partes) == 1 {
		if g := bioDoPerfil.FindStringSubmatch(descricao); g != nil {
			p.Bio = strings.TrimSpace(g[1])
			p.Whatsapp, p.Telefone = telefonesDaBio(p.Bio)
		}
	}
	return p, true
}

func textoLimpo(s string) string {
	return strings.TrimSpace(html.UnescapeString(marcacaoHTML.ReplaceAllString(s, "")))
}

// quantos: ("5,798", "") → 5798; ("23", "K") → 23000; ("12,3", "mil") → 12300.
func quantos(numero, escala string) int64 {
	vezes := 0.0
	switch strings.ToLower(escala) {
	case "k", "mil":
		vezes = 1e3
	case "m", "mi":
		vezes = 1e6
	default:
		v, _ := strconv.ParseInt(somenteDigitos(numero), 10, 64)
		return v
	}
	v, _ := strconv.ParseFloat(strings.ReplaceAll(numero, ",", "."), 64)
	return int64(v*vezes + 0.5)
}

// telefonesDaBio: o primeiro celular (para o WhatsApp) e o primeiro fixo.
func telefonesDaBio(bio string) (whatsapp, fixo string) {
	for resto := bio; ; {
		g := telefoneNaBio.FindStringSubmatchIndex(resto)
		if g == nil {
			return whatsapp, fixo
		}
		numero := somenteDigitos(resto[g[2]:g[3]] + resto[g[4]:g[5]] + resto[g[6]:g[7]])
		if c := celularDe(numero); c != "" {
			if whatsapp == "" {
				whatsapp = c
			}
		} else if fixo == "" {
			fixo = telefone(numero)
		}
		resto = resto[g[7]:]
	}
}

// PerfisDeExemplo é a busca sem rede (MODUL_COMERCIAL_FONTE=exemplo): perfis fictícios, em 2 páginas.
type PerfisDeExemplo struct{}

// Perfis devolve a página do exemplo.
func (PerfisDeExemplo) Perfis(_ context.Context, texto string, pagina int) (PaginaDePerfis, error) {
	r := PaginaDePerfis{Perfis: []PerfilDoInstagram{}, TemMais: pagina == 0}
	if pagina > 1 {
		return r, nil
	}
	for i := range 5 {
		n := strconv.Itoa(pagina*5 + i + 1)
		p := PerfilDoInstagram{Usuario: "exemplo.obras" + n, Nome: "Exemplo Obras " + n, Seguidores: int64(100 * (i + 1)),
			Bio: "Perfil fictício para " + texto}
		if i%2 == 0 {
			p.Whatsapp = "554799990000" + strconv.Itoa(i)
		}
		r.Perfis = append(r.Perfis, p)
	}
	return r, nil
}

// ---------------------------------------------------------------------------------------------------------------
// A rota

type respostaDosPerfis struct {
	Perfis []perfilEncontrado `json:"perfis"`
	// ProximaPagina nula = acabou.
	ProximaPagina *int `json:"proximaPagina"`
	// BuscasRestantes hoje (cada página é uma busca paga).
	BuscasRestantes int `json:"buscasRestantes"`
}

type perfilEncontrado struct {
	Usuario    string  `json:"usuario"`
	Nome       *string `json:"nome"`
	Bio        *string `json:"bio"`
	Seguidores *int64  `json:"seguidores"`
	Whatsapp   *string `json:"whatsapp"`
	Telefone   *string `json:"telefone"`
	LeadID     *string `json:"leadId"`
}

// buscarNoInstagram (GET /instagram?termo=&uf=&municipio=&pagina=) acha perfis por ramo e cidade ("construtora",
// Blumenau) ou pelo nome de uma empresa. Cada página custa uma busca paga: o teto é diário, e a busca que falhou não
// conta. Sem a chave do buscador, 404 COMERCIAL.INSTAGRAM_NAO_CONFIGURADO.
func (m *Modulo) buscarNoInstagram(w http.ResponseWriter, r *http.Request) error {
	if m.perfis == nil {
		return naoEncontrado("INSTAGRAM_NAO_CONFIGURADO",
			"A busca no Instagram ainda não está ligada: defina MODUL_COMERCIAL_BRAVE_CHAVE no servidor.")
	}
	q := lerConsulta(r)
	municipio, pagina := q.inteiro("municipio"), q.inteiro("pagina")
	if q.err != nil {
		return q.err
	}
	texto, err := textoDaBuscaDePerfis(q.texto("termo"), q.texto("uf"), municipio)
	if err != nil {
		return err
	}
	numero := 0
	if pagina != nil {
		numero = *pagina
	}
	if numero < 0 || numero > ultimaPaginaDePerfis {
		return dadosInvalidos("Página inválida.")
	}
	ctx, e, hoje := r.Context(), empresa(r), m.hoje()
	feitas, err := m.contarBuscaDePerfis(ctx, e, hoje)
	if err != nil {
		return err
	}
	achados, err := m.perfis.Perfis(ctx, texto, numero)
	if err != nil {
		// Mesmo que o navegador tenha desistido, a busca que não veio volta para a cota.
		if erroAoDevolver := m.devolverBuscaDePerfis(context.WithoutCancel(ctx), e, hoje); erroAoDevolver != nil {
			slog.WarnContext(ctx, "cota da busca no Instagram não devolvida", "erro", erroAoDevolver.Error())
		}
		return err
	}
	todos, err := m.todosOsLeads(ctx, e)
	if err != nil {
		return err
	}
	jaLeads := map[string]string{}
	for _, l := range todos {
		if l.Instagram != "" {
			jaLeads[l.Instagram] = l.ID
		}
	}
	resposta := respostaDosPerfis{Perfis: make([]perfilEncontrado, 0, len(achados.Perfis)),
		BuscasRestantes: max(0, m.cfg.BuscasNoInstagramPorDia-feitas)}
	if achados.TemMais {
		proxima := numero + 1
		resposta.ProximaPagina = &proxima
	}
	for _, p := range achados.Perfis {
		item := perfilEncontrado{Usuario: p.Usuario, Nome: nulo(p.Nome), Bio: nulo(p.Bio), Whatsapp: nulo(p.Whatsapp),
			Telefone: nulo(p.Telefone), LeadID: nulo(jaLeads[p.Usuario])}
		if p.Seguidores > 0 {
			item.Seguidores = &p.Seguidores
		}
		resposta.Perfis = append(resposta.Perfis, item)
	}
	w.Header().Set("Cache-Control", "no-store")
	return web.JSON(w, http.StatusOK, resposta)
}

// textoDaBuscaDePerfis monta "construtora Blumenau SC"; do termo ficam só letras, números, &, ponto, apóstrofo e hífen
// no meio da palavra (aspas, dois-pontos e o "-" na frente são operadores do buscador).
func textoDaBuscaDePerfis(termo, uf string, municipio *int) (string, error) {
	limpo := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("&.'-", r) {
			return r
		}
		return ' '
	}, termo)
	palavras := []string{}
	for _, p := range strings.Fields(limpo) {
		if p = strings.Trim(p, "&.'-"); p != "" {
			palavras = append(palavras, p)
		}
	}
	if len(palavras) == 0 {
		return "", dadosInvalidos("Escreva o que procurar, como construtora ou o nome da empresa.")
	}
	limpo = strings.Join(palavras, " ")
	if tamanho(limpo) > tamanhoMaximoDoTermo {
		return "", dadosInvalidos("Use até " + strconv.Itoa(tamanhoMaximoDoTermo) + " caracteres na busca.")
	}
	cat := catalogo()
	uf = strings.ToUpper(strings.TrimSpace(uf))
	if uf == "" {
		return "", dadosInvalidos("Escolha o estado.")
	}
	if len(cat.municipiosDaUF[uf]) == 0 {
		return "", dadosInvalidos("Estado desconhecido: " + uf + ".")
	}
	if municipio == nil {
		return limpo + " " + uf, nil
	}
	mun, ok := cat.municipioIBGE[*municipio]
	if !ok || mun.UF != uf {
		return "", dadosInvalidos("O município " + strconv.Itoa(*municipio) + " não é de " + uf + ".")
	}
	return limpo + " " + mun.Nome + " " + uf, nil
}

// contarBuscaDePerfis reserva uma busca do dia (numa gravação só, então cliques ao mesmo tempo não passam do teto) e
// devolve quantas já foram; acabou → 422 COMERCIAL.COTA_ESGOTADA.
func (m *Modulo) contarBuscaDePerfis(ctx context.Context, e tenant.EmpresaID, dia Data) (int, error) {
	teto := m.cfg.BuscasNoInstagramPorDia
	out, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:           aws.String(m.tabela),
		Key:                 m.chave(e, skUso(dia)),
		UpdateExpression:    aws.String("ADD buscasNoInstagram :um SET " + dynamo.ExpiraEm + " = :expira"),
		ConditionExpression: aws.String("attribute_not_exists(buscasNoInstagram) OR buscasNoInstagram < :teto"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":um": n(1), ":teto": n(int64(teto)), ":expira": n(dia.MaisDias(diasDeUso + 1).t.Unix()),
		},
		ReturnValues: types.ReturnValueUpdatedNew,
	})
	var cheio *types.ConditionalCheckFailedException
	if errors.As(err, &cheio) {
		return 0, regra("COTA_ESGOTADA", "As "+strconv.Itoa(teto)+
			" buscas no Instagram de hoje acabaram (cada uma é paga). Amanhã renova.")
	}
	if err != nil {
		return 0, err
	}
	feitas := 0
	if v, ok := out.Attributes["buscasNoInstagram"].(*types.AttributeValueMemberN); ok {
		feitas, _ = strconv.Atoi(v.Value)
	}
	return feitas, nil
}

func (m *Modulo) devolverBuscaDePerfis(ctx context.Context, e tenant.EmpresaID, dia Data) error {
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:                 aws.String(m.tabela),
		Key:                       m.chave(e, skUso(dia)),
		UpdateExpression:          aws.String("ADD buscasNoInstagram :menos"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":menos": n(-1)},
	})
	return err
}
