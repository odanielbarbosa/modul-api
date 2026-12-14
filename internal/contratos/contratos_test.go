package contratos

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/email"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// conferenciaVigente aceita todo token (o módulo plataforma não entra nestes testes).
type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

// licencas: por módulo, para todas as empresas, menos as desligadas.
type licencas struct {
	mu          sync.Mutex
	desligados  map[string]bool
	semContrato map[string]bool // empresas sem o módulo CONTRATOS
}

func (l *licencas) Vigente(_ context.Context, e tenant.EmpresaID, modulo string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if modulo == Codigo && l.semContrato[e.String()] {
		return false, nil
	}
	return !l.desligados[modulo], nil
}

func (l *licencas) ligar(modulo string, ligado bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.desligados[modulo] = !ligado
}

type usuariosFalsos struct {
	nomes  map[string]string
	emails map[string][]string // empresa → e-mails com CONTRATOS_EDITAR
}

func (u usuariosFalsos) Nome(_ context.Context, id string) (string, bool, error) {
	n, ok := u.nomes[id]
	return n, ok, nil
}

func (u usuariosFalsos) EmailsAtivosComAcesso(_ context.Context, e tenant.EmpresaID, acesso string) ([]string, error) {
	if acesso != AcessoEditar {
		return nil, nil
	}
	return u.emails[e.String()], nil
}

// financeiroFalso é a porta do Financeiro em memória.
type financeiroFalso struct {
	mu             sync.Mutex
	centrosDeCusto map[string]string // empresa|centro de custo → nome
	contas         map[string][]*contaFalsa
	lancados       []financeiroapi.ParcelasDoContrato
	// medições: a conta de cada uma por id (empresa|conta) e os pedidos recebidos
	porID            map[string]*contaFalsa
	medicoesLancadas []financeiroapi.ContaDaMedicao
}

type contaFalsa struct {
	vencimento string
	centavos   int64
	situacao   string
}

func novoFinanceiro() *financeiroFalso {
	return &financeiroFalso{centrosDeCusto: map[string]string{}, contas: map[string][]*contaFalsa{}}
}

func (f *financeiroFalso) NomeDoCentroDeCusto(_ context.Context, e tenant.EmpresaID, centroDeCusto string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.centrosDeCusto[e.String()+"|"+centroDeCusto]
	return n, ok, nil
}

func (f *financeiroFalso) LancarParcelasDoContrato(ctx context.Context, e tenant.EmpresaID, p financeiroapi.ParcelasDoContrato) (financeiroapi.ContasDoContrato, error) {
	f.mu.Lock()
	f.lancados = append(f.lancados, p)
	for _, parcela := range p.Parcelas {
		f.contas[e.String()+"|"+p.ContratoID] = append(f.contas[e.String()+"|"+p.ContratoID],
			&contaFalsa{parcela.Vencimento, parcela.Centavos, "PENDENTE"})
	}
	f.mu.Unlock()
	return f.ContasDoContrato(ctx, e, p.ContratoID)
}

func (f *financeiroFalso) ContasDoContrato(_ context.Context, e tenant.EmpresaID, contrato string) (financeiroapi.ContasDoContrato, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var r financeiroapi.ContasDoContrato
	for _, c := range f.contas[e.String()+"|"+contrato] {
		switch c.situacao {
		case "CANCELADO":
			continue
		case "PAGO":
			r.Pagas++
			r.ValorPago += c.centavos
		default:
			r.Pendentes++
			r.ValorPendente += c.centavos
			if r.ProximoVencimento == "" || c.vencimento < r.ProximoVencimento {
				r.ProximoVencimento = c.vencimento
			}
		}
		r.Quantidade++
	}
	return r, nil
}

func (f *financeiroFalso) CancelarContasDoContratoDepoisDe(_ context.Context, e tenant.EmpresaID, contrato, data string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.contas[e.String()+"|"+contrato] {
		if c.situacao == "PENDENTE" && c.vencimento > data {
			c.situacao = "CANCELADO"
			n++
		}
	}
	return n, nil
}

// carteiro guarda os e-mails entregues pela fila.
type carteiro struct {
	mu       sync.Mutex
	enviados []email.Mensagem
}

