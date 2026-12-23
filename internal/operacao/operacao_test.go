package operacao

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/email"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

type plataformaFalsa struct {
	mu         sync.Mutex
	empresas   []Empresa
	usuarios   map[string][]Usuario
	operadores []Usuario
}

func (p *plataformaFalsa) Empresas(context.Context) ([]Empresa, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Empresa(nil), p.empresas...), nil
}

func (p *plataformaFalsa) Usuarios(_ context.Context, e tenant.EmpresaID) ([]Usuario, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.usuarios[e.String()], nil
}

func (p *plataformaFalsa) Operadores(context.Context) ([]Usuario, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Usuario(nil), p.operadores...), nil
}

type licencasFalsas map[string]bool

func (l licencasFalsas) EmpresaTemAcessoAoModulo(_ context.Context, e tenant.EmpresaID, modulo string) (bool, error) {
	return l[e.String()+"/"+modulo], nil
}

type assistenteFalso []UsoDoAssistente

func (a assistenteFalso) UsoEntre(_ context.Context, de, ate string) ([]UsoDoAssistente, error) {
	var lista []UsoDoAssistente
	for _, u := range a {
		if u.Dia >= de && u.Dia <= ate {
			lista = append(lista, u)
		}
	}
	return lista, nil
}

func (assistenteFalso) Precos() PrecosDoAssistente {
	return PrecosDoAssistente{Modelo: "gemini-2.5-flash", EntradaPorMilhaoUSD: "0.30", SaidaPorMilhaoUSD: "2.50",
		CotacaoDolar: "5.50"}
}

type cobrancaFalsa map[string]int64

func (c cobrancaFalsa) Recebido(_ context.Context, e tenant.EmpresaID) (int64, error) {
	return c[e.String()], nil
}

type sondaFalsa struct {
	mu sync.Mutex
	s  saude
}

func (f *sondaFalsa) medir(context.Context) saude {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.s
}

type ambiente struct {
	t          *testing.T
	h          http.Handler
	m          *Modulo
	relogio    *relogio.Fixo
	fila       *fila.Fila
	plataforma *plataformaFalsa
	sonda      *sondaFalsa
	emissor    *auth.Emissor
	operador   string // OPERACAO_VISUALIZAR, OPERACAO_EDITAR e GESTAO_DO_NEGOCIO_VISUALIZAR
	leitor     string // só OPERACAO_VISUALIZAR
	membro     string // de uma empresa, com os acessos do operador
	empresa    uuid.UUID
}

const tokenDeBackup = "segredo-do-backup"

func montar(t *testing.T, cfg Config) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) // 9h em São Paulo
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), 1000*24*time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	d := app.NovasDeps(c, r, emissor)
	a := &ambiente{t: t, relogio: r, fila: d.Fila, emissor: emissor, empresa: uuid.New(),
		plataforma: &plataformaFalsa{usuarios: map[string][]Usuario{}, operadores: []Usuario{
			{Email: "Ops@Modul.com.br", Ativo: true, Acessos: []string{acessoVisualizar, acessoEditar}},
			{Email: "inativo@modul.com.br", Ativo: false, Acessos: []string{acessoEditar}},
			{Email: "leitor@modul.com.br", Ativo: true, Acessos: []string{acessoVisualizar}},
		}},
		sonda: &sondaFalsa{s: saude{app: statusUp, banco: statusUp, disco: statusUp, livre: ptr(int64(60 << 30)),
			total: ptr(int64(100 << 30))}}}
	m := Novo(Deps{Dynamo: c, Relogio: r, Fila: d.Fila, Travas: d.Travas, Limites: d.Limites,
		Cobranca: cobrancaFalsa{a.empresa.String(): 16990}, Plataforma: a.plataforma, Licencas: licencasFalsas{a.empresa.String() + "/FINANCEIRO": true},
		Assistente: assistenteFalso{
			{EmpresaID: a.empresa.String(), Dia: "2026-12-07", Pedidos: 3, TokensEntrada: 1_000_000, TokensSaida: 10_000},
			{EmpresaID: "0f000000-0000-4000-8000-000000000000", Dia: "2026-12-01", Pedidos: 1, TokensEntrada: 5,
				TokensSaida: 5},
		}}, cfg)
	m.saude = a.sonda
	a.m = m
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}, AoMedir: m.Medir}, m)
	todos := []string{acessoVisualizar, acessoEditar, acessoGestaoVisualizar}
	a.operador = a.token(uuid.Nil, todos)
	a.leitor = a.token(uuid.Nil, []string{acessoVisualizar})
	a.membro = a.token(a.empresa, todos)
	return a
}

