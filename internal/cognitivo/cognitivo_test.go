package cognitivo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// /cognitivo e a gestão do saldo da Lia no handler real, com o DynamoDB Local e um MODELO FALSO no lugar do provedor
// (o CognitivoControllerTest do Java): cotas pequenas (3 com a licença, 2 sem) e franquia padrão de 2 por mês.

type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

// licencasFalsas: módulos liberados por empresa, módulos desligados e os pedidos da Lia do plano.
type licencasFalsas struct {
	mu         sync.Mutex
	liberados  map[uuid.UUID][]string
	desligados map[string]bool
	porMes     map[uuid.UUID]int
}

func (l *licencasFalsas) ModuloLigado(_ context.Context, modulo string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.desligados[modulo], nil
}

func (l *licencasFalsas) EmpresaTemAcessoAoModulo(_ context.Context, e tenant.EmpresaID, modulo string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Contains(l.liberados[e.UUID()], modulo), nil
}

func (l *licencasFalsas) PedidosDaLiaPorMes(_ context.Context, e tenant.EmpresaID) (*int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n, ok := l.porMes[e.UUID()]; ok {
		return &n, nil
	}
	return nil, nil
}

type empresasFalsas map[uuid.UUID]string

func (f empresasFalsas) RazaoSocial(_ context.Context, e tenant.EmpresaID) (string, bool, error) {
	r, ok := f[e.UUID()]
	return r, ok, nil
}

// modeloFalso responde o que o teste mandar e guarda o repertório que recebeu.
type modeloFalso struct {
	mu       sync.Mutex
	ativo    bool
	resposta RespostaDoModelo
	falha    error
	recebido Repertorio
	textos   []string
	hoje     time.Time
}

func (f *modeloFalso) Ativo() bool    { f.mu.Lock(); defer f.mu.Unlock(); return f.ativo }
func (f *modeloFalso) Modelo() string { return "modelo-falso" }

func (f *modeloFalso) Interpretar(_ context.Context, texto string, hoje time.Time, r Repertorio) (RespostaDoModelo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recebido, f.hoje = r, hoje
	f.textos = append(f.textos, texto)
	if f.falha != nil {
		return RespostaDoModelo{}, f.falha
	}
	return f.resposta, nil
}

func (f *modeloFalso) repertorio() Repertorio { f.mu.Lock(); defer f.mu.Unlock(); return f.recebido }

const lancar = "GESTAO_FINANCEIRA.REGISTRAR_LANCAMENTO"

type ambiente struct {
	t        *testing.T
	h        http.Handler
	m        *Modulo
	relogio  *relogio.Fixo
	emissor  *auth.Emissor
	licencas *licencasFalsas
	empresas empresasFalsas
	modelo   *modeloFalso
}

func montar(t *testing.T) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) // segunda-feira, 9h em São Paulo
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	d := app.NovasDeps(c, r, emissor)
	a := &ambiente{t: t, relogio: r, emissor: emissor,
		licencas: &licencasFalsas{liberados: map[uuid.UUID][]string{}, desligados: map[string]bool{}, porMes: map[uuid.UUID]int{}},
		empresas: empresasFalsas{},
		modelo: &modeloFalso{ativo: true, resposta: RespostaDoModelo{Tipo: "AJUDA", Mensagem: "1. Clique no seu nome.",
			Tela: "IDENTIDADE_ACESSO.PERFIL", TokensEntrada: 900, TokensSaida: 60}},
	}
	cfg := ConfigPadrao()
	cfg.PedidosPorDia, cfg.PedidosDeAjudaPorDia, cfg.FranquiaPadraoPorMes = 3, 2, 2
	a.m = Novo(Deps{Dynamo: c, Relogio: r, Licencas: a.licencas, Empresas: a.empresas, Interpretador: a.modelo}, cfg)
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, a.m)
	return a
}

type membro struct {
	empresa uuid.UUID
	token   string
}

// membro de uma empresa nova, com GESTAO_FINANCEIRA (e COGNITIVO, se licenciada) liberados.
func (a *ambiente) membro(razao string, licenciada bool, acessos ...string) membro {
	a.t.Helper()
	e := uuid.New()
	a.empresas[e] = razao
	a.licencas.liberados[e] = []string{"GESTAO_FINANCEIRA"}
	if licenciada {
		a.licencas.liberados[e] = append(a.licencas.liberados[e], Codigo)
	}
	return membro{empresa: e, token: a.token(uuid.New(), e, acessos)}
}

func (a *ambiente) token(usuario, empresa uuid.UUID, acessos []string) string {
	a.t.Helper()
	tok, err := a.emissor.Emitir(auth.DadosDoToken{UsuarioID: usuario, EmpresaID: empresa, Acessos: acessos})
	if err != nil {
		a.t.Fatal(err)
	}
	return tok.Token
}

