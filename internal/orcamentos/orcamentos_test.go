package orcamentos

import (
	"context"
	"encoding/json"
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
	contratosapi "github.com/odanielbarbosa/modul-api/internal/contratos/api"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

// licencas: sem[empresa|modulo] = sem licença.
type licencas struct {
	mu  sync.Mutex
	sem map[string]bool
}

func (l *licencas) Vigente(_ context.Context, e tenant.EmpresaID, modulo string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.sem[e.String()+"|"+modulo], nil
}

func (l *licencas) tirar(e uuid.UUID, modulo string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sem[e.String()+"|"+modulo] = true
}

// usuariosFalsos: id → pessoa e empresa.
type usuariosFalsos struct {
	pessoas map[string]Pessoa
	empresa map[string]string
}

func (u usuariosFalsos) Ativo(_ context.Context, e tenant.EmpresaID, id string) (Pessoa, bool, error) {
	p, ok := u.pessoas[id]
	return p, ok && u.empresa[id] == e.String(), nil
}

func (u usuariosFalsos) AtivosComAcesso(_ context.Context, e tenant.EmpresaID, _ string) ([]Pessoa, error) {
	var lista []Pessoa
	for id, p := range u.pessoas {
		if u.empresa[id] == e.String() {
			lista = append(lista, p)
		}
	}
	return lista, nil
}

type empresasFalsas struct{}

var logoDeTeste = time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

func (empresasFalsas) Dados(context.Context, tenant.EmpresaID) (DadosDaEmpresa, bool, error) {
	return DadosDaEmpresa{RazaoSocial: "CONSTRUTORA SOL LTDA", NomeFantasia: "Construtora Sol", Cnpj: "11222333000181",
		Telefone: "47999990000", Endereco: "Rua A, 10 · Centro · Blumenau/SC", LogoAtualizadoEm: &logoDeTeste}, true, nil
}

// contratosFalsos guarda os contratos criados (pelo id: repetir não cria outro).
type contratosFalsos struct {
	mu      sync.Mutex
	criados map[string]contratosapi.NovoContrato
	ordem   []string
	// centros: contrato → centro de custo ligado depois.
	centros map[string]string
}

func (c *contratosFalsos) LigarCentroDeCusto(_ context.Context, _ tenant.EmpresaID, contrato, centro string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.criados[contrato]; ok && n.CentroDeCustoID == "" && c.centros[contrato] == "" {
		c.centros[contrato] = centro
	}
	return nil
}

// obrasFalsas guarda as obras abertas (pelo id: repetir não abre outra).
type obrasFalsas struct {
	mu      sync.Mutex
	abertas map[string]financeiroapi.NovaObra
	pedidos int
}

func (f *obrasFalsas) AbrirObraDoOrcamento(_ context.Context, _ tenant.EmpresaID, n financeiroapi.NovaObra) (
	financeiroapi.ObraAberta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pedidos++
	if _, ok := f.abertas[n.ID]; !ok {
		f.abertas[n.ID] = n
	}
	return financeiroapi.ObraAberta{ID: n.ID, Nome: f.abertas[n.ID].Nome}, nil
}

func (c *contratosFalsos) CriarContratoComCliente(_ context.Context, _ tenant.EmpresaID, n contratosapi.NovoContrato) (
	contratosapi.ContratoCriado, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.criados[n.ID]; !ok {
		c.criados[n.ID] = n
		c.ordem = append(c.ordem, n.ID)
	}
	for i, id := range c.ordem {
		if id == n.ID {
			return contratosapi.ContratoCriado{ID: id, Numero: int64(i + 7)}, nil
		}
	}
	return contratosapi.ContratoCriado{}, nil
}

type ambiente struct {
	t         *testing.T
	h         http.Handler
	relogio   *relogio.Fixo
	licencas  *licencas
	contratos *contratosFalsos
	obras     *obrasFalsas
	emissor   *auth.Emissor
	// a: empresa A com tudo (e CONTRATOS_EDITAR); semContrato: A sem acesso a contratos; b: outra empresa; leitor: A
	// só visualiza.
	a, semContrato, b, leitor string
	empresaA, empresaB        uuid.UUID
	ana, beto                 uuid.UUID
}

func montar(t *testing.T) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) // 9h em São Paulo
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	d := app.NovasDeps(c, r, emissor)
	a := &ambiente{t: t, relogio: r, emissor: emissor, empresaA: uuid.New(), empresaB: uuid.New(), ana: uuid.New(),
		beto: uuid.New(), licencas: &licencas{sem: map[string]bool{}},
		contratos: &contratosFalsos{criados: map[string]contratosapi.NovoContrato{}, centros: map[string]string{}},
		obras:     &obrasFalsas{abertas: map[string]financeiroapi.NovaObra{}}}
	usuarios := usuariosFalsos{
		pessoas: map[string]Pessoa{a.ana.String(): {ID: a.ana.String(), Nome: "Ana Souza"},
			a.beto.String(): {ID: a.beto.String(), Nome: "Beto Lima"}},
		empresa: map[string]string{a.ana.String(): a.empresaA.String(), a.beto.String(): a.empresaA.String()},
	}
	m := Novo(Deps{Dynamo: c, Relogio: r, Licencas: a.licencas, Usuarios: usuarios, Empresas: empresasFalsas{},
		Contratos: a.contratos, Financeiro: a.obras})
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, m)
	todos := []string{AcessoVisualizar, AcessoEditar}
	a.a = a.token(a.ana, a.empresaA, append(todos, AcessoEditarContratos, AcessoVisualizarFinanceiro))
	a.semContrato = a.token(a.beto, a.empresaA, todos)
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
	if metodo == http.MethodPost {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

func (a *ambiente) ok(status int, token, metodo, caminho, corpo string, destino any) {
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
}

func (a *ambiente) erro(status int, codigo, token, metodo, caminho, corpo string) erros.Problema {
	a.t.Helper()
	rec := a.chamar(token, metodo, caminho, corpo)
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != status || p.Codigo != codigo {
		a.t.Fatalf("%s %s %s: esperava %d %s, veio %d %s", metodo, caminho, corpo, status, codigo, rec.Code,
			rec.Body.String())
	}
	return p
}

func (a *ambiente) campo(campo, token, metodo, caminho, corpo string) {
	a.t.Helper()
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", token, metodo, caminho, corpo)
	if len(p.Campos) != 1 || p.Campos[0].Campo != campo {
		a.t.Fatalf("%s: esperava erro no campo %s, veio %+v", corpo, campo, p.Campos)
	}
}

type orcamentoJSON struct {
	ID       string          `json:"id"`
	Numero   int64           `json:"numero"`
	Etapa    string          `json:"etapa"`
	Subtotal json.RawMessage `json:"subtotal"`
	Desconto json.RawMessage `json:"desconto"`
	Total    json.RawMessage `json:"total"`
	Itens    []struct {
		Quantidade json.RawMessage `json:"quantidade"`
		Unidade    string          `json:"unidade"`
		Total      json.RawMessage `json:"total"`
	} `json:"itens"`
	Cliente struct {
		Documento *string `json:"documento"`
		Email     *string `json:"email"`
	} `json:"cliente"`
	ResponsavelID   string  `json:"responsavelId"`
	ResponsavelNome string  `json:"responsavelNome"`
	Temperatura     string  `json:"temperatura"`
	Origem          *string `json:"origem"`
	MotivoDaPerda   *string `json:"motivoDaPerda"`
	Concorrente     *string `json:"concorrente"`
	FechadoEm       *string `json:"fechadoEm"`
	ContratoID      *string `json:"contratoId"`
	ContratoNumero  *int64  `json:"contratoNumero"`
	CentroDeCustoID *string `json:"centroDeCustoId"`
	Titulo          string  `json:"titulo"`
	Validade        *string `json:"validade"`
	ProximoContato  *string `json:"proximoContato"`
	ContatoNota     *string `json:"proximoContatoNota"`
	SituacaoContato *string `json:"situacaoDoContato"`
	Vencido         bool    `json:"vencido"`
	Data            string  `json:"data"`
	Historico       []struct {
		De          *string `json:"de"`
		Para        *string `json:"para"`
		UsuarioNome *string `json:"usuarioNome"`
		Descricao   string  `json:"descricao"`
	} `json:"historico"`
	Versao int64 `json:"versao"`
}

const corpoBasico = `{"titulo":"Reforma da cozinha","cliente":{"nome":"Maria Lima","documento":"529.982.247-25",` +
	`"telefone":"(47) 99999-0000","email":"Maria@Email.com"},"itens":[` +
	`{"descricao":"Piso porcelanato","quantidade":12.5,"unidade":"m²","valorUnitario":89.9},` +
	`{"descricao":"Mão de obra","quantidade":1,"valorUnitario":1500}],"desconto":"100.50","validade":"2026-12-22",` +
	`"condicoesDePagamento":"50% na entrada","temperatura":"quente","origem":"INDICACAO"}`

func (a *ambiente) criar(token, corpo string) orcamentoJSON {
	a.t.Helper()
	var o orcamentoJSON
	a.ok(201, token, "POST", "", corpo, &o)
	return o
}

func etapa(etapa string, versao int64, extra string) string {
	return `{"etapa":"` + etapa + `","versao":` + itoa(versao) + extra + `}`
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestCriarEditarECalcular(t *testing.T) {
	a := montar(t)
	o := a.criar(a.a, corpoBasico)
	// 12,5 × 89,90 = 1123,75; + 1500 = 2623,75; − 100,50 = 2523,25
	if o.Numero != 1 || o.Etapa != Rascunho || string(o.Subtotal) != "2623.75" || string(o.Desconto) != "100.50" ||
		string(o.Total) != "2523.25" || string(o.Itens[0].Quantidade) != "12.5" || string(o.Itens[0].Total) != "1123.75" ||
		o.Itens[1].Unidade != "un" || *o.Cliente.Documento != "52998224725" || *o.Cliente.Email != "maria@email.com" ||
		o.ResponsavelID != a.ana.String() || o.ResponsavelNome != "Ana Souza" || o.Temperatura != Quente ||
		*o.Origem != "INDICACAO" || o.Data != "2026-12-07" || len(o.Historico) != 1 ||
		*o.Historico[0].UsuarioNome != "Ana Souza" {
		t.Fatalf("criado: %+v", o)
	}
	if segundo := a.criar(a.a, `{"titulo":"Muro","cliente":{"nome":"João"},"itens":[]}`); segundo.Numero != 2 ||
		segundo.Temperatura != Morno || segundo.Origem != nil || string(segundo.Total) != "0.00" {
		t.Fatalf("segundo: %+v", segundo)
	}

	a.campo("titulo", a.a, "POST", "", `{"cliente":{"nome":"x"}}`)
	a.campo("cliente.nome", a.a, "POST", "", `{"titulo":"x","cliente":{"nome":" "}}`)
	a.campo("cliente.documento", a.a, "POST", "", `{"titulo":"x","cliente":{"nome":"x","documento":"123"}}`)
	a.campo("itens[0].quantidade", a.a, "POST", "", `{"titulo":"x","cliente":{"nome":"x"},"itens":[{"descricao":"a","quantidade":0,"valorUnitario":1}]}`)
	a.campo("itens[0].valorUnitario", a.a, "POST", "", `{"titulo":"x","cliente":{"nome":"x"},"itens":[{"descricao":"a","quantidade":1,"valorUnitario":1.234}]}`)
	a.campo("desconto", a.a, "POST", "", `{"titulo":"x","cliente":{"nome":"x"},"itens":[{"descricao":"a","quantidade":1,"valorUnitario":10}],"desconto":11}`)
	a.campo("temperatura", a.a, "POST", "", `{"titulo":"x","cliente":{"nome":"x"},"temperatura":"x"}`)
	a.campo("responsavelId", a.a, "POST", "", `{"titulo":"x","cliente":{"nome":"x"},"responsavelId":"`+uuid.NewString()+`"}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "", corpoBasico)

	// editar: troca o responsável; versão velha dá 409
	editado := strings.Replace(corpoBasico, `"origem":"INDICACAO"`, `"origem":"SITE","responsavelId":"`+a.beto.String()+`","versao":0`, 1)
	var e orcamentoJSON
	a.ok(200, a.a, "PUT", "/"+o.ID, editado, &e)
	if e.ResponsavelNome != "Beto Lima" || *e.Origem != "SITE" || e.Versao != 1 {
		t.Fatalf("editado: %+v", e)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/"+o.ID, editado)

	// a validade passou e o orçamento segue aberto: vencido
	a.relogio.Avancar(16 * 24 * time.Hour)
	a.a = a.token(a.ana, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
	var lido orcamentoJSON
	a.ok(200, a.a, "GET", "/"+o.ID, "", &lido)
	if !lido.Vencido {
		t.Fatalf("deveria estar vencido: %+v", lido)
	}

	a.ok(204, a.a, "DELETE", "/"+o.ID, "", nil)
	a.erro(404, "ORCAMENTOS.ORCAMENTO_NAO_ENCONTRADO", a.a, "GET", "/"+o.ID, "")
}

func TestFunilEtapasEPerdas(t *testing.T) {
	a := montar(t)
	o := a.criar(a.a, corpoBasico)
	var e orcamentoJSON
	a.ok(200, a.a, "POST", "/"+o.ID+"/etapa", etapa(Enviado, 0, ""), &e)
	a.ok(200, a.a, "POST", "/"+o.ID+"/etapa", etapa(EmNegociacao, 1, ""), &e)
	a.campo("motivoDaPerda", a.a, "POST", "/"+o.ID+"/etapa", etapa(Perdido, 2, ""))
	a.campo("concorrente", a.a, "POST", "/"+o.ID+"/etapa", etapa(Perdido, 2, `,"motivoDaPerda":"CONCORRENTE"`))
	a.campo("detalheDaPerda", a.a, "POST", "/"+o.ID+"/etapa", etapa(Perdido, 2, `,"motivoDaPerda":"OUTRO"`))
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "POST", "/"+o.ID+"/etapa", etapa(Ganho, 1, ""))
	a.ok(200, a.a, "POST", "/"+o.ID+"/etapa",
		etapa(Perdido, 2, `,"motivoDaPerda":"concorrente","concorrente":"Construtora Lua"`), &e)
	if e.Etapa != Perdido || *e.MotivoDaPerda != PorConcorrente || *e.Concorrente != "Construtora Lua" ||
		*e.FechadoEm != "2026-12-07" || len(e.Historico) != 4 || *e.Historico[0].De != EmNegociacao ||
		e.Historico[0].Descricao != "Mudou para Perdido (motivo: concorrente, Construtora Lua)" {
		t.Fatalf("perdido: %+v", e)
	}

	ganho := a.criar(a.a, strings.Replace(corpoBasico, `"temperatura":"quente"`, `"temperatura":"FRIO"`, 1))
	a.ok(200, a.a, "POST", "/"+ganho.ID+"/etapa", etapa(Ganho, 0, ""), nil)
	outro := a.criar(a.a, `{"titulo":"Muro","cliente":{"nome":"João"},"itens":[{"descricao":"Muro","quantidade":1,"valorUnitario":800}]}`)
	a.ok(200, a.a, "POST", "/"+outro.ID+"/etapa", etapa(Perdido, 0, `,"motivoDaPerda":"PRECO"`), nil)
	// voltar de Perdido limpa o motivo e o fechamento
	var voltou orcamentoJSON
	a.ok(200, a.a, "POST", "/"+outro.ID+"/etapa", etapa(EmNegociacao, 1, ""), &voltou)
	if voltou.MotivoDaPerda != nil || voltou.FechadoEm != nil {
		t.Fatalf("voltou: %+v", voltou)
	}
	a.ok(200, a.a, "POST", "/"+outro.ID+"/etapa", etapa(Perdido, 2, `,"motivoDaPerda":"PRECO"`), nil)

	var funil struct {
		Etapas []struct {
			Etapa      string          `json:"etapa"`
			Quantidade int             `json:"quantidade"`
			Valor      json.RawMessage `json:"valor"`
		} `json:"etapas"`
	}
	a.ok(200, a.leitor, "GET", "/funil", "", &funil)
	if len(funil.Etapas) != 5 || funil.Etapas[3].Quantidade != 1 || string(funil.Etapas[3].Valor) != "2523.25" ||
		funil.Etapas[4].Quantidade != 2 || string(funil.Etapas[4].Valor) != "3323.25" ||
		string(funil.Etapas[0].Valor) != "0.00" {
		t.Fatalf("funil: %+v", funil)
	}
	a.ok(200, a.leitor, "GET", "/funil?temperatura=FRIO", "", &funil)
	if funil.Etapas[3].Quantidade != 1 || funil.Etapas[4].Quantidade != 0 {
		t.Fatalf("funil frio: %+v", funil)
	}

	var pagina struct {
		Itens      []orcamentoJSON `json:"itens"`
		TotalItens int64           `json:"totalItens"`
	}
	a.ok(200, a.leitor, "GET", "?etapa=PERDIDO&ordenar=total,desc", "", &pagina)
	if pagina.TotalItens != 2 || pagina.Itens[0].ID != o.ID {
		t.Fatalf("lista de perdidos: %+v", pagina)
	}
	a.ok(200, a.leitor, "GET", "?busca=cozinha&origem=INDICACAO&responsavelId="+a.ana.String(), "", &pagina)
	if pagina.TotalItens != 2 {
		t.Fatalf("busca: %+v", pagina)
	}
	a.ok(200, a.leitor, "GET", "?motivoDaPerda=PRECO&fechadoDe=2026-12-07&fechadoAte=2026-12-07", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].ID != outro.ID {
		t.Fatalf("filtro do motivo: %+v", pagina)
	}
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.leitor, "GET", "?etapa=X", "")
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.leitor, "GET", "?de=07/12/2026", "")

	var res struct {
		Ganhos          struct{ Quantidade int } `json:"ganhos"`
		Perdidos        struct{ Quantidade int } `json:"perdidos"`
		TaxaDeConversao *int                     `json:"taxaDeConversao"`
		Motivos         []struct {
			Motivo     string          `json:"motivo"`
			Quantidade int             `json:"quantidade"`
			Valor      json.RawMessage `json:"valor"`
		} `json:"motivos"`
		Concorrentes []struct {
			Nome       string `json:"nome"`
			Quantidade int    `json:"quantidade"`
		} `json:"concorrentes"`
	}
	a.ok(200, a.leitor, "GET", "/resultados?de=2026-12-01&ate=2026-12-31", "", &res)
	if res.Ganhos.Quantidade != 1 || res.Perdidos.Quantidade != 2 || *res.TaxaDeConversao != 33 ||
		res.Motivos[0].Motivo != "PRECO" || res.Motivos[0].Quantidade != 1 || string(res.Motivos[0].Valor) != "800.00" ||
		res.Motivos[2].Quantidade != 1 || len(res.Concorrentes) != 1 || res.Concorrentes[0].Nome != "Construtora Lua" {
		t.Fatalf("resultados: %+v", res)
	}
	a.ok(200, a.leitor, "GET", "/resultados?de=2027-01-01", "", &res)
	if res.Ganhos.Quantidade != 0 || res.TaxaDeConversao != nil {
		t.Fatalf("resultados vazios: %+v", res)
	}
	var nomes []string
	a.ok(200, a.leitor, "GET", "/concorrentes", "", &nomes)
	if len(nomes) != 1 || nomes[0] != "Construtora Lua" {
		t.Fatalf("concorrentes: %v", nomes)
	}
	var pessoas []respostaDaPessoa
	a.ok(200, a.leitor, "GET", "/responsaveis", "", &pessoas)
	if len(pessoas) != 2 {
		t.Fatalf("responsáveis: %v", pessoas)
	}
}

func TestModeloEProposta(t *testing.T) {
	a := montar(t)
	var md Modelo
	a.ok(200, a.leitor, "GET", "/modelo", "", &md)
	if md.ValidadeEmDias != 15 || md.CondicoesDePagamento == "" || md.Versao != 0 {
		t.Fatalf("modelo padrão: %+v", md)
	}
	a.campo("validadeEmDias", a.a, "PUT", "/modelo", `{"validadeEmDias":0,"versao":0}`)
	a.ok(200, a.a, "PUT", "/modelo", `{"condicoesDePagamento":"À vista","observacoes":"Material incluso",`+
		`"rodape":"Obrigado pela preferência","validadeEmDias":30,"versao":0}`, &md)
	if md.Versao != 1 || md.ValidadeEmDias != 30 || md.Rodape != "Obrigado pela preferência" {
		t.Fatalf("modelo salvo: %+v", md)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/modelo", `{"validadeEmDias":30,"versao":0}`)

	o := a.criar(a.a, corpoBasico)
	var p struct {
		Orcamento    orcamentoJSON `json:"orcamento"`
		Empresa      struct{ Nome, Cnpj, Endereco, LogoAtualizadoEm string }
		Rodape       string `json:"rodape"`
		TotalEmReais string `json:"totalEmReais"`
	}
	a.ok(200, a.leitor, "GET", "/"+o.ID+"/proposta", "", &p)
	if p.Orcamento.ID != o.ID || p.Empresa.Nome != "Construtora Sol" || p.Empresa.Cnpj != "11.222.333/0001-81" ||
		p.Rodape != "Obrigado pela preferência" || p.TotalEmReais != "R$ 2.523,25" ||
		p.Empresa.LogoAtualizadoEm != "2026-12-12T10:00:00Z" {
		t.Fatalf("proposta: %+v", p)
	}
}

func TestGanhouViraContrato(t *testing.T) {
	a := montar(t)
	o := a.criar(a.a, corpoBasico)
	caminho := "/" + o.ID + "/contrato"
	a.erro(422, "ORCAMENTOS.ORCAMENTO_NAO_GANHO", a.a, "POST", caminho, `{"versao":0}`)
	a.ok(200, a.a, "POST", "/"+o.ID+"/etapa", etapa(Ganho, 0, ""), nil)
	a.erro(403, "ORCAMENTOS.SEM_ACESSO_A_CONTRATOS", a.semContrato, "POST", caminho, `{"versao":1}`)
	a.licencas.tirar(a.empresaA, ModuloContratos)
	a.erro(422, "ORCAMENTOS.CONTRATOS_INDISPONIVEL", a.a, "POST", caminho, `{"versao":1}`)
	a.licencas.mu.Lock()
	delete(a.licencas.sem, a.empresaA.String()+"|"+ModuloContratos)
	a.licencas.mu.Unlock()

	var e orcamentoJSON
	a.ok(200, a.a, "POST", caminho, `{"versao":1}`, &e)
	if e.ContratoID == nil || *e.ContratoNumero != 7 || e.Historico[0].Descricao != "Criou o contrato nº 7" {
		t.Fatalf("com contrato: %+v", e)
	}
	n := a.contratos.criados[*e.ContratoID]
	if n.Titulo != "Reforma da cozinha" || n.ParteNome != "Maria Lima" || n.ParteDocumento != "52998224725" ||
		*n.Centavos != 252325 || n.DataInicio != "2026-12-07" ||
		!strings.Contains(n.Observacoes, "- Piso porcelanato: 12.5 m² × R$ 89,90 = R$ 1.123,75") {
		t.Fatalf("contrato pedido: %+v", n)
	}
	if *e.ContratoID != idDoContrato(o.ID) {
		t.Fatal("o id do contrato deve ser o do orçamento")
	}
	a.erro(409, "ORCAMENTOS.CONTRATO_JA_CRIADO", a.a, "POST", caminho, `{"versao":2}`)
	a.erro(422, "ORCAMENTOS.ORCAMENTO_COM_CONTRATO", a.a, "POST", "/"+o.ID+"/etapa", etapa(Perdido, 2, `,"motivoDaPerda":"PRECO"`))
}

func TestIsolamentoEntreEmpresasELicenca(t *testing.T) {
	a := montar(t)
	o := a.criar(a.a, corpoBasico)
	a.erro(404, "ORCAMENTOS.ORCAMENTO_NAO_ENCONTRADO", a.b, "GET", "/"+o.ID, "")
	a.erro(404, "ORCAMENTOS.ORCAMENTO_NAO_ENCONTRADO", a.b, "PUT", "/"+o.ID, corpoBasico)
	a.erro(404, "ORCAMENTOS.ORCAMENTO_NAO_ENCONTRADO", a.b, "POST", "/"+o.ID+"/etapa", etapa(Ganho, 0, ""))
	a.erro(404, "ORCAMENTOS.ORCAMENTO_NAO_ENCONTRADO", a.b, "GET", "/"+o.ID+"/proposta", "")
	a.erro(404, "ORCAMENTOS.ORCAMENTO_NAO_ENCONTRADO", a.b, "DELETE", "/"+o.ID, "")
	var pagina struct {
		TotalItens int64 `json:"totalItens"`
	}
	a.ok(200, a.b, "GET", "", "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatalf("a empresa B viu orçamentos da A: %+v", pagina)
	}
	// o número começa em 1 em cada empresa
	if outro := a.criar(a.b, corpoBasico); outro.Numero != 1 {
		t.Fatalf("número na empresa B: %d", outro.Numero)
	}
	var pessoas []respostaDaPessoa
	a.ok(200, a.b, "GET", "/responsaveis", "", &pessoas)
	if len(pessoas) != 0 {
		t.Fatalf("responsáveis de outra empresa: %v", pessoas)
	}
	a.licencas.tirar(a.empresaA, Codigo)
	a.erro(403, "COMUM.MODULO_NAO_LICENCIADO", a.a, "GET", "", "")
}
