package comercial

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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

type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

type licencas struct {
	mu  sync.Mutex
	sem map[string]bool
}

func (l *licencas) Vigente(_ context.Context, e tenant.EmpresaID, _ string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.sem[e.String()], nil
}

type usuariosFalsos map[string]string

func (u usuariosFalsos) Nome(_ context.Context, id string) (string, bool, error) {
	n, ok := u[id]
	return n, ok, nil
}

// baseFalsa é a base pública em memória: as empresas por CNPJ; erro (se houver) em toda chamada.
type baseFalsa struct {
	mu       sync.Mutex
	empresas map[string]Empresa
	ordem    []string
	erro     error
	filtros  []FiltroDaBusca
}

func (b *baseFalsa) Buscar(_ context.Context, f FiltroDaBusca) (ResultadoDaBusca, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.filtros = append(b.filtros, f)
	if b.erro != nil {
		return ResultadoDaBusca{}, b.erro
	}
	r := ResultadoDaBusca{Empresas: []Empresa{}}
	for _, c := range b.ordem {
		if e := b.empresas[c]; f.aceita(e) {
			r.Empresas = append(r.Empresas, e)
		}
	}
	if f.Cursor == "" {
		r.ProximoCursor = "pagina-2"
	}
	return r, nil
}

func (b *baseFalsa) PorCnpj(_ context.Context, cnpj string) (Empresa, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.erro != nil {
		return Empresa{}, false, b.erro
	}
	e, ok := b.empresas[cnpj]
	return e, ok, nil
}

func (b *baseFalsa) com(e Empresa) {
	b.empresas[e.CNPJ] = e
	b.ordem = append(b.ordem, e.CNPJ)
}

type ambiente struct {
	t        *testing.T
	h        http.Handler
	m        *Modulo
	relogio  *relogio.Fixo
	base     *baseFalsa
	licencas *licencas
	emissor  *auth.Emissor
	a, b     string
	leitor   string
	empresaA uuid.UUID
	usuarioA uuid.UUID
	trilha   *trilhaFalsa
}

const (
	cnpj1 = "11444777000161"
	cnpj2 = "11222333000181"
	cnpj3 = "45997418000153"
)