func (a *ambiente) operador(acessos ...string) string { return a.token(uuid.New(), uuid.Nil, acessos) }

func (a *ambiente) chamar(token, metodo, caminho, corpo string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	if corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func (a *ambiente) ok(status int, token, metodo, caminho, corpo string, destino any) string {
	a.t.Helper()
	rec := a.chamar(token, metodo, caminho, corpo)
	if rec.Code != status {
		a.t.Fatalf("%s %s: esperava %d, veio %d %s", metodo, caminho, status, rec.Code, rec.Body.String())
	}
	if destino != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), destino); err != nil {
			a.t.Fatalf("%s %s: %v", metodo, caminho, err)
		}
	}
	return strings.TrimSpace(rec.Body.String())
}

func (a *ambiente) erro(status int, codigo, token, metodo, caminho, corpo string) erros.Problema {
	a.t.Helper()
	rec := a.chamar(token, metodo, caminho, corpo)
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != status || p.Codigo != codigo {
		a.t.Fatalf("%s %s: esperava %d %s, veio %d %s", metodo, caminho, status, codigo, rec.Code, rec.Body.String())
	}
	return p
}

func (a *ambiente) pedir(token, texto string) *httptest.ResponseRecorder {
	corpo, _ := json.Marshal(map[string]string{"texto": texto})
	return a.chamar(token, "POST", "/cognitivo/interpretar", string(corpo))
}

func (a *ambiente) pedirOK(token, texto string) map[string]any {
	a.t.Helper()
	rec := a.pedir(token, texto)
	if rec.Code != 200 {
		a.t.Fatalf("interpretar %q: veio %d %s", texto, rec.Code, rec.Body.String())
	}
	var r map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	return r
}

func (a *ambiente) pedidosGravados(e uuid.UUID) int64 {
	a.t.Helper()
	uso, err := a.m.UsoEntre(context.Background(), "2026-01-01", "2027-12-31")
	if err != nil {
		a.t.Fatal(err)
	}
	var total int64
	for _, u := range uso {
		if u.EmpresaID == e.String() {
			total += u.Pedidos
		}
	}
	return total
}

func (a *ambiente) lancarPacote(e uuid.UUID, corpo string) *httptest.ResponseRecorder {
	return a.chamar(a.operador("GESTAO_DO_NEGOCIO_EDITAR"), "POST", "/operacao/empresas/"+e.String()+"/lia/pacotes", corpo)
}

func codigos[T any](lista []T, codigo func(T) string) []string {
	var c []string
	for _, x := range lista {
		c = append(c, codigo(x))
	}
	return c
}

func contem(t *testing.T, o string, lista []string, esperados ...string) {
	t.Helper()
	for _, e := range esperados {
		if !slices.Contains(lista, e) {
			t.Errorf("%s: faltou %s em %v", o, e, lista)
		}
	}
}

func naoContem(t *testing.T, o string, lista []string, proibidos ...string) {
	t.Helper()
	for _, e := range proibidos {
		if slices.Contains(lista, e) {
			t.Errorf("%s: não devia ter %s em %v", o, e, lista)
		}
	}
}

// ---------------------------------------------------------------------------------------------------------------

func TestSemLicencaTodoMembroRecebeAjuda(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoAjuda Ltda", false)
	corpo := a.ok(200, m.token, "GET", "/cognitivo/status", "", nil)
	if corpo != `{"ativo":true,"acoes":[],"licenciado":false,"saldo":null}` {
		t.Fatalf("status: %s", corpo)
	}
	rec := a.pedir(m.token, "como mudo a cor do sistema?")
	want := `{"acao":null,"valores":{},"faltando":[],"mensagem":"1. Clique no seu nome.","tipo":"AJUDA",` +
		`"tela":{"rotulo":"Meu perfil","caminho":"/perfil"},"licencaNecessaria":false}`
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("interpretar: %d %s", rec.Code, rec.Body.String())
	}
	r := a.modelo.repertorio()
	if r.ModoAcao || len(r.Acoes) != 0 || r.Licenciado {
		t.Fatalf("modo: %+v", r)
	}
	topicos := codigos(r.Topicos, func(t Topico) string { return t.Codigo })
	contem(t, "tópicos", topicos, "IDENTIDADE_ACESSO.PERFIL", "COGNITIVO.ASSISTENTE", "GESTAO_FINANCEIRA.LANCAMENTOS")
	naoContem(t, "tópicos", topicos, "CONTRATOS.CONTRATOS", "LEADS.BUSCA", "ESTOQUE.MATERIAIS")
	var restritos []string
	for _, tp := range r.Topicos {
		if tp.Restrito {
			restritos = append(restritos, tp.Codigo)
			if tp.Texto != "" {
				t.Errorf("restrito com texto: %s", tp.Codigo)
			}
		}
	}
	contem(t, "restritos", restritos, "IDENTIDADE_ACESSO.USUARIOS", "GESTAO_FINANCEIRA.LANCAMENTOS")
	contrataveis := codigos(r.Contrataveis, func(c Contratavel) string { return c.Codigo })
	if strings.Join(contrataveis, ",") != "COGNITIVO,CONTRATOS,ESTOQUE,LEADS" {
		t.Fatalf("contratáveis: %v", contrataveis)
	}
	if !a.modelo.hoje.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("hoje: %v", a.modelo.hoje)
	}
	if n := a.pedidosGravados(m.empresa); n != 1 {
		t.Fatalf("o Console vê o custo da ajuda gratuita: %d", n)
	}
}