func ptr[T any](v T) *T { return &v }

func (a *ambiente) token(empresa uuid.UUID, acessos []string) string {
	a.t.Helper()
	tok, err := a.emissor.Emitir(auth.DadosDoToken{UsuarioID: uuid.New(), EmpresaID: empresa, Acessos: acessos})
	if err != nil {
		a.t.Fatal(err)
	}
	return tok.Token
}

func (a *ambiente) chamarCom(token, metodo, caminho, corpo string, cabecalhos map[string]string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	if corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if metodo == http.MethodPost || metodo == http.MethodPut {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range cabecalhos {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func (a *ambiente) ok(status int, token, metodo, caminho, corpo string, destino any) *httptest.ResponseRecorder {
	a.t.Helper()
	rec := a.chamarCom(token, metodo, caminho, corpo, nil)
	if rec.Code != status {
		a.t.Fatalf("%s %s: esperava %d, veio %d %s", metodo, caminho, status, rec.Code, rec.Body.String())
	}
	if destino != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), destino); err != nil {
			a.t.Fatalf("%s %s: %v", metodo, caminho, err)
		}
	}
	return rec
}

func (a *ambiente) erro(status int, codigo, token, metodo, caminho, corpo string) erros.Problema {
	a.t.Helper()
	return a.erroCom(status, codigo, a.chamarCom(token, metodo, caminho, corpo, nil))
}

func (a *ambiente) erroCom(status int, codigo string, rec *httptest.ResponseRecorder) erros.Problema {
	a.t.Helper()
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != status || p.Codigo != codigo {
		a.t.Fatalf("esperava %d %s, veio %d %s", status, codigo, rec.Code, rec.Body.String())
	}
	return p
}

// contem confere trechos do JSON cru (a forma exata do Java: nulos, ".0" nos percentuais, instantes).
func contem(t *testing.T, corpo string, trechos ...string) {
	t.Helper()
	for _, trecho := range trechos {
		if !strings.Contains(corpo, trecho) {
			t.Fatalf("faltou %s em %s", trecho, corpo)
		}
	}
}

func TestSoOOperadorComOAcessoEntra(t *testing.T) {
	a := montar(t, Config{})
	a.erro(401, "COMUM.NAO_AUTENTICADO", "", "GET", "/operacao/visao-geral", "")
	a.erro(403, "COMUM.ACESSO_NEGADO", a.membro, "GET", "/operacao/visao-geral", "")
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "PUT", "/operacao/alertas", `{}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "GET", "/operacao/empresas", "")
	a.ok(200, a.leitor, "GET", "/operacao/tarefas", "", nil)
}

func TestVisaoGeralComRequisicoesBatimentoEDeploy(t *testing.T) {
	a := montar(t, Config{Versao: "abc123"})
	ctx := context.Background()
	a.m.registrarDeploy(ctx)
	a.m.registrarDeploy(ctx) // reinício da mesma versão não conta
	a.ok(200, a.operador, "GET", "/operacao/tarefas", "", nil)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.membro, "GET", "/operacao/tarefas", "")
	a.m.registrarBatimento(ctx)
	a.relogio.Avancar(time.Minute)
	a.m.gravar(ctx)
	rec := a.ok(200, a.operador, "GET", "/operacao/visao-geral", "", nil)
	contem(t, rec.Body.String(),
		`"geradaEm":"2026-12-07T12:01:00Z"`,
		`"saude":{"app":"UP","banco":"UP","disco":"UP","discoUsadoPercentual":40.0,"discoLivreBytes":64424509440,"discoTotalBytes":107374182400,"emailConfigurado":false}`,
		`"versaoNoAr":{"versao":"abc123","sha":"abc123"}`,
		`"ultimoDeploy":{"id":"`, `"construidoEm":null,"iniciadoEm":"2026-12-07T12:00:00Z"}`,
		`"backups":{"ligados":false,"ultimo":null,"ultimoSucessoEm":null,"horasDesdeOSucesso":null,"atrasado":false,"limiteHoras":26,"ultimoRestore":null,"ultimoRestoreSucessoEm":null,"restoreAtrasado":false}`,
		`"uptime":{"ultimas24h":100.0,"ultimos30d":100.0}`,
		`"errosAbertos":0`,
		`"ultimaHora":{"requisicoes":2,"erros4xx":1,"erros5xx":0,"erros5xxPercentual":0.0`,
		`"emails":{"pendentes":0,"falhas":0,"enviadosUltimas24h":0,"falhasUltimas24h":0,"pendenteMaisAntigoEm":null,"ultimaFalhaEm":null}`,
		`"eventos":{"pendentes":0,"falhas":0,"processadosUltimas24h":0`)
	var deploys Pagina[respostaDeDeploy]
	a.ok(200, a.leitor, "GET", "/operacao/deploys", "", &deploys)
	if deploys.TotalItens != 1 || deploys.Itens[0].Versao != "abc123" {
		t.Fatalf("deploys: %+v", deploys)
	}
	// o 403 do membro virou evento de segurança
	a.m.gravar(ctx)
	rec = a.ok(200, a.operador, "GET", "/operacao/seguranca?periodo=24h", "", nil)
	contem(t, rec.Body.String(), `"ACESSO_NEGADO"`)
}