func montar(t *testing.T, cfg Config) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) // 9h em São Paulo
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	d := app.NovasDeps(c, r, emissor)
	a := &ambiente{t: t, relogio: r, emissor: emissor, empresaA: uuid.New(), usuarioA: uuid.New(),
		base: &baseFalsa{empresas: map[string]Empresa{}}, licencas: &licencas{sem: map[string]bool{}}}
	a.trilha = &trilhaFalsa{c: c}
	a.base.com(Empresa{CNPJ: cnpj1, RazaoSocial: "PADARIA BOM PAO LTDA", NomeFantasia: "Bom Pão", CnaeCodigo: "1091102",
		Municipio: "BLUMENAU", MunicipioIBGE: 4202404, UF: "SC", DataAbertura: "2015-03-10", Ativa: true})
	a.base.com(Empresa{CNPJ: cnpj2, RazaoSocial: "ACME COMERCIO LTDA", UF: "SC", DataAbertura: "2026-06-01", Ativa: true})
	a.base.com(Empresa{CNPJ: cnpj3, RazaoSocial: "=BAIXADA SA", UF: "PR", Ativa: false})
	m := Novo(Deps{Dynamo: c, Relogio: r, Licencas: a.licencas, Base: a.base,
		Usuarios: usuariosFalsos{a.usuarioA.String(): "Ana Souza"}, Auditoria: a.trilha, Limites: d.Limites}, cfg)
	a.m = m
	a.trilha.tabela = m.tabela
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, m)
	todos := []string{AcessoVisualizar, AcessoEditar}
	a.a = a.token(a.usuarioA, a.empresaA, todos)
	a.b = a.token(uuid.New(), uuid.New(), todos)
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
	if !strings.HasPrefix(caminho, raizDoOperador) {
		caminho = raizAntiga + caminho // as rotas antigas, da empresa
	}
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	if corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if metodo == http.MethodPost {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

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

type leadJSON struct {
	ID      string `json:"id"`
	Empresa struct {
		CNPJ          string  `json:"cnpj"`
		RazaoSocial   string  `json:"razaoSocial"`
		NomeFantasia  *string `json:"nomeFantasia"`
		MunicipioIBGE *int    `json:"municipioIbge"`
		DataAbertura  *string `json:"dataAbertura"`
	} `json:"empresa"`
	Etapa          string  `json:"etapa"`
	Anotacoes      *string `json:"anotacoes"`
	ProximoContato *string `json:"proximoContato"`
	Instagram      *string `json:"instagram"`
	Whatsapp       *string `json:"whatsapp"`
	CriadoEm       string  `json:"criadoEm"`
	Versao         int64   `json:"versao"`
}

type paginaJSON[T any] struct {
	Itens      []T   `json:"itens"`
	TotalItens int64 `json:"totalItens"`
}

func (a *ambiente) adicionar(token, cnpj string) leadJSON {
	a.t.Helper()
	var l leadJSON
	rec := a.ok(201, token, "POST", "/empresas", `{"cnpj":"`+cnpj+`"}`, &l)
	if rec.Header().Get("Location") != raizAntiga+"/empresas/"+l.ID {
		a.t.Fatalf("Location: %q", rec.Header().Get("Location"))
	}
	return l
}

func TestAdicionarLead(t *testing.T) {
	a := montar(t, Config{})
	l := a.adicionar(a.a, "11.444.777/0001-61")
	if l.Etapa != "NOVO" || l.Versao != 0 || l.Empresa.RazaoSocial != "PADARIA BOM PAO LTDA" ||
		*l.Empresa.MunicipioIBGE != 4202404 || *l.Empresa.DataAbertura != "2015-03-10" ||
		l.CriadoEm != "2026-12-07T12:00:00Z" || l.ProximoContato != nil {
		t.Fatalf("lead: %+v", l)
	}
	a.erro(409, "COMERCIAL.JA_E_LEAD", a.a, "POST", "/empresas", `{"cnpj":"`+cnpj1+`"}`)
	// Outra empresa pode ter o mesmo CNPJ.
	a.adicionar(a.b, cnpj1)
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", a.a, "POST", "/empresas", `{"cnpj":"11444777000162"}`)
	a.erro(404, "COMERCIAL.EMPRESA_NAO_ENCONTRADA", a.a, "POST", "/empresas", `{"cnpj":"04252011000110"}`)
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/empresas", `{"cnpj":" "}`)
	if len(p.Campos) != 1 || p.Campos[0].Mensagem != "cnpj é obrigatório" {
		t.Fatalf("campos: %+v", p.Campos)
	}
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/empresas", `{"cnpj":"`+cnpj2+`"}`)
	a.base.erro = &FonteIndisponivel{Motivo: "fora", Segundos: 12}
	rec := a.chamar(a.a, "POST", "/empresas", `{"cnpj":"`+cnpj2+`"}`)
	if rec.Code != 503 || rec.Header().Get("Retry-After") != "12" || !strings.Contains(rec.Body.String(), "COMERCIAL.FONTE_INDISPONIVEL") {
		t.Fatalf("fonte fora: %d %v %s", rec.Code, rec.Header(), rec.Body.String())
	}
}

func TestLicencaEIsolamento(t *testing.T) {
	a := montar(t, Config{})
	l := a.adicionar(a.a, cnpj1)
	a.erro(404, "COMERCIAL.LEAD_NAO_ENCONTRADO", a.b, "GET", "/empresas/"+l.ID, "")
	a.erro(404, "COMERCIAL.LEAD_NAO_ENCONTRADO", a.b, "DELETE", "/empresas/"+l.ID, "")
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/empresas/nao-e-uuid", "")
	a.licencas.sem[a.empresaA.String()] = true
	a.erro(403, "COMUM.MODULO_NAO_LICENCIADO", a.a, "GET", "/empresas", "")
}

func TestAcompanharLead(t *testing.T) {
	a := montar(t, Config{})
	l := a.adicionar(a.a, cnpj1)
	var depois leadJSON
	a.ok(200, a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"contatado","anotacoes":"  Ligar de manhã  ",
		"proximoContato":"2026-12-10","instagram":"https://www.instagram.com/BomPao/?hl=pt","whatsapp":"(47) 99999-8888","versao":0}`, &depois)
	if depois.Etapa != "CONTATADO" || *depois.Anotacoes != "Ligar de manhã" || *depois.ProximoContato != "2026-12-10" ||
		*depois.Instagram != "bompao" || *depois.Whatsapp != "5547999998888" || depois.Versao != 1 {
		t.Fatalf("acompanhado: %+v", depois)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"NOVO","versao":0}`)
	a.ok(200, a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"CLIENTE","proximoContato":"2026-12-10","anotacoes":" "}`, &depois)
	if depois.ProximoContato != nil || depois.Anotacoes != nil || depois.Instagram != nil || depois.Versao != 2 {
		t.Fatalf("cliente não tem próximo contato: %+v", depois)
	}
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"GANHO"}`)
	a.erro(422, "COMERCIAL.INSTAGRAM_INVALIDO", a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"NOVO","instagram":"bom pão"}`)
	a.erro(422, "COMERCIAL.WHATSAPP_INVALIDO", a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"NOVO","whatsapp":"1234"}`)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "PUT", "/empresas/"+l.ID, `{"etapa":""}`)
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "PUT", "/empresas/"+l.ID, `{"etapa":"NOVO","proximoContato":"2026-02-30"}`)
}