func (c *carteiro) Enviar(_ context.Context, m email.Mensagem) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.enviados = append(c.enviados, m)
	return nil
}

func (c *carteiro) todos() []email.Mensagem {
	c.mu.Lock()
	defer c.mu.Unlock()
	lista := append([]email.Mensagem{}, c.enviados...)
	sort.SliceStable(lista, func(i, j int) bool {
		if lista[i].Assunto != lista[j].Assunto {
			return lista[i].Assunto < lista[j].Assunto
		}
		return lista[i].Para < lista[j].Para
	})
	return lista
}

type ambiente struct {
	t          *testing.T
	h          http.Handler
	m          *Modulo
	fila       *fila.Fila
	relogio    *relogio.Fixo
	licencas   *licencas
	financeiro *financeiroFalso
	carteiro   *carteiro
	usuarios   usuariosFalsos
	emissor    *auth.Emissor
	// tokens: A e B são duas empresas com acesso total; leitor (empresa A) só visualiza.
	a, b, leitor       string
	empresaA, empresaB uuid.UUID
	usuarioA           uuid.UUID
	trilha             *trilhaFalsa
}

func montar(t *testing.T, arqs arquivos.Arquivos) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) // 9h em São Paulo
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	d := app.NovasDeps(c, r, emissor)
	a := &ambiente{t: t, fila: d.Fila, relogio: r, emissor: emissor, empresaA: uuid.New(), empresaB: uuid.New(),
		usuarioA: uuid.New(), financeiro: novoFinanceiro(), carteiro: &carteiro{},
		licencas: &licencas{desligados: map[string]bool{}, semContrato: map[string]bool{}}}
	a.trilha = &trilhaFalsa{c: c}
	a.usuarios = usuariosFalsos{nomes: map[string]string{a.usuarioA.String(): "Ana Souza"},
		emails: map[string][]string{}}
	email.Registrar(d.Fila, a.carteiro)
	a.m = Novo(Deps{Dynamo: c, Relogio: r, Fila: d.Fila, Travas: d.Travas, Arquivos: arqs, Licencas: a.licencas,
		Usuarios: a.usuarios, Financeiro: a.financeiro, Indices: SerieDeExemplo{Relogio: r}, Auditoria: a.trilha,
		Empresas: empresaFalsa{}},
		Config{URLDoApp: "https://app.modul.com.br/"})
	a.trilha.tabela = a.m.tabela
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, a.m)
	todos := []string{AcessoVisualizar, AcessoEditar}
	a.a = a.token(a.usuarioA, a.empresaA, todos)
	a.b = a.token(uuid.New(), a.empresaB, todos)
	a.leitor = a.token(uuid.New(), a.empresaA, []string{AcessoVisualizar})
	return a
}

func (a *ambiente) token(usuario, empresa uuid.UUID, acessos []string) string {
	a.t.Helper()
	tok, err := a.emissor.Emitir(auth.DadosDoToken{UsuarioID: usuario, EmpresaID: empresa, Acessos: acessos})
	if err != nil {
		a.t.Fatal(err)
	}
	return tok.Token
}