func TestSemLicencaPedirUmaAcaoRespondeQueEDaLicencaEApontaATela(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoUpgrade Ltda", false, "GESTAO_FINANCEIRA_VISUALIZAR", "GESTAO_FINANCEIRA_EDITAR")
	a.modelo.resposta = RespostaDoModelo{Tipo: "ACAO_DA_LICENCA", Acao: lancar,
		Valores: Valores{{"valor", json.RawMessage("130")}}, Tela: "GESTAO_FINANCEIRA.LANCAMENTOS", TokensEntrada: 900, TokensSaida: 20}
	rec := a.pedir(m.token, "lança uma despesa de 130 para fevereiro")
	want := `{"acao":null,"valores":{},"faltando":[],"mensagem":"Fazer isso pelo assistente faz parte da licença do ` +
		`ModulAI Cognitivo. Peça ao gestor da empresa para contratar; enquanto isso, você pode fazer pela tela ` +
		`Gestão Financeira › Contas.","tipo":"ACAO_DA_LICENCA","tela":{"rotulo":"Gestão Financeira › Contas",` +
		`"caminho":"/gestao-financeira/contas"},"licencaNecessaria":true}`
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("interpretar: %d %s", rec.Code, rec.Body.String())
	}
	if got := codigos(a.modelo.repertorio().AcoesDaLicenca, func(x Acao) string { return x.Codigo }); strings.Join(got, ",") != lancar {
		t.Fatalf("ações da licença: %v", got)
	}
}

func TestComLicencaEAcessoAAcaoFunciona(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoAcao Ltda", true, "COGNITIVO_VISUALIZAR", "GESTAO_FINANCEIRA_VISUALIZAR", "GESTAO_FINANCEIRA_EDITAR")
	a.modelo.resposta = RespostaDoModelo{Tipo: "ACAO", Acao: lancar,
		Valores:  Valores{{"tipo", json.RawMessage(`"DESPESA"`)}, {"inventado", json.RawMessage("1")}},
		Mensagem: "Despesa; falta o valor.", TokensEntrada: 900, TokensSaida: 30}
	corpo := a.ok(200, m.token, "GET", "/cognitivo/status", "", nil)
	want := `{"ativo":true,"acoes":[{"codigo":"GESTAO_FINANCEIRA.REGISTRAR_LANCAMENTO","modulo":"GESTAO_FINANCEIRA",` +
		`"descricao":"Registrar um lançamento financeiro: uma despesa (conta a pagar) ou uma receita (valor a receber)."}],"licenciado":true,` +
		`"saldo":{"franquiaDoMes":2,"usadosDoMes":0,"restanteDoMes":2,"emPacotes":0,"disponivel":2,"renovaEm":"2027-01-01"}}`
	if corpo != want {
		t.Fatalf("status: %s", corpo)
	}
	rec := a.pedir(m.token, "lança uma despesa")
	want = `{"acao":{"codigo":"GESTAO_FINANCEIRA.REGISTRAR_LANCAMENTO","modulo":"GESTAO_FINANCEIRA",` +
		`"descricao":"Registrar um lançamento financeiro: uma despesa (conta a pagar) ou uma receita (valor a receber)."},"valores":{"tipo":"DESPESA"},` +
		`"faltando":["valor","descricao","categoria","dataVencimento"],"mensagem":"Despesa; falta o valor.","tipo":"ACAO",` +
		`"tela":null,"licencaNecessaria":false}`
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("interpretar: %d %s", rec.Code, rec.Body.String())
	}
	if !a.modelo.repertorio().ModoAcao {
		t.Fatal("devia ser o modo ação")
	}
}

