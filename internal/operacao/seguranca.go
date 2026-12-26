package operacao

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Eventos de segurança (EventoDeSeguranca, CapturaDeEventosDeSeguranca e o repositório do Java): contagens por hora,
// tipo, código, IP, e-mail (mascarado) e rota (método + padrão, sem ids), com teto de linhas novas por hora; o login
// falho de um e-mail de membro conta também na partição da empresa (tela "Acessos" da Atividade).

// Tipos de evento, na ordem do Java.
var tiposDeEvento = []string{"LOGIN_FALHO", "NAO_AUTENTICADO", "ACESSO_NEGADO", "LIMITE_EXCEDIDO"}

const (
	excedente           = "(excedente)"
	retencaoDeSeguranca = 90
	maisFrequentes      = 10
)

type chaveDeSeguranca struct {
	hora                          time.Time
	tipo, codigo, ip, email, rota string
}

type chaveDeLoginFalho struct {
	hora               time.Time
	empresa, ip, email string
}

var (
	padraoDeUUID   = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	padraoDeNumero = regexp.MustCompile(`^\d+$`)
	padraoDeToken  = regexp.MustCompile(`^[A-Za-z0-9_.~-]{16,}$`)
)

// semIdentificadores troca por {id} os pedaços do caminho que são UUID, número ou token (16+ caracteres com dígito).
func semIdentificadores(rota string) string {
	partes := strings.Split(rota, "/")
	for i, parte := range partes {
		if i > 0 && (padraoDeUUID.MatchString(parte) || padraoDeNumero.MatchString(parte) ||
			(padraoDeToken.MatchString(parte) && strings.ContainsAny(parte, "0123456789"))) {
			partes[i] = "{id}"
		}
	}
	return strings.Join(partes, "/")
}

func novaChaveDeSeguranca(agora time.Time, tipo, codigo, ip, email, rota string) chaveDeSeguranca {
	return chaveDeSeguranca{hora: agora.UTC().Truncate(time.Hour), tipo: cortar(tipo, 30), codigo: cortar(codigo, 100),
		ip: cortar(ip, 64), email: cortar(email, 200), rota: cortar(semIdentificadores(rota), 200)}
}

type capturaDeSeguranca struct {
	mu            sync.Mutex
	contagens     map[chaveDeSeguranca]int64
	logins        map[chaveDeLoginFalho]int64
	descartados   int64
	noExcedente   int64
	horaDasChaves time.Time
	chavesDaHora  map[chaveDeSeguranca]bool
	excluidas     *empresasExcluidas
}

func novaCapturaDeSeguranca(excluidas *empresasExcluidas) *capturaDeSeguranca {
	return &capturaDeSeguranca{contagens: map[chaveDeSeguranca]int64{}, logins: map[chaveDeLoginFalho]int64{},
		chavesDaHora: map[chaveDeSeguranca]bool{}, excluidas: excluidas}
}

// registrar conta um evento. rota = "MÉTODO /padrão"; email já mascarado; empresa só no login falho de um membro.
func (c *capturaDeSeguranca) registrar(agora time.Time, tipo, codigo, ip, email, rota, empresa string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	k := novaChaveDeSeguranca(agora, tipo, codigo, ip, email, rota)
	if k.hora.After(c.horaDasChaves) {
		c.horaDasChaves, c.chavesDaHora = k.hora, map[chaveDeSeguranca]bool{}
	}
	if !c.chavesDaHora[k] {
		if len(c.chavesDaHora) < novasLinhasDeSegurancaPorHora {
			c.chavesDaHora[k] = true
		} else {
			c.noExcedente++
			k = novaChaveDeSeguranca(k.hora, k.tipo, k.codigo, excedente, "", excedente)
		}
	}
	if _, existe := c.contagens[k]; !existe && len(c.contagens) >= limiteDeChaves {
		c.descartados++
		return
	}
	c.contagens[k]++
	if tipo == "LOGIN_FALHO" && empresa != "" {
		l := chaveDeLoginFalho{hora: k.hora, empresa: empresa, ip: k.ip, email: k.email}
		if _, existe := c.logins[l]; !existe && len(c.logins) >= limiteDeChaves {
			c.descartados++
			return
		}
		c.logins[l]++
	}
}

func (c *capturaDeSeguranca) retirar() (map[chaveDeSeguranca]int64, map[chaveDeLoginFalho]int64, int64, int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	contagens, logins, perdidos, excedentes := c.contagens, c.logins, c.descartados, c.noExcedente
	c.contagens, c.logins, c.descartados, c.noExcedente = map[chaveDeSeguranca]int64{}, map[chaveDeLoginFalho]int64{}, 0, 0
	return contagens, logins, perdidos, excedentes
}

func (k chaveDeSeguranca) sk() string {
	return chaveDeHora(k.hora) + "#" + k.tipo + "#" + k.codigo + "#" + k.ip + "#" + k.email + "#" + k.rota
}