func (a *ambiente) chamar(token, metodo, caminho, corpo string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(metodo, raiz+caminho, strings.NewReader(corpo))
	if corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

// ok chama e exige o status; devolve o corpo decodificado em destino (se não for nil).
func (a *ambiente) ok(status int, token, metodo, caminho, corpo string, destino any) *httptest.ResponseRecorder {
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
	return rec
}

// erro chama e exige status e código do ProblemDetail; devolve o problema.
func (a *ambiente) erro(status int, codigo, token, metodo, caminho, corpo string) erros.Problema {
	a.t.Helper()
	rec := a.chamar(token, metodo, caminho, corpo)
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != status || p.Codigo != codigo {
		a.t.Fatalf("%s %s %s: esperava %d %s, veio %d %s", metodo, caminho, corpo, status, codigo, rec.Code, rec.Body.String())
	}
	return p
}

// regra exige o 422 com código e mensagem.
func (a *ambiente) regra(codigo, mensagem, token, metodo, caminho, corpo string) {
	a.t.Helper()
	p := a.erro(422, codigo, token, metodo, caminho, corpo)
	if p.Detail != mensagem {
		a.t.Fatalf("%s %s: mensagem %q, esperava %q", metodo, caminho, p.Detail, mensagem)
	}
}

func temCampo(p erros.Problema, campo, mensagem string) bool {
	for _, c := range p.Campos {
		if c.Campo == campo && c.Mensagem == mensagem {
			return true
		}
	}
	return false
}

func (a *ambiente) processarFila() {
	a.t.Helper()
	if _, err := a.fila.ProcessarVencidas(context.Background()); err != nil {
		a.t.Fatal(err)
	}
}

type contratoJSON struct {
	ID                   string  `json:"id"`
	Numero               int64   `json:"numero"`
	Valor                *string `json:"-"`
	Situacao             string  `json:"situacao"`
	Versao               int64   `json:"versao"`
	DataFim              *string `json:"dataFim"`
	ProximoReajusteEm    *string `json:"proximoReajusteEm"`
	UltimoReajusteEm     *string `json:"ultimoReajusteEm"`
	ReajusteDisponivelEm *string `json:"reajusteDisponivelEm"`
	EncerradoEm          *string `json:"encerradoEm"`
	CentroDeCustoID      *string `json:"centroDeCustoId"`
}

func (a *ambiente) criar(token, corpo string) contratoJSON {
	a.t.Helper()
	var c contratoJSON
	a.ok(201, token, "POST", "", corpo, &c)
	return c
}

func corpo(rec *httptest.ResponseRecorder) string { return strings.TrimSuffix(rec.Body.String(), "\n") }

var uuidNoTexto = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// valorDe lê o "valor" cru do JSON (para conferir as casas decimais).
func valorDe(rec *httptest.ResponseRecorder, campo string) string {
	var bruto map[string]json.RawMessage
	_ = json.Unmarshal(rec.Body.Bytes(), &bruto)
	return string(bruto[campo])
}

const corpoCompleto = `{"tipo":"fornecedor","titulo":"  Locação de andaime ","parte":{"nome":" Andaimes Silva ",` +
	`"documento":"11.222.333/0001-81","email":" Contato@Silva.com "},"valor":1500,"periodicidade":"mensal",` +
	`"dataInicio":"2026-01-10","dataFim":"2027-01-09","renovacaoAutomatica":true,"mesesDeRenovacao":12,` +
	`"indiceDeReajuste":"ipca","diasDeAviso":45,"emailDeAviso":"Financeiro@Empresa.com","observacoes":"  "}`

// ---------------------------------------------------------------------------------------------------------------

func TestCriarEBuscar(t *testing.T) {
	a := montar(t, nil)
	rec := a.ok(201, a.a, "POST", "", corpoCompleto, nil)
	id := uuidNoTexto.FindString(rec.Body.String())
	esperado := `{"id":"` + id + `","numero":1,"tipo":"FORNECEDOR","titulo":"Locação de andaime",` +
		`"parte":{"nome":"Andaimes Silva","documento":"11222333000181","email":"contato@silva.com"},` +
		`"valor":1500.00,"periodicidade":"MENSAL","dataInicio":"2026-01-10","dataFim":"2027-01-09",` +
		`"renovacaoAutomatica":true,"mesesDeRenovacao":12,"indiceDeReajuste":"IPCA","diasDeAviso":45,` +
		`"emailDeAviso":"financeiro@empresa.com","observacoes":null,"situacao":"A_VENCER","encerradoEm":null,` +
		`"motivoDoEncerramento":null,"criadoEm":"2026-12-07T12:00:00Z","versao":0,"proximoReajusteEm":"2027-01-10",` +
		`"ultimoReajusteEm":null,"centroDeCustoId":null,"reajusteDisponivelEm":"2026-11-11",` +
		`"comoCobra":"PARCELAS","retencaoPercentual":null}`
	if corpo(rec) != esperado {
		t.Fatalf("criar:\n%s\nesperava\n%s", corpo(rec), esperado)
	}
	if rec.Header().Get("Location") != "/contratos/"+id {
		t.Fatalf("Location: %q", rec.Header().Get("Location"))
	}
	if got := corpo(a.ok(200, a.leitor, "GET", "/"+id, "", nil)); got != esperado {
		t.Fatalf("buscar:\n%s", got)
	}

	rec = a.ok(201, a.a, "POST", "", `{"tipo":"CLIENTE","titulo":"Suporte","parte":{"nome":"ACME"},"dataInicio":"2027-01-01"}`, nil)
	id2 := uuidNoTexto.FindString(rec.Body.String())
	esperado2 := `{"id":"` + id2 + `","numero":2,"tipo":"CLIENTE","titulo":"Suporte",` +
		`"parte":{"nome":"ACME","documento":null,"email":null},"valor":null,"periodicidade":null,` +
		`"dataInicio":"2027-01-01","dataFim":null,"renovacaoAutomatica":false,"mesesDeRenovacao":null,` +
		`"indiceDeReajuste":"NENHUM","diasDeAviso":30,"emailDeAviso":null,"observacoes":null,"situacao":"A_INICIAR",` +
		`"encerradoEm":null,"motivoDoEncerramento":null,"criadoEm":"2026-12-07T12:00:00Z","versao":0,` +
		`"proximoReajusteEm":null,"ultimoReajusteEm":null,"centroDeCustoId":null,"reajusteDisponivelEm":null,` +
		`"comoCobra":"PARCELAS","retencaoPercentual":null}`
	if corpo(rec) != esperado2 {
		t.Fatalf("criar mínimo:\n%s", corpo(rec))
	}
	// valor sem periodicidade = UNICO; renovação desligada ignora os meses
	rec = a.ok(201, a.a, "POST", "", `{"tipo":"OUTRO","titulo":"x","parte":{"nome":"y"},"valor":"10.5",`+
		`"dataInicio":"2026-01-01","mesesDeRenovacao":7,"renovacaoAutomatica":false}`, nil)
	if !strings.Contains(corpo(rec), `"valor":10.50,"periodicidade":"UNICO"`) ||
		!strings.Contains(corpo(rec), `"mesesDeRenovacao":null`) || !strings.Contains(corpo(rec), `"numero":3`) {
		t.Fatalf("único: %s", corpo(rec))
	}
	// a outra empresa tem a própria sequência
	if c := a.criar(a.b, `{"tipo":"OUTRO","titulo":"x","parte":{"nome":"y"},"dataInicio":"2026-01-01"}`); c.Numero != 1 {
		t.Fatalf("sequência da empresa B: %d", c.Numero)
	}
}

func TestValidacao(t *testing.T) {
	a := montar(t, nil)
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "", `{"titulo":"`+strings.Repeat("x", 201)+`","valor":-1,`+
		`"diasDeAviso":366,"emailDeAviso":"`+strings.Repeat("e", 255)+`","observacoes":"`+strings.Repeat("o", 2001)+`"}`)
	for campo, msg := range map[string]string{
		"tipo":         "tipo é obrigatório (CLIENTE, FORNECEDOR, PARCEIRO ou OUTRO)",
		"titulo":       "objeto deve ter no máximo 200 caracteres",
		"parte":        "parte é obrigatória",
		"valor":        "valor não pode ser negativo",
		"dataInicio":   "data de início é obrigatória",
		"diasDeAviso":  "dias de aviso deve ser no máximo 365",
		"emailDeAviso": "e-mail de aviso deve ter no máximo 254 caracteres",
		"observacoes":  "observações devem ter no máximo 2000 caracteres",
	} {
		if !temCampo(p, campo, msg) {
			t.Errorf("faltou %s: %q em %+v", campo, msg, p.Campos)
		}
	}
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "", `{"tipo":"X","titulo":" ","parte":{"nome":"",`+
		`"documento":"123456789012345678901"},"dataInicio":"2026-01-01","diasDeAviso":-1}`)
	for campo, msg := range map[string]string{
		"titulo":          "objeto do contrato é obrigatório",
		"parte.nome":      "nome da parte é obrigatório",
		"parte.documento": "documento deve ter no máximo 20 caracteres",
		"diasDeAviso":     "dias de aviso não pode ser negativo",
	} {
		if !temCampo(p, campo, msg) {
			t.Errorf("faltou %s: %q em %+v", campo, msg, p.Campos)
		}
	}
	malformado := "O corpo da requisição está malformado ou tem um valor inválido (ex.: uma data que não existe)."
	for _, c := range []string{"", "{", `{"dataInicio":"2026-02-30"}`, `{"valor":"abc"}`, `{"centroDeCustoId":"x"}`} {
		if p := a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "POST", "", c); p.Detail != malformado {
			t.Errorf("%q: %q", c, p.Detail)
		}
	}

	base := func(trocas string) string {
		return `{"tipo":"CLIENTE","titulo":"Obra","parte":{"nome":"P"},"dataInicio":"2026-01-01"` + trocas + `}`
	}
	casos := []struct{ codigo, mensagem, corpo string }{
		{"COMUM.DATA_FORA_DO_INTERVALO", "A data 01/01/1899 está fora do intervalo aceito (de 01/01/1900 a 31/12/2199). Confira o ano.",
			`{"tipo":"CLIENTE","titulo":"Obra","parte":{"nome":"P"},"dataInicio":"1899-01-01"}`},
		{"COMUM.CPF_OU_CNPJ_INVALIDO", "CPF ou CNPJ inválido",
			`{"tipo":"CLIENTE","titulo":"Obra","parte":{"nome":"P","documento":"111.111.111-11"},"dataInicio":"2026-01-01"}`},
		{"CONTRATOS.DADOS_INVALIDOS", "E-mail da parte inválido.",
			`{"tipo":"CLIENTE","titulo":"Obra","parte":{"nome":"P","email":"sem-arroba"},"dataInicio":"2026-01-01"}`},
		{"CONTRATOS.DADOS_INVALIDOS", "Tipo inválido: cliente x. Use CLIENTE, FORNECEDOR, PARCEIRO, OUTRO.",
			`{"tipo":"cliente x","titulo":"Obra","parte":{"nome":"P"},"dataInicio":"2026-01-01"}`},
		{"COMUM.DINHEIRO_INVALIDO", "Valor monetário com mais de 2 casas decimais: 10.555", base(`,"valor":10.555`)},
		{"COMUM.DINHEIRO_INVALIDO", "Valor grande demais: o máximo é R$ 9.999.999.999.999,99.", base(`,"valor":10000000000000`)},
		{"CONTRATOS.DADOS_INVALIDOS", "Periodicidade do valor inválido: semanal. Use UNICO, MENSAL, TRIMESTRAL, SEMESTRAL, ANUAL.",
			base(`,"valor":1,"periodicidade":"semanal"`)},
		{"CONTRATOS.DADOS_INVALIDOS", "Índice de reajuste inválido: selic. Use NENHUM, IPCA, IGPM, INPC, OUTRO.",
			base(`,"indiceDeReajuste":"selic"`)},
		{"CONTRATOS.DADOS_INVALIDOS", "E-mail de aviso inválido.", base(`,"emailDeAviso":"a@b"`)},
		{"CONTRATOS.VIGENCIA_INVALIDA", "A data de fim não pode ser antes do início.", base(`,"dataFim":"2025-12-31"`)},
		{"CONTRATOS.RENOVACAO_INVALIDA", "Renovação automática exige uma data de fim.", base(`,"renovacaoAutomatica":true,"mesesDeRenovacao":12`)},
		{"CONTRATOS.RENOVACAO_INVALIDA", "Informe de 1 a 120 meses para a renovação automática.",
			base(`,"dataFim":"2026-12-31","renovacaoAutomatica":true,"mesesDeRenovacao":121`)},
		{"CONTRATOS.RENOVACAO_INVALIDA", "Informe de 1 a 120 meses para a renovação automática.",
			base(`,"dataFim":"2026-12-31","renovacaoAutomatica":true`)},
	}
	for _, c := range casos {
		a.regra(c.codigo, c.mensagem, a.a, "POST", "", c.corpo)
	}
	// valor com zeros sobrando é exato
	if rec := a.ok(201, a.a, "POST", "", base(`,"valor":10.5000`), nil); valorDe(rec, "valor") != "10.50" {
		t.Fatalf("valor: %s", corpo(rec))
	}
}