func TestErroDoFrontViraGrupoEAlerta(t *testing.T) {
	a := montar(t, Config{Versao: "v1"})
	ctx := context.Background()
	corpo := `{"mensagem":"Cannot read properties of undefined (reading 'x') joao@empresa.com.br","tipo":"TypeError",` +
		`"stack":"TypeError: x\n    at f (https://app/main.js:1:2)","url":"https://app.modul.ia.br/financeiro?token=1",` +
		`"rota":"/financeiro","versao":"f1"}`
	rec := a.chamarCom(a.membro, "POST", "/erros-front", corpo, nil)
	if rec.Code != 204 {
		t.Fatalf("erros-front: %d %s", rec.Code, rec.Body.String())
	}
	a.erroCom(400, "COMUM.DADOS_INVALIDOS", a.chamarCom("", "POST", "/erros-front", `{"tipo":"X"}`, nil))
	a.m.gravar(ctx)
	var pagina Pagina[respostaDoErro]
	a.ok(200, a.operador, "GET", "/operacao/erros?origem=FRONT", "", &pagina)
	if pagina.TotalItens != 1 {
		t.Fatalf("erros: %+v", pagina)
	}
	g := pagina.Itens[0]
	if g.Tipo != "TypeError" || g.Status != "ABERTO" || g.EmpresasAfetadas != 1 || g.Ocorrencias != 1 ||
		strings.Contains(*g.Mensagem, "joao@") {
		t.Fatalf("grupo: %+v %s", g, *g.Mensagem)
	}
	rec = a.ok(200, a.operador, "GET", "/operacao/erros/"+g.ID, "", nil)
	contem(t, rec.Body.String(), `"stackOriginal":null`)
	a.erro(404, "OPERACAO.ERRO_NAO_ENCONTRADO", a.operador, "GET", "/operacao/erros/"+uuid.NewString(), "")

	// o avaliador alerta o erro novo uma vez só, para os operadores ativos com OPERACAO_EDITAR
	disparos := a.m.avaliarAlertas(ctx)
	if len(disparos) != 1 || disparos[0].Tipo != "ERRO_NOVO" || disparos[0].Assunto != "Erro novo: TypeError" ||
		disparos[0].Destinatarios != 1 {
		t.Fatalf("disparos: %+v", disparos)
	}
	a.relogio.Avancar(2 * time.Hour)
	if d := a.m.avaliarAlertas(ctx); len(d) != 0 {
		t.Fatalf("alertou de novo: %+v", d)
	}
	pendentes, err := a.fila.Listar(ctx, fila.Pendente)
	if err != nil || len(pendentes) != 1 || pendentes[0].Tipo != email.Tipo ||
		!strings.Contains(string(pendentes[0].Dados), `"para":"ops@modul.com.br"`) ||
		!strings.Contains(string(pendentes[0].Dados), `[ModuLIA Operação] Erro novo: TypeError`) {
		t.Fatalf("fila: %+v %v", pendentes, err)
	}
	var lista Pagina[respostaDeDisparo]
	a.ok(200, a.leitor, "GET", "/operacao/alertas/disparos", "", &lista)
	if lista.TotalItens != 1 || lista.Itens[0].Tipo != "ERRO_NOVO" {
		t.Fatalf("disparos: %+v", lista)
	}
	var emails Pagina[respostaDeEmailNaFila]
	a.ok(200, a.leitor, "GET", "/operacao/emails?situacao=pendente", "", &emails)
	if emails.TotalItens != 1 || emails.Itens[0].ParaMascarado == "ops@modul.com.br" || emails.Itens[0].Situacao != "PENDENTE" {
		t.Fatalf("emails: %+v", emails)
	}
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", a.leitor, "GET", "/operacao/emails?situacao=X", "")
	a.erro(404, "OPERACAO.EMAIL_NAO_ENCONTRADO", a.operador, "POST", "/operacao/emails/"+emails.Itens[0].ID+"/reenviar", "")

	// resolver; a mesma versão não reabre, a seguinte reabre
	a.ok(200, a.operador, "PUT", "/operacao/erros/"+g.ID+"/status", `{"status":"RESOLVIDO"}`, nil)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.operador, "PUT", "/operacao/erros/"+g.ID+"/status", `{}`)

	// a Atividade lê os erros por dia da empresa; a exclusão da empresa apaga
	dias, err := a.m.ErrosPorDia(ctx, tenant.DaRotina(a.empresa), "2026-12-01", "2026-12-31")
	if err != nil || len(dias) != 1 || dias[0].Dia != "2026-12-07" || dias[0].Quantidade != 1 {
		t.Fatalf("erros por dia: %+v %v", dias, err)
	}
	for {
		n, err := a.m.LimparEmpresa(ctx, tenant.DaRotina(a.empresa), 10)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	dias, _ = a.m.ErrosPorDia(ctx, tenant.DaRotina(a.empresa), "2026-12-01", "2026-12-31")
	var depois respostaDoDetalhe
	a.ok(200, a.operador, "GET", "/operacao/erros/"+g.ID, "", &depois)
	if len(dias) != 0 || depois.EmpresasAfetadas != 0 || len(depois.Empresas) != 0 {
		t.Fatalf("depois da exclusão: %+v %+v", dias, depois)
	}
}