func TestComLicencaESemOAcessoDoAssistenteSoAjuda(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoSemAcesso Ltda", true, "GESTAO_FINANCEIRA_EDITAR")
	a.modelo.resposta = RespostaDoModelo{Tipo: "ACAO_DA_LICENCA", Acao: lancar, TokensEntrada: 900, TokensSaida: 20}
	var st statusResposta
	a.ok(200, m.token, "GET", "/cognitivo/status", "", &st)
	if !st.Licenciado || len(st.Acoes) != 0 || st.Saldo == nil {
		t.Fatalf("status: %+v", st)
	}
	r := a.pedirOK(m.token, "lança uma despesa")
	if r["tipo"] != "ACAO_DA_LICENCA" || r["licencaNecessaria"] != false ||
		!strings.Contains(r["mensagem"].(string), "administrador") || r["tela"] != nil {
		t.Fatalf("resposta: %v", r)
	}
	if a.modelo.repertorio().ModoAcao {
		t.Fatal("não devia ser o modo ação")
	}
}

func TestOperadorSemEmpresaE403AnonimoE401EDesligado404(t *testing.T) {
	a := montar(t)
	operador := a.operador("COGNITIVO_VISUALIZAR")
	a.erro(403, "COMUM.OPERADOR_SEM_EMPRESA", operador, "GET", "/cognitivo/status", "")
	a.erro(403, "COMUM.OPERADOR_SEM_EMPRESA", operador, "POST", "/cognitivo/interpretar", `{"texto":"oi"}`)
	a.erro(401, "COMUM.NAO_AUTENTICADO", "", "GET", "/cognitivo/status", "")

	m := a.membro("CognitivoDesligadoPeloOperador Ltda", true, "COGNITIVO_VISUALIZAR")
	a.licencas.desligados[Codigo] = true
	p := a.erro(404, "COMUM.NAO_ENCONTRADO", m.token, "GET", "/cognitivo/status", "")
	if p.Detail != "Módulo COGNITIVO desligado." {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	a.erro(404, "COMUM.NAO_ENCONTRADO", m.token, "POST", "/cognitivo/interpretar", `{"texto":"oi"}`)
}

func TestACotaDoDiaEMenorSemALicenca(t *testing.T) {
	a := montar(t)
	gratis := a.membro("CognitivoCotaGratis Ltda", false)
	a.pedirOK(gratis.token, "a")
	a.pedirOK(gratis.token, "b")
	p := a.erro(422, "COGNITIVO.COTA_ESGOTADA", gratis.token, "POST", "/cognitivo/interpretar", `{"texto":"c"}`)
	if p.Detail != "A empresa já usou os 2 pedidos de ajuda de hoje do assistente. Amanhã a cota renova; com a "+
		"licença do ModulAI Cognitivo o limite é maior." {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	licenciada := a.membro("CognitivoCotaPaga Ltda", true, "COGNITIVO_VISUALIZAR")
	if rec := a.lancarPacote(licenciada.empresa, `{"quantidade":5}`); rec.Code != 201 {
		t.Fatalf("pacote: %d %s", rec.Code, rec.Body.String())
	}
	for _, texto := range []string{"a", "b", "c"} {
		a.pedirOK(licenciada.token, texto)
	}
	p = a.erro(422, "COGNITIVO.COTA_ESGOTADA", licenciada.token, "POST", "/cognitivo/interpretar", `{"texto":"d"}`)
	if p.Detail != "A empresa já fez 3 pedidos à Lia hoje, o máximo por dia. Amanhã libera de novo." {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	if n := a.pedidosGravados(licenciada.empresa); n != 3 {
		t.Fatalf("pedidos: %d", n)
	}
	// amanhã a cota renova (token novo: o de ontem venceu)
	a.relogio.Avancar(24 * time.Hour)
	a.pedirOK(a.token(uuid.New(), gratis.empresa, nil), "de novo")
}

func TestTetoDiarioSomaTodasAsEmpresasEDevolveACota(t *testing.T) {
	a := montar(t)
	a.relogio.Avancar(37 * 24 * time.Hour) // um dia só deste teste, se a tabela for compartilhada
	a.m.cfg.PedidosGlobaisPorDia = 3
	um := a.membro("CognitivoTetoUm Ltda", false)
	dois := a.membro("CognitivoTetoDois Ltda", false)
	a.pedirOK(um.token, "a")
	a.pedirOK(um.token, "b")
	a.pedirOK(dois.token, "c")
	p := a.erro(422, "COGNITIVO.TETO_DIARIO", dois.token, "POST", "/cognitivo/interpretar", `{"texto":"d"}`)
	if p.Detail != "A Lia atingiu o limite de pedidos de hoje. Amanhã libera de novo." {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	// o pedido recusado pelo teto não gasta a cota da empresa
	if n := a.pedidosGravados(dois.empresa); n != 1 {
		t.Fatalf("pedidos da empresa dois: %d", n)
	}
	// o provedor fora devolve também o teto: com o teto cheio, a falha não pode deixar o dia preso
	a.m.cfg.PedidosGlobaisPorDia = 4
	a.modelo.mu.Lock()
	a.modelo.falha = errors.New("fora do ar")
	a.modelo.mu.Unlock()
	if rec := a.pedir(dois.token, "e"); rec.Code < 500 {
		t.Fatalf("provedor fora: %d %s", rec.Code, rec.Body.String())
	}
	a.modelo.mu.Lock()
	a.modelo.falha = nil
	a.modelo.mu.Unlock()
	a.pedirOK(dois.token, "f")
}

func TestComALicencaOSaldoDoMesAcabaEOPacoteDoOperadorLibera(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoSaldo Ltda", true, "COGNITIVO_VISUALIZAR")
	a.pedirOK(m.token, "a")
	a.pedirOK(m.token, "b")
	p := a.erro(422, "COGNITIVO.SALDO_ESGOTADO", m.token, "POST", "/cognitivo/interpretar", `{"texto":"c"}`)
	if p.Detail != "Os pedidos da Lia deste mês acabaram. O saldo renova em 01/01; para continuar antes disso, "+
		"compre um pacote de pedidos." {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	var st statusResposta
	a.ok(200, m.token, "GET", "/cognitivo/status", "", &st)
	if st.Saldo.UsadosDoMes != 2 || st.Saldo.Disponivel != 0 {
		t.Fatalf("saldo: %+v", st.Saldo)
	}
	rec := a.lancarPacote(m.empresa, `{"quantidade":200,"valor":9.90,"observacao":" Pix "}`)
	if rec.Code != 201 {
		t.Fatalf("pacote: %d %s", rec.Code, rec.Body.String())
	}
	var pac map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &pac)
	id, _ := pac["id"].(string)
	want := `{"id":"` + id + `","quantidade":200,"restante":200,"validoAte":"2027-12-07","valor":9.90,"cortesia":false,` +
		`"observacao":"Pix","criadoEm":"2026-12-07T12:00:00Z","vencido":false}`
	if strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("pacote: %s", rec.Body.String())
	}
	a.pedirOK(m.token, "c")
	corpo := a.ok(200, a.operador("GESTAO_DO_NEGOCIO_VISUALIZAR"), "GET", "/operacao/empresas/"+m.empresa.String()+"/lia", "", nil)
	want = `{"empresaId":"` + m.empresa.String() + `","razaoSocial":"CognitivoSaldo Ltda","franquiaDoMes":2,"usadosDoMes":2,` +
		`"restanteDoMes":0,"emPacotes":199,"disponivel":199,"renovaEm":"2027-01-01","pacotes":[{"id":"` + id +
		`","quantidade":200,"restante":199,"validoAte":"2027-12-07","valor":9.90,"cortesia":false,"observacao":"Pix",` +
		`"criadoEm":"2026-12-07T12:00:00Z","vencido":false}]}`
	if corpo != want {
		t.Fatalf("lia da empresa: %s", corpo)
	}
	if n := a.pedidosGravados(m.empresa); n != 3 {
		t.Fatalf("o recusado não conta: %d", n)
	}
}

func TestFranquiaDoPlanoEPacoteQueVenceAntesEVencido(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoPlano Ltda", true, "COGNITIVO_VISUALIZAR")
	a.licencas.porMes[m.empresa] = 0 // o plano não dá franquia: só pacote
	a.lancarPacote(m.empresa, `{"quantidade":1,"validoAte":"2027-06-30","cortesia":true,"valor":10}`)
	a.relogio.Avancar(time.Minute)
	a.lancarPacote(m.empresa, `{"quantidade":1,"validoAte":"2026-12-10"}`)
	a.relogio.Avancar(time.Minute)
	a.lancarPacote(m.empresa, `{"quantidade":5,"validoAte":"2026-12-07"}`) // vence hoje: ainda vale
	var lia struct {
		FranquiaDoMes int `json:"franquiaDoMes"`
		EmPacotes     int `json:"emPacotes"`
		Pacotes       []struct {
			Restante  int     `json:"restante"`
			ValidoAte string  `json:"validoAte"`
			Valor     *string `json:"valor"`
			Cortesia  bool    `json:"cortesia"`
			Vencido   bool    `json:"vencido"`
		} `json:"pacotes"`
	}
	operador := a.operador("GESTAO_DO_NEGOCIO_VISUALIZAR")
	a.ok(200, operador, "GET", "/operacao/empresas/"+m.empresa.String()+"/lia", "", &lia)
	if lia.FranquiaDoMes != 0 || lia.EmPacotes != 7 || len(lia.Pacotes) != 3 || lia.Pacotes[0].ValidoAte != "2026-12-07" ||
		!lia.Pacotes[2].Cortesia || lia.Pacotes[2].Valor != nil {
		t.Fatalf("lia: %+v", lia)
	}
	a.pedirOK(m.token, "a") // gasta do que vence hoje
	a.relogio.Avancar(24 * time.Hour)
	operador = a.operador("GESTAO_DO_NEGOCIO_VISUALIZAR")
	m.token = a.token(uuid.New(), m.empresa, []string{"COGNITIVO_VISUALIZAR"})
	a.ok(200, operador, "GET", "/operacao/empresas/"+m.empresa.String()+"/lia", "", &lia)
	if lia.EmPacotes != 2 || lia.Pacotes[0].Restante != 4 || !lia.Pacotes[0].Vencido {
		t.Fatalf("depois de vencer: %+v", lia)
	}
	a.pedirOK(m.token, "b") // o de 10/12
	a.pedirOK(m.token, "c") // o de cortesia
	a.erro(422, "COGNITIVO.SALDO_ESGOTADO", m.token, "POST", "/cognitivo/interpretar", `{"texto":"d"}`)
}

func TestProvedorForaDevolveCotaESaldo(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoFora Ltda", true, "COGNITIVO_VISUALIZAR")
	a.modelo.falha = indisponivel("Gemini respondeu 503", nil)
	rec := a.pedir(m.token, "a")
	want := `{"type":"about:blank","title":"Assistente indisponível","status":503,"detail":"O assistente não ` +
		`conseguiu falar com o provedor agora. Tente de novo em instantes.","instance":"/cognitivo/interpretar",` +
		`"codigo":"COGNITIVO.INDISPONIVEL"}`
	if rec.Code != 503 || rec.Header().Get("Retry-After") != "30" || strings.TrimSpace(rec.Body.String()) != want ||
		rec.Header().Get("Content-Type") != "application/problem+json" {
		t.Fatalf("indisponível: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
	if n := a.pedidosGravados(m.empresa); n != 0 {
		t.Fatalf("a cota devia voltar: %d", n)
	}
	var st statusResposta
	a.ok(200, m.token, "GET", "/cognitivo/status", "", &st)
	if st.Saldo.UsadosDoMes != 0 {
		t.Fatalf("o saldo devia voltar: %+v", st.Saldo)
	}
	// do pacote também
	a.licencas.porMes[m.empresa] = 0
	a.lancarPacote(m.empresa, `{"quantidade":1}`)
	a.pedir(m.token, "b")
	a.ok(200, m.token, "GET", "/cognitivo/status", "", &st)
	if st.Saldo.EmPacotes != 1 {
		t.Fatalf("o pacote devia voltar: %+v", st.Saldo)
	}
	// erro que não é do provedor também devolve, mas vira 500
	a.modelo.falha = errors.New("bug")
	if rec := a.pedir(m.token, "c"); rec.Code != 500 {
		t.Fatalf("bug: %d", rec.Code)
	}
	if n := a.pedidosGravados(m.empresa); n != 0 {
		t.Fatalf("a cota devia voltar: %d", n)
	}
}

func TestSemChaveOAssistenteFicaDesligado(t *testing.T) {
	a := montar(t)
	a.modelo.ativo = false
	m := a.membro("CognitivoDesligado Ltda", true, "COGNITIVO_VISUALIZAR", "GESTAO_FINANCEIRA_EDITAR")
	var st statusResposta
	a.ok(200, m.token, "GET", "/cognitivo/status", "", &st)
	if st.Ativo || len(st.Acoes) != 0 || !st.Licenciado {
		t.Fatalf("status: %+v", st)
	}
	p := a.erro(422, "COGNITIVO.DESLIGADO", m.token, "POST", "/cognitivo/interpretar", `{"texto":"despesa de 130"}`)
	if p.Detail != "O ModulAI Cognitivo não está ligado neste ambiente." {
		t.Fatalf("detalhe: %q", p.Detail)
	}
}

func TestTextoVazioDa400ComOCampoEGrandeDa422(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoVazio Ltda", false)
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", m.token, "POST", "/cognitivo/interpretar", `{"texto":" "}`)
	if len(p.Campos) != 1 || p.Campos[0].Campo != "texto" || p.Campos[0].Mensagem != "escreva o pedido" {
		t.Fatalf("campos: %+v", p.Campos)
	}
	a.erro(400, "COMUM.DADOS_INVALIDOS", m.token, "POST", "/cognitivo/interpretar", `{}`)
	p = a.erro(422, "COGNITIVO.TEXTO_INVALIDO", m.token, "POST", "/cognitivo/interpretar",
		`{"texto":"`+strings.Repeat("a", 1001)+`"}`)
	if p.Detail != "Escreva o pedido com até 1000 caracteres." {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	a.pedirOK(m.token, "  "+strings.Repeat("á", 1000)+"  ")
	if got := a.modelo.textos[len(a.modelo.textos)-1]; got != strings.Repeat("á", 1000) {
		t.Fatal("o texto vai sem os espaços das pontas")
	}
}

// Isolamento: o uso, a franquia e os pacotes de uma empresa não aparecem nem gastam na outra.
func TestEmpresasNaoSeMisturam(t *testing.T) {
	a := montar(t)
	x := a.membro("Empresa X Ltda", true, "COGNITIVO_VISUALIZAR")
	y := a.membro("Empresa Y Ltda", true, "COGNITIVO_VISUALIZAR")
	a.lancarPacote(x.empresa, `{"quantidade":10}`)
	a.pedirOK(x.token, "a")
	a.pedirOK(x.token, "b")
	a.pedirOK(x.token, "c") // do pacote de X
	var sx, sy statusResposta
	a.ok(200, x.token, "GET", "/cognitivo/status", "", &sx)
	a.ok(200, y.token, "GET", "/cognitivo/status", "", &sy)
	if sx.Saldo.UsadosDoMes != 2 || sx.Saldo.EmPacotes != 9 {
		t.Fatalf("X: %+v", sx.Saldo)
	}
	if sy.Saldo.UsadosDoMes != 0 || sy.Saldo.EmPacotes != 0 || sy.Saldo.Disponivel != 2 {
		t.Fatalf("Y: %+v", sy.Saldo)
	}
	if a.pedidosGravados(y.empresa) != 0 || a.pedidosGravados(x.empresa) != 3 {
		t.Fatal("uso misturado")
	}
	var lia struct {
		Pacotes []json.RawMessage `json:"pacotes"`
	}
	a.ok(200, a.operador("GESTAO_DO_NEGOCIO_VISUALIZAR"), "GET", "/operacao/empresas/"+y.empresa.String()+"/lia", "", &lia)
	if len(lia.Pacotes) != 0 {
		t.Fatalf("Y vê pacotes de X: %v", lia.Pacotes)
	}
	// a limpeza de Y (com uso e franquia gravados) não apaga nada de X
	a.pedirOK(y.token, "y")
	n, err := a.m.LimparEmpresa(context.Background(), tenant.DaRotina(y.empresa), 25)
	if err != nil || n == 0 {
		t.Fatalf("limpeza de Y: %d %v", n, err)
	}
	for {
		n, err := a.m.LimparEmpresa(context.Background(), tenant.DaRotina(y.empresa), 25)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	a.ok(200, x.token, "GET", "/cognitivo/status", "", &sx)
	if sx.Saldo.EmPacotes != 9 || a.pedidosGravados(x.empresa) != 3 || a.pedidosGravados(y.empresa) != 0 {
		t.Fatalf("X depois da limpeza de Y: %+v", sx.Saldo)
	}
}

// Pedidos simultâneos não passam juntos da cota (a reserva é uma gravação condicional).
func TestPedidosSimultaneosRespeitamACota(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoCorrida Ltda", true, "COGNITIVO_VISUALIZAR")
	a.licencas.porMes[m.empresa] = 100
	var wg sync.WaitGroup
	codigos := make([]int, 8)
	for i := range codigos {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codigos[i] = a.pedir(m.token, "pedido").Code
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, c := range codigos {
		if c == 200 {
			ok++
		} else if c != 422 {
			t.Fatalf("status inesperado: %v", codigos)
		}
	}
	if ok != 3 || a.pedidosGravados(m.empresa) != 3 {
		t.Fatalf("passaram %d (%v)", ok, codigos)
	}
}

// O saldo também: com 1 de franquia e 1 de pacote, só 2 de 6 pedidos simultâneos passam.
func TestSaldoSimultaneoNaoPassaDoLimite(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoCorridaSaldo Ltda", true, "COGNITIVO_VISUALIZAR")
	a.licencas.porMes[m.empresa] = 1
	a.m.cfg.PedidosPorDia = 100
	a.lancarPacote(m.empresa, `{"quantidade":1}`)
	var wg sync.WaitGroup
	codigos := make([]int, 6)
	for i := range codigos {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codigos[i] = a.pedir(m.token, "pedido").Code
		}(i)
	}
	wg.Wait()
	if n := slices.Index(codigos, 200); n < 0 || len(slices.DeleteFunc(slices.Clone(codigos), func(c int) bool { return c != 200 })) != 2 {
		t.Fatalf("passaram: %v", codigos)
	}
}

func TestGestaoDaLiaAcessoEErros(t *testing.T) {
	a := montar(t)
	m := a.membro("CognitivoPacoteRuim Ltda", true)
	caminho := "/operacao/empresas/" + m.empresa.String() + "/lia"
	editor := a.operador("GESTAO_DO_NEGOCIO_EDITAR")
	p := a.erro(422, "COGNITIVO.PACOTE_INVALIDO", editor, "POST", caminho+"/pacotes", `{"quantidade":10,"validoAte":"2000-01-01"}`)
	if p.Detail != "A validade do pacote não pode ser antes de hoje." {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", editor, "POST", caminho+"/pacotes", `{"quantidade":0,"valor":-1,"observacao":"`+strings.Repeat("x", 301)+`"}`)
	esperados := map[string]string{"quantidade": "quantidade deve ser ao menos 1", "valor": "valor não pode ser negativo",
		"observacao": "observação deve ter no máximo 300 caracteres"}
	if len(p.Campos) != 3 {
		t.Fatalf("campos: %+v", p.Campos)
	}
	for _, c := range p.Campos {
		if esperados[c.Campo] != c.Mensagem {
			t.Fatalf("campo: %+v", c)
		}
	}
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", editor, "POST", caminho+"/pacotes", `{}`)
	if p.Campos[0].Mensagem != "quantidade é obrigatória" {
		t.Fatalf("campos: %+v", p.Campos)
	}
	a.erro(400, "COMUM.DADOS_INVALIDOS", editor, "POST", caminho+"/pacotes", `{"quantidade":100001}`)
	p = a.erro(422, "COMUM.DINHEIRO_INVALIDO", editor, "POST", caminho+"/pacotes", `{"quantidade":1,"valor":1.005}`)
	if p.Detail != "Valor monetário com mais de 2 casas decimais: 1.005" {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	a.erro(422, "COMUM.DINHEIRO_INVALIDO", editor, "POST", caminho+"/pacotes", `{"quantidade":1,"valor":10000000000000}`)
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", editor, "POST", caminho+"/pacotes", `{"quantidade":1,"validoAte":"amanhã"}`)
	outra := uuid.New()
	p = a.erro(404, "OPERACAO.EMPRESA_NAO_ENCONTRADA", editor, "POST", "/operacao/empresas/"+outra.String()+"/lia/pacotes", `{"quantidade":10}`)
	if p.Detail != "Empresa não encontrada: "+outra.String() {
		t.Fatalf("detalhe: %q", p.Detail)
	}
	a.erro(404, "OPERACAO.EMPRESA_NAO_ENCONTRADA", a.operador("GESTAO_DO_NEGOCIO_VISUALIZAR"), "GET", "/operacao/empresas/"+outra.String()+"/lia", "")
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", editor, "POST", "/operacao/empresas/xyz/lia/pacotes", `{"quantidade":10}`)
	// acessos: VISUALIZAR não lança; membro de empresa não usa a gestão (nem com o acesso)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.operador("GESTAO_DO_NEGOCIO_VISUALIZAR"), "POST", caminho+"/pacotes", `{"quantidade":10}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", editor, "GET", caminho, "")
	membroComAcesso := a.token(uuid.New(), m.empresa, []string{"GESTAO_DO_NEGOCIO_VISUALIZAR"})
	a.erro(403, "COMUM.ACESSO_NEGADO", membroComAcesso, "GET", caminho, "")
	// cortesia ignora o valor; nada lançado acima
	var st statusResposta
	a.ok(200, m.token, "GET", "/cognitivo/status", "", &st)
	if st.Saldo.EmPacotes != 0 {
		t.Fatalf("saldo: %+v", st.Saldo)
	}
}

func TestValidadePadraoComoOPlusMonthsDoJava(t *testing.T) {
	for _, c := range []struct{ de, ate string }{
		{"2026-12-07", "2027-12-07"}, {"2028-02-29", "2029-02-28"}, {"2027-01-31", "2028-01-31"},
	} {
		dia, _ := time.Parse(formatoDeDia, c.de)
		if got := maisMeses(dia, 12).Format(formatoDeDia); got != c.ate {
			t.Errorf("%s + 12 meses: %s, esperava %s", c.de, got, c.ate)
		}
	}
	jan31, _ := time.Parse(formatoDeDia, "2027-01-31")
	if got := maisMeses(jan31, 1).Format(formatoDeDia); got != "2027-02-28" {
		t.Errorf("31/01 + 1 mês: %s", got)
	}
}