func TestIsolamentoEAcesso(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, corpoCompleto)
	nao := "Contrato " + c.ID + " não existe."
	for _, r := range []struct{ metodo, caminho, corpo string }{
		{"GET", "/" + c.ID, ""},
		{"PUT", "/" + c.ID, `{"tipo":"CLIENTE","titulo":"x","parte":{"nome":"y"},"dataInicio":"2026-01-01"}`},
		{"DELETE", "/" + c.ID, ""},
		{"POST", "/" + c.ID + "/encerrar", `{"data":"2026-12-07"}`},
		{"POST", "/" + c.ID + "/renovar", `{"novaDataFim":"2030-01-01"}`},
		{"GET", "/" + c.ID + "/reajuste", ""},
		{"POST", "/" + c.ID + "/reajustes", `{"percentual":1}`},
		{"POST", "/" + c.ID + "/aditivos", `{"descricao":"x"}`},
		{"GET", "/" + c.ID + "/alteracoes", ""},
		{"GET", "/" + c.ID + "/anexos", ""},
		{"GET", "/" + c.ID + "/contas", ""},
		{"POST", "/" + c.ID + "/contas", ""},
	} {
		if p := a.erro(404, "CONTRATOS.CONTRATO_NAO_ENCONTRADO", a.b, r.metodo, r.caminho, r.corpo); p.Detail != nao {
			t.Errorf("%s %s: %q", r.metodo, r.caminho, p.Detail)
		}
	}
	a.erro(404, "CONTRATOS.ANEXO_NAO_ENCONTRADO", a.b, "GET", "/"+c.ID+"/anexos/"+uuid.NewString(), "")
	a.erro(404, "CONTRATOS.ANEXO_NAO_ENCONTRADO", a.b, "DELETE", "/"+c.ID+"/anexos/"+uuid.NewString(), "")
	var pagina Pagina[contratoJSON]
	a.ok(200, a.b, "GET", "", "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatalf("B vê o contrato de A: %+v", pagina)
	}
	// o contrato de A continua lá
	a.ok(200, a.a, "GET", "/"+c.ID, "", nil)

	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/nao-e-uuid", "")
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "", corpoCompleto)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "DELETE", "/"+c.ID, "")
	a.ok(200, a.leitor, "GET", "/"+c.ID+"/alteracoes", "", nil)
	a.licencas.ligar(Codigo, false)
	if p := a.erro(403, "COMUM.MODULO_NAO_LICENCIADO", a.a, "GET", "", ""); p.Detail != "Empresa sem licença ativa para o módulo CONTRATOS." {
		t.Fatalf("licença: %q", p.Detail)
	}
}