func TestBackups(t *testing.T) {
	desligado := montar(t, Config{})
	desligado.erroCom(404, "OPERACAO.BACKUPS_DESLIGADO", desligado.chamarCom(tokenDeBackup, "POST", "/operacao/backups", `{}`, nil))

	a := montar(t, Config{TokenDeBackup: tokenDeBackup})
	a.erroCom(401, "OPERACAO.TOKEN_INVALIDO", a.chamarCom("outro", "POST", "/operacao/backups", `{}`, nil))
	corpo := `{"status":"ok","inicio":"2026-12-07T05:00:00-03:00","fim":"2026-12-07T05:02:30-03:00",` +
		`"tamanho_bytes":1234,"arquivo":"modul-20261207.sql.gz.age","destino":"b2:modul","host":"vps"}`
	if rec := a.chamarCom(tokenDeBackup, "POST", "/operacao/backups", corpo, nil); rec.Code != 204 {
		t.Fatalf("backup: %d %s", rec.Code, rec.Body.String())
	}
	a.erroCom(422, "OPERACAO.DADOS_INVALIDOS", a.chamarCom(tokenDeBackup, "POST", "/operacao/backups",
		`{"status":"ok","inicio":"2026-12-07T05:00:00Z","fim":"2026-12-07T04:00:00Z","tamanho_bytes":1}`, nil))
	a.erroCom(422, "OPERACAO.DADOS_INVALIDOS", a.chamarCom(tokenDeBackup, "POST", "/operacao/backups",
		`{"status":"talvez","inicio":"2026-12-07T05:00:00Z","fim":"2026-12-07T05:00:00Z","tamanho_bytes":1}`, nil))
	a.erroCom(400, "COMUM.DADOS_INVALIDOS", a.chamarCom(tokenDeBackup, "POST", "/operacao/backups", `{"status":"ok"}`, nil))
	a.erroCom(413, "COMUM.CORPO_GRANDE_DEMAIS", a.chamarCom(tokenDeBackup, "POST", "/operacao/backups",
		`{"arquivo":"`+strings.Repeat("x", 5000)+`"}`, nil))
	rec := a.ok(200, a.leitor, "GET", "/operacao/backups", "", nil)
	contem(t, rec.Body.String(), `"situacao":"OK","inicio":"2026-12-07T08:00:00Z","fim":"2026-12-07T08:02:30Z",`+
		`"duracaoSegundos":150,"tamanhoBytes":1234,"arquivo":"modul-20261207.sql.gz.age","destino":"b2:modul",`+
		`"host":"vps","recebidoEm":"2026-12-07T12:00:00Z","tipo":"BACKUP"}`, `"totalItens":1`)
	rec = a.ok(200, a.leitor, "GET", "/operacao/backups?tipo=restore", "", nil)
	contem(t, rec.Body.String(), `"itens":[]`, `"totalItens":0`)
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", a.leitor, "GET", "/operacao/backups?tipo=x", "")
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.leitor, "GET", "/operacao/backups?ordenar=host", "")
	rec = a.ok(200, a.leitor, "GET", "/operacao/visao-geral", "", nil)
	contem(t, rec.Body.String(), `"ligados":true`, `"ultimoSucessoEm":"2026-12-07T08:02:30Z","horasDesdeOSucesso":3,"atrasado":false`)
}