func TestListaFunilEParaContatar(t *testing.T) {
	a := montar(t, Config{})
	l1 := a.adicionar(a.a, cnpj1)
	a.relogio.Avancar(time.Minute)
	l2 := a.adicionar(a.a, cnpj2)
	a.ok(200, a.a, "PUT", "/empresas/"+l1.ID, `{"etapa":"INTERESSADO","proximoContato":"2026-12-07"}`, nil)
	a.ok(200, a.a, "PUT", "/empresas/"+l2.ID, `{"etapa":"CONTATADO","proximoContato":"2026-12-01"}`, nil)

	var pagina paginaJSON[leadJSON]
	a.ok(200, a.a, "GET", "/empresas", "", &pagina)
	if pagina.TotalItens != 2 || pagina.Itens[0].ID != l2.ID {
		t.Fatalf("padrão criadoEm,desc: %+v", pagina)
	}
	a.ok(200, a.a, "GET", "/empresas?ordenar=razaoSocial", "", &pagina)
	if pagina.Itens[0].ID != l2.ID {
		t.Fatalf("por razão social: %+v", pagina)
	}
	for consulta, esperado := range map[string]int64{
		"busca=bom": 1, "busca=11.444": 1, "busca=acme": 1, "etapa=interessado": 1, "uf=sc": 2, "uf=PR": 0,
		"proximoContatoAte=2026-12-07": 2, "proximoContatoAte=2026-12-06": 1,
	} {
		a.ok(200, a.a, "GET", "/empresas?"+consulta, "", &pagina)
		if pagina.TotalItens != esperado {
			t.Errorf("%s: %d, esperava %d", consulta, pagina.TotalItens, esperado)
		}
	}
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", a.a, "GET", "/empresas?etapa=X", "")
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", "/empresas?ordenar=cnpj", "")

	var contagem map[string]int64
	a.ok(200, a.a, "GET", "/funil", "", &contagem)
	if len(contagem) != 5 || contagem["INTERESSADO"] != 1 || contagem["CONTATADO"] != 1 || contagem["NOVO"] != 0 {
		t.Fatalf("funil: %v", contagem)
	}
	var pendentes struct{ Hoje, Atrasados int64 }
	a.ok(200, a.a, "GET", "/empresas/para-contatar", "", &pendentes)
	if pendentes.Hoje != 1 || pendentes.Atrasados != 1 {
		t.Fatalf("para contatar: %+v", pendentes)
	}
	// Encerrado sai do lembrete e do filtro.
	a.ok(200, a.a, "PUT", "/empresas/"+l2.ID, `{"etapa":"DESCARTADO"}`, nil)
	a.ok(200, a.a, "GET", "/empresas/para-contatar", "", &pendentes)
	if pendentes.Hoje != 1 || pendentes.Atrasados != 0 {
		t.Fatalf("para contatar depois de descartar: %+v", pendentes)
	}
}