// gravarSeguranca soma as contagens em memória no banco.
func (m *Modulo) gravarSeguranca(ctx context.Context) {
	contagens, logins, perdidos, excedentes := m.seguranca.retirar()
	if perdidos > 0 {
		slog.WarnContext(ctx, "Console de Operação: evento(s) de segurança descartado(s) (limite de chaves em memória)",
			"quantidade", perdidos)
	}
	if excedentes > 0 {
		slog.WarnContext(ctx, "Console de Operação: teto de linha(s) de segurança por hora atingido, evento(s) "+
			"contado(s) no excedente", "teto", novasLinhasDeSegurancaPorHora, "quantidade", excedentes)
	}
	for k, q := range contagens {
		_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
			TableName:        aws.String(m.tabela),
			Key:              chave(dynamo.Global("SEG", chaveDeDiaUTC(k.hora)), k.sk()),
			UpdateExpression: aws.String("ADD quantidade :q SET hora = :hora, tipo = :tipo, codigo = :codigo, ip = :ip, email = :email, rota = :rota, expiraEm = :expira"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":q": n(q), ":hora": n(ms(k.hora)),
				":tipo": s(k.tipo), ":codigo": s(k.codigo), ":ip": s(k.ip), ":email": s(k.email), ":rota": s(k.rota),
				":expira": n(expira(k.hora, retencaoDeSeguranca))},
		})
		if err != nil {
			slog.WarnContext(ctx, "Console de Operação: contagem de eventos de segurança descartada, falha ao gravar",
				"erro", err.Error())
		}
	}
	for k, q := range logins {
		if m.excluidas.contem(k.empresa) {
			continue
		}
		id, err := uuid.Parse(k.empresa)
		if err != nil {
			continue
		}
		_, err = m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String(m.tabela),
			Key: chave(dynamo.DaEmpresa(tenant.DaRotina(id)),
				"LOGINFALHO#"+chaveDeHora(k.hora)+"#"+k.ip+"#"+k.email),
			UpdateExpression: aws.String("ADD quantidade :q SET hora = :hora, ip = :ip, email = :email, expiraEm = :expira"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":q": n(q), ":hora": n(ms(k.hora)),
				":ip": s(k.ip), ":email": s(k.email), ":expira": n(expira(k.hora, retencaoDeSeguranca))},
		})
		if err != nil {
			slog.WarnContext(ctx, "Console de Operação: contagem de logins falhos por empresa descartada, falha ao gravar",
				"erro", err.Error())
		}
	}
}

type linhaDeSeguranca struct {
	hora                  time.Time
	tipo, ip, email, rota string
	quantidade            int64
}

// eventosEntre lê as linhas de [inicio, fim).
func (m *Modulo) eventosEntre(ctx context.Context, inicio, fim time.Time) ([]linhaDeSeguranca, error) {
	var linhas []linhaDeSeguranca
	for _, dia := range diasUTC(inicio, fim) {
		itens, err := m.particao(ctx, dynamo.Global("SEG", dia), "", "")
		if err != nil {
			return nil, err
		}
		for _, item := range itens {
			hora := deMs(numero(item, "hora"))
			if hora.Before(inicio) || !hora.Before(fim) {
				continue
			}
			linhas = append(linhas, linhaDeSeguranca{hora: hora, tipo: texto(item, "tipo"), ip: texto(item, "ip"),
				email: texto(item, "email"), rota: texto(item, "rota"), quantidade: numero(item, "quantidade")})
		}
	}
	return linhas, nil
}

type contagem struct {
	Valor      string `json:"valor"`
	Quantidade int64  `json:"quantidade"`
}