func TestAlertas(t *testing.T) {
	a := montar(t, Config{})
	rec := a.ok(200, a.leitor, "GET", "/operacao/alertas", "", nil)
	contem(t, rec.Body.String(),
		`{"regra":"ERRO_NOVO","nome":"Erro novo","descricao":"Erro que nunca tinha aparecido ou que voltou numa versão diferente da que o resolveu.","ligada":true,"limite":null,"limiteMinimo":null,"limiteMaximo":null,"unidade":null,"minimoDeRequisicoes":null,"intervaloMinutos":60,"ultimoDisparoEm":null}`,
		`{"regra":"TAXA_DE_ERRO","nome":"Taxa de erro",`, `"limite":5,"limiteMinimo":1,"limiteMaximo":100,"unidade":"%","minimoDeRequisicoes":20`,
		`"resumoDiarioLigado":false,"resumoDiarioHora":8,"destinatarios":[],"destinatariosEfetivos":["ops@modul.com.br"],"emailConfigurado":false,"versao":0}`)
	pedido := func(versao, regras, destinatarios string) string {
		return `{"regras":[` + regras + `],"resumoDiarioLigado":true,"resumoDiarioHora":7,"destinatarios":[` +
			destinatarios + `],"versao":` + versao + `}`
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.operador, "PUT", "/operacao/alertas", pedido("3", "", ""))
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", a.operador, "PUT", "/operacao/alertas",
		pedido("0", `{"regra":"DISCO","ligada":true,"limite":100,"intervaloMinutos":30}`, ""))
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", a.operador, "PUT", "/operacao/alertas",
		pedido("0", `{"regra":"NADA","ligada":true,"intervaloMinutos":30}`, ""))
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.operador, "PUT", "/operacao/alertas",
		pedido("0", `{"regra":"DISCO","ligada":true,"limite":90,"intervaloMinutos":0}`, ""))
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.operador, "PUT", "/operacao/alertas", pedido("0", "", `"nao-e-email"`))
	rec = a.ok(200, a.operador, "PUT", "/operacao/alertas",
		pedido("0", `{"regra":"disco","ligada":false,"limite":90,"minimoDeRequisicoes":7,"intervaloMinutos":30}`,
			`"Alguem@Empresa.com"`), nil)
	contem(t, rec.Body.String(), `{"regra":"DISCO","nome":"Disco cheio","descricao":"Uso do disco do servidor acima do limite.","ligada":false,"limite":90,"limiteMinimo":1,"limiteMaximo":99,"unidade":"%","minimoDeRequisicoes":null,"intervaloMinutos":30,"ultimoDisparoEm":null}`,
		`"resumoDiarioLigado":true,"resumoDiarioHora":7,"destinatarios":["alguem@empresa.com"],"destinatariosEfetivos":["alguem@empresa.com"],"emailConfigurado":false,"versao":1}`)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.operador, "PUT", "/operacao/alertas", pedido("0", "", ""))

	rec = a.ok(200, a.operador, "POST", "/operacao/alertas/teste", "", nil)
	contem(t, rec.Body.String(), `{"disparadoEm":"2026-12-07T12:00:00Z","destinatarios":["alguem@empresa.com"]}`)

	// o resumo diário sai uma vez por dia, depois da hora
	ctx := context.Background()
	disparos := a.m.avaliarAlertas(ctx)
	if len(disparos) != 1 || disparos[0].Tipo != "RESUMO_DIARIO" || disparos[0].Assunto != "Resumo diário de 07/12/2026" {
		t.Fatalf("resumo: %+v", disparos)
	}
	if d := a.m.avaliarAlertas(ctx); len(d) != 0 {
		t.Fatalf("resumo de novo: %+v", d)
	}

	// saúde fora do ar 3 minutos seguidos
	a.sonda.mu.Lock()
	a.sonda.s.banco, a.sonda.s.app = statusDown, statusDown
	a.sonda.mu.Unlock()
	var tipos []string
	for range 3 {
		a.relogio.Avancar(time.Minute)
		for _, d := range a.m.avaliarAlertas(ctx) {
			tipos = append(tipos, d.Tipo+"|"+d.Assunto)
		}
	}
	if len(tipos) != 1 || tipos[0] != "SAUDE_DOWN|Saúde fora do ar há 3 minutos" {
		t.Fatalf("saúde: %v", tipos)
	}

	sem := montar(t, Config{})
	sem.plataforma.operadores = nil
	sem.erro(422, "OPERACAO.SEM_DESTINATARIOS", sem.operador, "POST", "/operacao/alertas/teste", "")
}