type interacaoJSON struct {
	ID        string `json:"id"`
	LeadID    string `json:"leadId"`
	Tipo      string `json:"tipo"`
	DataHora  string `json:"dataHora"`
	Texto     string `json:"texto"`
	AutorID   string `json:"autorId"`
	AutorNome string `json:"autorNome"`
}

func TestInteracoes(t *testing.T) {
	a := montar(t, Config{})
	l := a.adicionar(a.a, cnpj1)
	caminho := "/empresas/" + l.ID + "/interacoes"
	var i1, i2 interacaoJSON
	rec := a.ok(201, a.a, "POST", caminho, `{"tipo":"ligacao","texto":" Pediu proposta ","dataHora":"2026-12-06T10:00:00-03:00"}`, &i1)
	if rec.Header().Get("Location") != raizAntiga+caminho+"/"+i1.ID || i1.Tipo != "LIGACAO" || i1.Texto != "Pediu proposta" ||
		i1.DataHora != "2026-12-06T13:00:00Z" || i1.AutorNome != "Ana Souza" || i1.AutorID != a.usuarioA.String() {
		t.Fatalf("interação: %+v", i1)
	}
	a.ok(201, a.a, "POST", caminho, `{"tipo":"NOTA","texto":"Mandei a proposta","etapa":"interessado","proximoContato":"2026-12-12"}`, &i2)
	if i2.DataHora != "2026-12-07T12:00:00Z" {
		t.Fatalf("sem dataHora = agora: %+v", i2)
	}
	var lead leadJSON
	a.ok(200, a.a, "GET", "/empresas/"+l.ID, "", &lead)
	if lead.Etapa != "INTERESSADO" || *lead.ProximoContato != "2026-12-12" || lead.Versao != 1 {
		t.Fatalf("funil pela interação: %+v", lead)
	}
	var pagina paginaJSON[interacaoJSON]
	a.ok(200, a.leitor, "GET", caminho, "", &pagina)
	if pagina.TotalItens != 2 || pagina.Itens[0].ID != i2.ID {
		t.Fatalf("mais recente primeiro: %+v", pagina)
	}
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", a.a, "POST", caminho, `{"tipo":"NOTA","texto":"x","dataHora":"2026-12-07T12:06:00Z"}`)
	a.ok(201, a.a, "POST", caminho, `{"tipo":"NOTA","texto":"relógio adiantado","dataHora":"2026-12-07T12:04:00Z"}`, nil)
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", a.a, "POST", caminho, `{"tipo":"FAX","texto":"x"}`)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", caminho, `{"tipo":"NOTA","texto":"`+strings.Repeat("a", 2001)+`"}`)
	a.erro(404, "COMERCIAL.LEAD_NAO_ENCONTRADO", a.b, "POST", caminho, `{"tipo":"NOTA","texto":"x"}`)
	a.erro(404, "COMERCIAL.LEAD_NAO_ENCONTRADO", a.b, "GET", caminho, "")
	a.erro(404, "COMERCIAL.INTERACAO_NAO_ENCONTRADA", a.b, "DELETE", caminho+"/"+i1.ID, "")
	a.ok(204, a.a, "DELETE", caminho+"/"+i1.ID, "", nil)
	a.erro(404, "COMERCIAL.INTERACAO_NAO_ENCONTRADA", a.a, "DELETE", caminho+"/"+i1.ID, "")

	// Tirar do funil apaga o histórico e libera o CNPJ.
	a.ok(204, a.a, "DELETE", "/empresas/"+l.ID, "", nil)
	a.erro(404, "COMERCIAL.LEAD_NAO_ENCONTRADO", a.a, "GET", caminho, "")
	novo := a.adicionar(a.a, cnpj1)
	a.ok(200, a.a, "GET", "/empresas/"+novo.ID+"/interacoes", "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatalf("histórico do lead novo: %+v", pagina)
	}
}