func TestEditarEEncerrar(t *testing.T) {
	a := montar(t, nil)
	c := a.criar(a.a, corpoCompleto)
	editado := `{"tipo":"PARCEIRO","titulo":"Locação","parte":{"nome":"Silva"},"valor":2000,"dataInicio":"2026-01-10",` +
		`"dataFim":"2027-06-30","diasDeAviso":0,"observacoes":" obs ","versao":0}`
	var e contratoJSON
	rec := a.ok(200, a.a, "PUT", "/"+c.ID, editado, &e)
	if e.Versao != 1 || e.Situacao != Vigente || !strings.Contains(corpo(rec), `"observacoes":"obs"`) ||
		!strings.Contains(corpo(rec), `"emailDeAviso":null`) || !strings.Contains(corpo(rec), `"parte":{"nome":"Silva","documento":null,"email":null}`) {
		t.Fatalf("editar: %s", corpo(rec))
	}
	// o mesmo PUT de novo não muda nada: a versão fica (como o JPA)
	a.ok(200, a.a, "PUT", "/"+c.ID, strings.Replace(editado, `"versao":0`, `"versao":1`, 1), &e)
	if e.Versao != 1 {
		t.Fatalf("PUT sem mudança subiu a versão: %d", e.Versao)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/"+c.ID, editado)
	a.erro(404, "CONTRATOS.CONTRATO_NAO_ENCONTRADO", a.a, "PUT", "/"+uuid.NewString(), editado)

	// centro de custo: exige o Financeiro e o centro de custo da empresa
	centroDeCusto := uuid.NewString()
	a.financeiro.centrosDeCusto[a.empresaA.String()+"|"+centroDeCusto] = "Residencial Ipê"
	comCentroDeCusto := func(id string) string { return strings.Replace(editado, `"versao":0`, `"centroDeCustoId":"`+id+`"`, 1) }
	if p := a.erro(404, "CONTRATOS.CENTRO_DE_CUSTO_NAO_ENCONTRADO", a.a, "PUT", "/"+c.ID, comCentroDeCusto(uuid.Nil.String())); p.Detail != "Centro de custo não encontrado: "+uuid.Nil.String() {
		t.Fatalf("centro de custo: %q", p.Detail)
	}
	a.erro(404, "CONTRATOS.CENTRO_DE_CUSTO_NAO_ENCONTRADO", a.b, "POST", "", comCentroDeCusto(centroDeCusto)) // centro de custo de outra empresa
	a.ok(200, a.a, "PUT", "/"+c.ID, comCentroDeCusto(centroDeCusto), &e)
	if e.CentroDeCustoID == nil || *e.CentroDeCustoID != centroDeCusto || e.Versao != 2 {
		t.Fatalf("centro de custo ligado: %+v", e)
	}
	var pagina Pagina[contratoJSON]
	a.ok(200, a.a, "GET", "?centroDeCustoId="+centroDeCusto, "", &pagina)
	if pagina.TotalItens != 1 {
		t.Fatalf("filtro por centro de custo: %d", pagina.TotalItens)
	}
	a.licencas.ligar(ModuloFinanceiro, false)
	a.regra("CONTRATOS.FINANCEIRO_INDISPONIVEL", "Ligar o contrato a centros de custo e contas exige o módulo Financeiro.",
		a.a, "PUT", "/"+c.ID, comCentroDeCusto(centroDeCusto))
	a.licencas.ligar(ModuloFinanceiro, true)

	// encerrar
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/"+c.ID+"/encerrar", `{"motivo":"`+strings.Repeat("m", 501)+`"}`)
	a.regra("CONTRATOS.DADOS_INVALIDOS", "O encerramento não pode ser antes do início do contrato.", a.a, "POST",
		"/"+c.ID+"/encerrar", `{"data":"2026-01-09"}`)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "POST", "/"+c.ID+"/encerrar", `{"data":"2026-12-07","versao":1}`)
	rec = a.ok(200, a.a, "POST", "/"+c.ID+"/encerrar", `{"data":"2026-12-07","motivo":"  Distrato  ","versao":2}`, &e)
	if e.Situacao != Encerrado || *e.EncerradoEm != "2026-12-07" || e.Versao != 3 ||
		!strings.Contains(corpo(rec), `"motivoDoEncerramento":"Distrato"`) || e.ProximoReajusteEm != nil ||
		e.ReajusteDisponivelEm != nil {
		t.Fatalf("encerrado: %s", corpo(rec))
	}
	a.regra("CONTRATOS.CONTRATO_ENCERRADO", "O contrato 1 está encerrado.", a.a, "PUT", "/"+c.ID, comCentroDeCusto(centroDeCusto))
	a.regra("CONTRATOS.CONTRATO_ENCERRADO", "O contrato 1 está encerrado.", a.a, "POST", "/"+c.ID+"/encerrar", `{"data":"2026-12-07"}`)
	a.regra("CONTRATOS.CONTRATO_ENCERRADO", "O contrato 1 está encerrado.", a.a, "POST", "/"+c.ID+"/renovar", `{"novaDataFim":"2030-01-01"}`)
	a.regra("CONTRATOS.CONTRATO_ENCERRADO", "O contrato 1 está encerrado.", a.a, "POST", "/"+c.ID+"/aditivos", `{"descricao":"x"}`)
	a.regra("CONTRATOS.CONTRATO_ENCERRADO", "O contrato 1 está encerrado.", a.a, "GET", "/"+c.ID+"/reajuste", "")

	// excluir: 204, depois 404
	a.ok(204, a.a, "DELETE", "/"+c.ID, "", nil)
	a.erro(404, "CONTRATOS.CONTRATO_NAO_ENCONTRADO", a.a, "GET", "/"+c.ID, "")
	a.erro(404, "CONTRATOS.CONTRATO_NAO_ENCONTRADO", a.a, "DELETE", "/"+c.ID, "")
}