func TestWebVitalsECsp(t *testing.T) {
	a := montar(t, Config{})
	corpo := `{"versao":"f1","amostras":[{"rota":"/financeiro/contas/123?x=1","metrica":"LCP","valor":1800},` +
		`{"rota":"/financeiro/contas/456","metrica":"LCP","valor":900},{"rota":"/financeiro/contas/7","metrica":"CLS","valor":0.05},` +
		`{"rota":"/x","metrica":"OUTRA","valor":1}]}`
	if rec := a.chamarCom("", "POST", "/operacao/web-vitals", corpo, nil); rec.Code != 204 {
		t.Fatalf("web vitals: %d %s", rec.Code, rec.Body.String())
	}
	a.erroCom(400, "COMUM.DADOS_INVALIDOS", a.chamarCom("", "POST", "/operacao/web-vitals", `{"amostras":[]}`, nil))
	csp := `{"csp-report":{"document-uri":"https://app.modul.ia.br/financeiro?x=1","effective-directive":"script-src",` +
		`"blocked-uri":"https://malicioso.com/x.js"}}`
	if rec := a.chamarCom("", "POST", "/operacao/csp", csp, nil); rec.Code != 204 {
		t.Fatalf("csp: %d %s", rec.Code, rec.Body.String())
	}
	a.m.gravar(context.Background())
	rec := a.ok(200, a.leitor, "GET", "/operacao/web-vitals", "", nil)
	contem(t, rec.Body.String(), `{"periodo":"24h","rotas":[{"rota":"/financeiro/contas/:id","versao":"f1","amostras":3,`+
		`"metricas":[{"metrica":"CLS","p75":50,"amostras":1,"avaliacao":"BOM"},{"metrica":"LCP","p75":2000,"amostras":2,"avaliacao":"BOM"}]}]}`)
	var pagina Pagina[respostaDoErro]
	a.ok(200, a.leitor, "GET", "/operacao/erros?busca=malicioso", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].Tipo != "CSP script-src" {
		t.Fatalf("csp: %+v", pagina)
	}
}

func TestLogs(t *testing.T) {
	a := montar(t, Config{LogsLigados: true})
	agora := a.relogio.Agora()
	a.m.RegistrarLog(logs.Linha{Instante: agora, Nivel: slog.LevelWarn, Logger: "financeiro", Mensagem: "conta vencida",
		Atributos: []slog.Attr{slog.String("email", "maria@empresa.com.br")}, RequestID: "req-123456", Modulo: "FINANCEIRO"})
	a.m.RegistrarLog(logs.Linha{Instante: agora, Nivel: slog.LevelInfo, Mensagem: "outra", RequestID: "req-999999"})
	a.m.gravarLogs(context.Background())
	rec := a.ok(200, a.leitor, "GET", "/operacao/logs?nivel=WARN", "", nil)
	contem(t, rec.Body.String(), `"nivel":"WARN"`, `"traceId":"req-123456","modulo":"FINANCEIRO"`, `"thread":null`)
	if strings.Contains(rec.Body.String(), "maria@empresa") || strings.Contains(rec.Body.String(), `"outra"`) {
		t.Fatalf("logs: %s", rec.Body.String())
	}
	rec = a.ok(200, a.leitor, "GET", "/operacao/logs/trace/req-123456", "", nil)
	contem(t, rec.Body.String(), `"conta vencida`)
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", a.leitor, "GET", "/operacao/logs?nivel=DEBUG", "")
}