func TestBusca(t *testing.T) {
	a := montar(t, Config{BuscasPorDia: 3, EmpresasPorPagina: 15})
	l := a.adicionar(a.a, cnpj1)
	var r struct {
		Empresas []struct {
			Empresa struct{ CNPJ string } `json:"empresa"`
			LeadID  *string               `json:"leadId"`
		} `json:"empresas"`
		ProximoCursor *string `json:"proximoCursor"`
	}
	a.ok(200, a.leitor, "GET", "/busca?uf=sc&cnae=1091-1/02&municipio=4202404", "", &r)
	if len(r.Empresas) != 2 || *r.Empresas[0].LeadID != l.ID || r.Empresas[1].LeadID != nil || *r.ProximoCursor != "pagina-2" {
		t.Fatalf("busca: %+v", r)
	}
	f := a.base.filtros[0]
	if f.UF != "SC" || f.Cnae != "1091102" || f.MunicipioIBGE != 4202404 || f.Limite != 15 || f.filtraAbertura() {
		t.Fatalf("filtro: %+v", f)
	}
	a.ok(200, a.a, "GET", "/busca?uf=SC&cnae=1091102&tempoDeMercado=ate_1_ano&cursor=pagina-2", "", &r)
	if len(r.Empresas) != 1 || r.Empresas[0].Empresa.CNPJ != cnpj2 || r.ProximoCursor != nil {
		t.Fatalf("até 1 ano: %+v", r)
	}
	f = a.base.filtros[1]
	if f.AbertaDesde.String() != "2025-12-07" || !f.AbertaAte.Zero() {
		t.Fatalf("até 1 ano: desde %s até %s", f.AbertaDesde, f.AbertaAte)
	}
	a.ok(200, a.a, "GET", "/busca?uf=SC&cnae=1091102&abertaDe=2019-01-01&abertaAte=2020-12-31", "", nil)
	f = a.base.filtros[2]
	if f.AbertaDesde.String() != "2019-01-01" || f.AbertaAte.String() != "2020-12-31" {
		t.Fatalf("datas: desde %s até %s", f.AbertaDesde, f.AbertaAte)
	}
	for consulta, mensagem := range map[string]string{
		"cnae=1091102":                           "Escolha o estado.",
		"uf=XX&cnae=1091102":                     "Estado desconhecido: XX.",
		"uf=SC":                                  "Escolha o ramo de atividade (CNAE).",
		"uf=SC&cnae=1":                           "CNAE desconhecido: 1.",
		"uf=SC&cnae=1091102&municipio=3550308":   "O município 3550308 não é de SC.",
		"uf=SC&cnae=1091102&tempoDeMercado=X":    "Tempo de mercado inválido: use ATE_1_ANO, DE_1_A_3_ANOS, DE_3_A_10_ANOS ou MAIS_DE_10_ANOS.",
		"uf=SC&cnae=1091102&abertaDe=01/02/2020": "Data de abertura inválida: use AAAA-MM-DD.",
		"uf=SC&cnae=1091102&abertaDe=2020-02-01&abertaAte=2020-01-31": "A data final de abertura é anterior à inicial.",
	} {
		p := a.erro(422, "COMERCIAL.DADOS_INVALIDOS", a.a, "GET", "/busca?"+consulta, "")
		if p.Detail != mensagem {
			t.Errorf("%s: %q", consulta, p.Detail)
		}
	}
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/busca?uf=SC&cnae=1091102&municipio=abc", "")

	// Fonte fora do ar: não gasta a cota.
	a.base.erro = &FonteIndisponivel{Motivo: "fora", Segundos: 0}
	a.erro(503, "COMERCIAL.FONTE_INDISPONIVEL", a.a, "GET", "/busca?uf=SC&cnae=1091102", "")
	a.base.erro = nil
	a.ok(200, a.a, "GET", "/busca?uf=SC&cnae=1091102", "", nil)
	p := a.erro(422, "COMERCIAL.COTA_ESGOTADA", a.a, "GET", "/busca?uf=SC&cnae=1091102", "")
	a.ok(200, a.a, "GET", "/busca?uf=SC&cnae=1091102&cursor=pagina-2", "", nil) // continuar não gasta a cota
	if p.Detail != "A empresa já fez as 3 buscas de hoje na base pública. Amanhã a cota renova." {
		t.Fatalf("cota: %q", p.Detail)
	}
	a.ok(200, a.b, "GET", "/busca?uf=SC&cnae=1091102", "", nil) // a cota é por empresa
	a.relogio.Avancar(24 * time.Hour)
	a.a = a.token(a.usuarioA, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
	a.ok(200, a.a, "GET", "/busca?uf=SC&cnae=1091102", "", nil) // e por dia
}

func TestTempoDeMercado(t *testing.T) {
	hoje := novaData(2026, 12, 7)
	casos := map[string][2]string{
		"ATE_1_ANO":       {"2025-12-07", ""},
		"DE_1_A_3_ANOS":   {"2023-12-07", "2025-12-06"},
		"DE_3_A_10_ANOS":  {"2016-12-07", "2023-12-06"},
		"MAIS_DE_10_ANOS": {"", "2016-12-06"},
	}
	for nome, esperado := range casos {
		f := temposDeMercado[nome]
		if f.desde(hoje).String() != esperado[0] || f.ate(hoje).String() != esperado[1] {
			t.Errorf("%s: %s a %s", nome, f.desde(hoje), f.ate(hoje))
		}
	}
	if novaData(2028, 2, 29).MenosAnos(1).String() != "2027-02-28" {
		t.Error("29/02 menos 1 ano")
	}
}

func TestCatalogos(t *testing.T) {
	a := montar(t, Config{})
	var municipios []Municipio
	rec := a.ok(200, a.leitor, "GET", "/catalogo/municipios?uf=sc", "", &municipios)
	if rec.Header().Get("Cache-Control") != "max-age=86400, private" || len(municipios) < 290 || municipios[0].UF != "SC" {
		t.Fatalf("municípios: %d %v", len(municipios), rec.Header())
	}
	for i := 1; i < len(municipios); i++ {
		if municipios[i].Nome == "Água Doce" && i > 5 {
			t.Fatalf("Água Doce fora da ordem do português: posição %d", i)
		}
	}
	a.ok(200, a.a, "GET", "/catalogo/municipios", "", &municipios)
	if len(municipios) != 0 || rec.Body.Len() == 0 {
		t.Fatalf("sem uf: %v", municipios)
	}
	var cnaes []Cnae
	a.ok(200, a.a, "GET", "/catalogo/cnaes", "", &cnaes)
	if len(cnaes) < 1000 || cnaes[0].Codigo != "0111301" {
		t.Fatalf("cnaes: %d", len(cnaes))
	}
}

func TestExportar(t *testing.T) {
	a := montar(t, Config{})
	l1 := a.adicionar(a.a, cnpj1)
	l2 := a.adicionar(a.a, cnpj2)
	a.ok(200, a.a, "PUT", "/empresas/"+l1.ID, `{"etapa":"INTERESSADO","proximoContato":"2026-12-09","whatsapp":"47999998888"}`, nil)
	a.ok(201, a.a, "POST", "/empresas/"+l1.ID+"/interacoes", `{"tipo":"NOTA","texto":"x","dataHora":"2026-12-06T22:30:00Z"}`, nil)
	a.ok(200, a.a, "PUT", "/empresas/"+l2.ID, `{"etapa":"NOVO","anotacoes":"=1+1"}`, nil)
	rec := a.ok(200, a.leitor, "GET", "/empresas/exportar", "", nil)
	h := rec.Header()
	if h.Get("Content-Type") != "text/csv; charset=UTF-8" || h.Get("X-Total-Itens") != "2" ||
		h.Get("Content-Disposition") != `attachment; filename="leads-2026-12-07.csv"` || h.Get("Cache-Control") != "no-store" {
		t.Fatalf("cabeçalhos: %v", h)
	}
	corpo := rec.Body.Bytes()
	if !bytes.HasPrefix(corpo, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("sem BOM")
	}
	linhas := strings.Split(strings.TrimSuffix(string(corpo[3:]), "\r\n"), "\r\n")
	esperadas := []string{
		`"Razão social";"Nome fantasia";"CNPJ";"Município/UF";"Telefone";"E-mail";"WhatsApp";"Instagram";"Etapa";"Próximo contato";"Última interação";"Criado em"`,
		`"ACME COMERCIO LTDA";;"11.222.333/0001-81";"SC";;;;;"Novo";;;"07/12/2026 09:00"`,
		`"PADARIA BOM PAO LTDA";"Bom Pão";"11.444.777/0001-61";"BLUMENAU/SC";;;"5547999998888";;"Interessado";"09/12/2026";"06/12/2026 19:30";"07/12/2026 09:00"`,
	}
	if len(linhas) != len(esperadas) {
		t.Fatalf("linhas: %q", linhas)
	}
	for i := range esperadas {
		if linhas[i] != esperadas[i] {
			t.Errorf("linha %d:\n%s\nesperava\n%s", i, linhas[i], esperadas[i])
		}
	}
	rec = a.ok(200, a.a, "GET", "/empresas/exportar?etapa=NOVO", "", nil)
	if rec.Header().Get("X-Total-Itens") != "1" {
		t.Fatalf("filtro: %v", rec.Header())
	}
	if celula("=SOMA(A1)") != `"'=SOMA(A1)"` || celula(`a"b`) != `"a""b"` || celula("") != "" {
		t.Fatal("célula")
	}
}

func TestEmpresaNormalizada(t *testing.T) {
	e := Empresa{CNPJ: cnpj1, RazaoSocial: "  ", CnaeCodigo: "109", UF: " sc ", Porte: strings.Repeat("p", 70)}.normalizada()
	if e.RazaoSocial != "11.444.777/0001-61" || e.CnaeCodigo != "" || e.UF != "SC" || len(e.Porte) != 60 {
		t.Fatalf("normalizada: %+v", e)
	}
}

func TestLimparEmpresa(t *testing.T) {
	a := montar(t, Config{})
	l := a.adicionar(a.a, cnpj1)
	a.ok(201, a.a, "POST", "/empresas/"+l.ID+"/interacoes", `{"tipo":"NOTA","texto":"x"}`, nil)
	a.ok(200, a.a, "GET", "/busca?uf=SC&cnae=1091102", "", nil)
	ctx, e := context.Background(), tenant.DaRotina(a.empresaA)
	for voltas := 0; ; voltas++ {
		apagados, err := a.m.LimparEmpresa(ctx, e, 2)
		if err != nil {
			t.Fatal(err)
		}
		if apagados == 0 {
			break
		}
		if voltas > 5 {
			t.Fatal("a limpeza não acaba")
		}
	}
	var pagina paginaJSON[leadJSON]
	a.ok(200, a.a, "GET", "/empresas", "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatalf("sobrou: %+v", pagina)
	}
	a.adicionar(a.a, cnpj1)
}

// cnpjValidoDe completa a base de 12 dígitos com os dois verificadores.
func cnpjValidoDe(base string) string {
	digito := func(s string, pesos []int) byte {
		soma := 0
		for i, p := range pesos {
			soma += int(s[i]-'0') * p
		}
		if r := soma % 11; r >= 2 {
			return byte('0' + 11 - r)
		}
		return '0'
	}
	s := base + string(digito(base, []int{5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}))
	return s + string(digito(s, []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}))
}