// contar soma por valor (vazio fora), em ordem de quantidade desc e valor; limite 0 = todos.
func contar(linhas []linhaDeSeguranca, valor func(linhaDeSeguranca) string, limite int) []contagem {
	somas := map[string]int64{}
	for _, l := range linhas {
		if v := valor(l); v != "" {
			somas[v] += l.quantidade
		}
	}
	lista := make([]contagem, 0, len(somas))
	for v, q := range somas {
		lista = append(lista, contagem{Valor: v, Quantidade: q})
	}
	sort.Slice(lista, func(i, j int) bool {
		if lista[i].Quantidade != lista[j].Quantidade {
			return lista[i].Quantidade > lista[j].Quantidade
		}
		return lista[i].Valor < lista[j].Valor
	})
	if limite > 0 && len(lista) > limite {
		lista = lista[:limite]
	}
	return lista
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/seguranca

type respostaDeSeguranca struct {
	Periodo       string             `json:"periodo"`
	Granularidade string             `json:"granularidade"`
	Inicio        *Instante          `json:"inicio"`
	Fim           *Instante          `json:"fim"`
	TotaisPorTipo []contagem         `json:"totaisPorTipo"`
	Serie         []pontoDeSeguranca `json:"serie"`
	IPs           []contagem         `json:"ips"`
	Emails        []contagem         `json:"emails"`
	Rotas         []contagem         `json:"rotas"`
}

type pontoDeSeguranca struct {
	Inicio     *Instante `json:"inicio"`
	Tipo       string    `json:"tipo"`
	Quantidade int64     `json:"quantidade"`
}

func (m *Modulo) painelDeSeguranca(w http.ResponseWriter, r *http.Request) error {
	p, err := lerPeriodo(r.URL.Query().Get("periodo"), periodoDeUmDia)
	if err != nil {
		return err
	}
	g := p.granularidade
	if g < porHora {
		g = porHora
	}
	i := cobrindo(m.relogio.Agora(), p.duracao, g)
	linhas, err := m.eventosEntre(r.Context(), i.inicio, i.fim)
	if err != nil {
		return err
	}
	lidos := map[time.Time]map[string]int64{}
	for _, l := range linhas {
		b := g.balde(l.hora)
		if lidos[b] == nil {
			lidos[b] = map[string]int64{}
		}
		lidos[b][l.tipo] += l.quantidade
	}
	serie := []pontoDeSeguranca{}
	for _, b := range i.baldes() {
		for _, tipo := range tiposDeEvento {
			serie = append(serie, pontoDeSeguranca{Inicio: instante(b), Tipo: tipo, Quantidade: lidos[b][tipo]})
		}
	}
	return web.JSON(w, http.StatusOK, respostaDeSeguranca{Periodo: p.codigo, Granularidade: g.String(),
		Inicio: instante(i.inicio), Fim: instante(i.fim),
		TotaisPorTipo: contar(linhas, func(l linhaDeSeguranca) string { return l.tipo }, 0), Serie: serie,
		IPs:    contar(linhas, func(l linhaDeSeguranca) string { return l.ip }, maisFrequentes),
		Emails: contar(linhas, func(l linhaDeSeguranca) string { return l.email }, maisFrequentes),
		Rotas:  contar(linhas, func(l linhaDeSeguranca) string { return l.rota }, maisFrequentes)})
}

// ---------------------------------------------------------------------------------------------------------------
// Eventos tirados da requisição concluída (no Java, cada filtro/handler registrava o seu)

// Anotações do login (as constantes plataforma.AnotacaoLoginFalho e AnotacaoEmpresaDoLogin; o operacao não importa
// o plataforma).
const (
	anotacaoLoginFalho     = "loginFalho"
	anotacaoEmpresaDoLogin = "loginEmpresa"
	// o desafio do MFA do operador não é login falho; o código errado é.
	codigoMFANecessario = "IDENTIDADE_ACESSO.MFA_NECESSARIO"
	codigoMFAInvalido   = "IDENTIDADE_ACESSO.MFA_CODIGO_INVALIDO"
)

// eventoDaRequisicao diz que evento de segurança a requisição gerou (tipo vazio = nenhum):
//   - POST /auth/login (e /auth/login/comercial) com o login recusado → LOGIN_FALHO (e-mail digitado, mascarado; empresa da conta);
//   - POST /auth/google recusado (fora validação e limite) → LOGIN_FALHO;
//   - POST /auth/mfa com o código errado → LOGIN_FALHO (a senha estava certa: vale olhar);
//   - POST /auth/refresh com sessão reutilizada → NAO_AUTENTICADO;
//   - 401 fora de /auth → NAO_AUTENTICADO; 403 → ACESSO_NEGADO;
//   - 429 → LIMITE_EXCEDIDO, menos o da telemetria do navegador (Web Vitals e CSP).
func eventoDaRequisicao(med web.Medida) (tipo, email, empresa string) {
	caminho := med.Caminho
	switch {
	case med.Metodo == http.MethodPost && (caminho == "/auth/login" || caminho == "/auth/login/comercial") &&
		med.Anotacoes[anotacaoLoginFalho] != "":
		return "LOGIN_FALHO", mascararEmail(med.Anotacoes[anotacaoLoginFalho]), med.Anotacoes[anotacaoEmpresaDoLogin]
	case med.Metodo == http.MethodPost && caminho == "/auth/google" && med.Status >= 400 &&
		med.Status != http.StatusTooManyRequests && med.Codigo != "COMUM.DADOS_INVALIDOS" &&
		med.Codigo != "COMUM.REQUISICAO_INVALIDA" && med.Codigo != codigoMFANecessario && med.Status < 500:
		return "LOGIN_FALHO", "", ""
	case med.Metodo == http.MethodPost && caminho == "/auth/mfa" && med.Codigo == codigoMFAInvalido:
		return "LOGIN_FALHO", "", ""
	case med.Status == http.StatusTooManyRequests:
		if med.Metodo == http.MethodPost && (caminho == rotaWebVitals || caminho == rotaCsp) {
			return "", "", ""
		}
		return "LIMITE_EXCEDIDO", "", ""
	case med.Status == http.StatusUnauthorized:
		if strings.HasPrefix(caminho, "/auth/") {
			if med.Codigo == "IDENTIDADE_ACESSO.SESSAO_REUTILIZADA" {
				return "NAO_AUTENTICADO", "", ""
			}
			return "", "", ""
		}
		return "NAO_AUTENTICADO", "", ""
	case med.Status == http.StatusForbidden:
		return "ACESSO_NEGADO", "", ""
	}
	return "", "", ""
}