func TestEmpresasEAssistente(t *testing.T) {
	a := montar(t, Config{})
	outra := uuid.NewString()
	a.plataforma.empresas = []Empresa{
		{ID: a.empresa.String(), RazaoSocial: "Padaria Bom Pão", Cnpj: "11444777000161", Situacao: "ATIVA",
			CriadaEm: a.relogio.Agora()},
		{ID: outra, RazaoSocial: "Acme", Cnpj: "11222333000181", Situacao: "INATIVA", CriadaEm: a.relogio.Agora()},
		{ID: uuid.NewString(), RazaoSocial: "Saindo", Situacao: "EXCLUINDO", ExclusaoPedidaEm: a.relogio.Agora()},
	}
	a.plataforma.usuarios[a.empresa.String()] = []Usuario{
		{Email: "a@x.com", Ativo: true, Acessos: []string{"USUARIOS_EDITAR"}, UltimoAcessoEm: a.relogio.Agora()},
		{Email: "b@x.com", Ativo: false},
	}
	rec := a.ok(200, a.operador, "GET", "/operacao/empresas?busca=11.444", "", nil)
	contem(t, rec.Body.String(), `{"itens":[{"id":"`+a.empresa.String()+`","razaoSocial":"Padaria Bom Pão","situacao":"ATIVA",`+
		`"usuariosAtivos":1,"usuarios":2,"modulosLicenciados":["FINANCEIRO"],"ultimoAcessoEm":"2026-12-07T12:00:00Z",`+
		`"semAdministrador":false}],"pagina":0,"tamanho":20,"totalItens":1,"totalPaginas":1}`)
	rec = a.ok(200, a.operador, "GET", "/operacao/empresas?situacao=inativa", "", nil)
	contem(t, rec.Body.String(), `"semAdministrador":true`, `"totalItens":1`)
	a.erro(422, "EMPRESA.DADOS_INVALIDOS", a.operador, "GET", "/operacao/empresas?situacao=X", "")
	rec = a.ok(200, a.leitor, "GET", "/operacao/exclusoes-de-empresas", "", nil)
	contem(t, rec.Body.String(), `"razaoSocial":"Saindo","solicitadaEm":"2026-12-07T12:00:00Z","etapa":null,"linhasApagadas":0}]`)

	rec = a.ok(200, a.operador, "GET", "/operacao/assistente?dias=7", "", nil)
	contem(t, rec.Body.String(),
		`{"de":"2026-12-01","ate":"2026-12-07","modelo":"gemini-2.5-flash","entradaPorMilhaoUsd":0.30,"saidaPorMilhaoUsd":2.50,"cotacaoDolar":5.50,`,
		`"total":{"pedidos":4,"tokensEntrada":1000005,"tokensSaida":10005,"custoUsd":0.3250,"custoBrl":1.79}`,
		`"porEmpresa":[{"empresaId":"`+a.empresa.String()+`","razaoSocial":"Padaria Bom Pão","consumo":{"pedidos":3,"tokensEntrada":1000000,"tokensSaida":10000,"custoUsd":0.3250,"custoBrl":1.79}},`+
			`{"empresaId":"0f000000-0000-4000-8000-000000000000","razaoSocial":"Empresa excluída","consumo":{"pedidos":1,"tokensEntrada":5,"tokensSaida":5,"custoUsd":0.0000,"custoBrl":0.00}}]`,
		`{"dia":"2026-12-02","consumo":{"pedidos":0,"tokensEntrada":0,"tokensSaida":0,"custoUsd":0.0000,"custoBrl":0.00}}`)
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", a.operador, "GET", "/operacao/assistente?dias=5", "")
}