// Cada CNPJ novo consulta a base pública, que tem um teto por minuto de todas as empresas: uma empresa só não gasta
// tudo. Passou do limite dela → 429; a outra empresa segue adicionando.
func TestAdicionarLimitaConsultasPorEmpresa(t *testing.T) {
	a := montar(t, Config{})
	for i := range leadsPorMinutoPorEmpresa {
		cnpj := cnpjValidoDe(fmt.Sprintf("%08d0001", 10000000+i))
		a.erro(404, "COMERCIAL.EMPRESA_NAO_ENCONTRADA", a.a, "POST", "/empresas", `{"cnpj":"`+cnpj+`"}`)
	}
	a.erro(429, "COMUM.MUITAS_TENTATIVAS", a.a, "POST", "/empresas", `{"cnpj":"`+cnpj1+`"}`)
	if rec := a.chamar(a.b, "POST", "/empresas", `{"cnpj":"`+cnpj1+`"}`); rec.Code != 201 {
		t.Fatalf("outra empresa: %d %s", rec.Code, rec.Body.String())
	}
	a.relogio.Avancar(time.Minute)
	a.a = a.token(a.usuarioA, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
	if rec := a.chamar(a.a, "POST", "/empresas", `{"cnpj":"`+cnpj1+`"}`); rec.Code != 201 {
		t.Fatalf("depois de um minuto: %d %s", rec.Code, rec.Body.String())
	}
}