func TestListagem(t *testing.T) {
	a := montar(t, nil)
	criar := func(tipo, titulo, parte, inicio, fim string) string {
		c := `{"tipo":"` + tipo + `","titulo":"` + titulo + `","parte":{"nome":"` + parte + `"},"dataInicio":"` + inicio + `"`
		if fim != "" {
			c += `,"dataFim":"` + fim + `"`
		}
		a.relogio.Avancar(time.Second)
		return a.criar(a.a, c+`}`).ID
	}
	criar("CLIENTE", "Manutenção predial", "Zeta Ltda", "2026-01-01", "2027-12-31") // 1 vigente
	criar("FORNECEDOR", "aluguel 50%_off", "beta", "2026-01-01", "2026-12-20")      // 2 a vencer
	criar("FORNECEDOR", "Limpeza", "Alfa", "2025-01-01", "2026-11-30")              // 3 vencido
	criar("PARCEIRO", "Parceria", "Gama", "2027-01-01", "2028-01-01")               // 4 a iniciar
	criar("OUTRO", "Comodato", "delta", "2025-01-01", "")                           // 5 vigente sem fim
	numeros := func(q string) []int64 {
		var p Pagina[contratoJSON]
		a.ok(200, a.a, "GET", q, "", &p)
		var n []int64
		for _, c := range p.Itens {
			n = append(n, c.Numero)
		}
		return n
	}
	confere := func(q string, esperado ...int64) {
		t.Helper()
		if got := numeros(q); !igual(got, esperado) {
			t.Errorf("%s: %v, esperava %v", q, got, esperado)
		}
	}
	confere("", 5, 4, 3, 2, 1)
	confere("?ordenar=numero", 1, 2, 3, 4, 5)
	confere("?ordenar=titulo,asc", 2, 5, 3, 1, 4)
	confere("?ordenar=parteNome,desc", 1, 4, 5, 2, 3)
	confere("?ordenar=dataFim,asc", 3, 2, 1, 4, 5)
	confere("?ordenar=dataFim,desc", 5, 4, 1, 2, 3)
	confere("?ordenar=criadoEm,desc&tamanho=2&pagina=1", 3, 2)
	confere("?situacao=vigente", 5, 1)
	confere("?situacao=A_VENCER", 2)
	confere("?situacao=VENCIDO", 3)
	confere("?situacao=A_INICIAR", 4)
	confere("?tipo=fornecedor", 3, 2)
	confere("?busca=ALFA", 3)
	confere("?busca=50%25_", 2)
	confere("?busca=%25", 2)
	confere("?busca=e", 5, 4, 3, 2, 1)
	var p Pagina[contratoJSON]
	a.ok(200, a.a, "GET", "?tamanho=2", "", &p)
	if p.TotalItens != 5 || p.TotalPaginas != 3 || p.Tamanho != 2 || p.Pagina != 0 {
		t.Fatalf("página: %+v", p)
	}
	a.regra("CONTRATOS.DADOS_INVALIDOS", "Situação inválido: x. Use A_INICIAR, VIGENTE, A_VENCER, VENCIDO, ENCERRADO.",
		a.a, "GET", "?situacao=x", "")
	a.regra("CONTRATOS.DADOS_INVALIDOS", "Tipo inválido: x. Use CLIENTE, FORNECEDOR, PARCEIRO, OUTRO.", a.a, "GET", "?tipo=x", "")
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", "?ordenar=valor", "")
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", "?pagina=-1", "")
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "?centroDeCustoId=x", "")
}

func igual(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func relogioDeTeste() *relogio.Fixo {
	return relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
}