func TestCampanhas(t *testing.T) {
	a := montar(t, Config{})
	agora := a.relogio.Agora()
	link := uuid.NewString()
	a.plataforma.empresas = []Empresa{
		{ID: a.empresa.String(), RazaoSocial: "Obra Boa", Situacao: "ATIVA", CriadaEm: agora.AddDate(0, 0, -3),
			Origem: Origem{Fonte: "Instagram", Midia: "pago", Campanha: "lancamento", Anuncio: "reel-1", DaMeta: true}},
		{ID: link, RazaoSocial: "Só clicou", Situacao: "ATIVA", CriadaEm: agora, Origem: Origem{DaMeta: true}},
		{ID: uuid.NewString(), RazaoSocial: "Filial", Situacao: "ATIVA", CriadaEm: agora, Secundaria: true},
		{ID: uuid.NewString(), RazaoSocial: "Saindo", Situacao: "EXCLUINDO", CriadaEm: agora},
		{ID: uuid.NewString(), RazaoSocial: "Antiga", Situacao: "INATIVA", CriadaEm: agora.AddDate(0, 0, -40)},
	}
	a.plataforma.usuarios[a.empresa.String()] = []Usuario{{Email: "a@x.com", UltimoAcessoEm: agora}, {Email: "b@x.com"}}
	a.plataforma.usuarios[link] = []Usuario{{Email: "c@x.com", Ativo: true, UltimoAcessoEm: agora.Add(time.Hour)}}

	rec := a.ok(200, a.operador, "GET", "/operacao/campanhas?dias=7", "", nil)
	contem(t, rec.Body.String(), `{"de":"2026-12-01","ate":"2026-12-07","cadastros":[{"empresaId":"`+link+`","razaoSocial":"Só clicou",`+
		`"telefone":"","criadaEm":"2026-12-07T12:00:00Z","fonte":"meta","midia":"","campanha":"","anuncio":"","entrou":true,"voltou":false,"recebido":0.00,`)
	contem(t, rec.Body.String(), `{"empresaId":"`+a.empresa.String()+`","razaoSocial":"Obra Boa","telefone":"","criadaEm":"2026-12-04T12:00:00Z","fonte":"instagram",`+
		`"midia":"pago","campanha":"lancamento","anuncio":"reel-1","entrou":true,"voltou":true,"recebido":169.90,`, `"visitas":[],"custos":[]}`)
	rec = a.ok(200, a.operador, "GET", "/operacao/campanhas?dias=0", "", nil)
	contem(t, rec.Body.String(), `"de":null`, `"razaoSocial":"Antiga"`, `"entrou":false`)
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", a.operador, "GET", "/operacao/campanhas?dias=5", "")
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "GET", "/operacao/campanhas", "")
	a.erro(403, "COMUM.ACESSO_NEGADO", a.membro, "GET", "/operacao/campanhas", "")
}

func TestLoginFalhoParaAAtividadeERetencao(t *testing.T) {
	a := montar(t, Config{})
	ctx := context.Background()
	a.m.seguranca.registrar(a.relogio.Agora(), "LOGIN_FALHO", "IDENTIDADE_ACESSO.CREDENCIAIS_INVALIDAS", "10.0.0.1",
		mascararEmail("maria@empresa.com.br"), "POST /auth/login", a.empresa.String())
	a.m.gravar(ctx)
	r, err := a.m.LoginsFalhos(ctx, tenant.DaRotina(a.empresa), a.relogio.Agora().Add(-time.Hour),
		a.relogio.Agora().Add(time.Hour), 10)
	if err != nil || r.Total != 1 || len(r.Linhas) != 1 || r.Linhas[0].IP != "10.0.0.1" ||
		strings.Contains(r.Linhas[0].Email, "maria@") {
		t.Fatalf("logins falhos: %+v %v", r, err)
	}
	a.relogio.Avancar(91 * 24 * time.Hour)
	if err := a.m.aplicarRetencao(ctx); err != nil {
		t.Fatal(err)
	}
	out, err := a.m.c.API.Scan(ctx, scanDaTabela(a.m.tabela))
	if err != nil {
		t.Fatal(err)
	}
	if out.Count != 0 {
		t.Fatalf("sobrou depois da retenção: %v", out.Items)
	}
}

func scanDaTabela(tabela string) *dynamodb.ScanInput {
	return &dynamodb.ScanInput{TableName: aws.String(tabela)}
}
