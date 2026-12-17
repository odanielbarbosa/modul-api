package compras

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
	estoqueapi "github.com/odanielbarbosa/modul-api/internal/estoque/api"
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

type usuariosFalsos struct{ pessoas map[string]Pessoa }

func (u usuariosFalsos) Ativo(_ context.Context, _ tenant.EmpresaID, id string) (Pessoa, bool, error) {
	p, ok := u.pessoas[id]
	return p, ok, nil
}

type empresasFalsas struct{}

func (empresasFalsas) Dados(context.Context, tenant.EmpresaID) (DadosDaEmpresa, bool, error) {
	return DadosDaEmpresa{RazaoSocial: "CONSTRUTORA SOL LTDA", NomeFantasia: "Construtora Sol", Cnpj: "11222333000181"},
		true, nil
}

// estoqueFalso guarda as entradas pelo id (repetir não grava outra) e libera o Estoque conforme as licenças.
type estoqueFalso struct {
	mu       sync.Mutex
	licencas *licencas
	entradas map[string]estoqueapi.EntradaDeCompra
	chamadas int
}

func (f *estoqueFalso) EstoqueLiberado(ctx context.Context, e tenant.EmpresaID) (bool, error) {
	return f.licencas.Vigente(ctx, e, ModuloEstoque)
}

func (f *estoqueFalso) RegistrarEntradaDeCompra(_ context.Context, _ tenant.EmpresaID, d estoqueapi.EntradaDeCompra) (
	estoqueapi.EntradaRegistrada, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chamadas++
	if _, ok := f.entradas[d.ID]; !ok {
		f.entradas[d.ID] = d
	}
	var contas []string
	if d.Conta != nil {
		for i := range d.Conta.Parcelas {
			contas = append(contas, d.ID[:8]+"-"+string(rune('a'+i)))
		}
	}
	return estoqueapi.EntradaRegistrada{ID: d.ID, ContaIDs: contas}, nil
}

type ambiente struct {
	t        *testing.T
	h        http.Handler
	relogio  *relogio.Fixo
	licencas *licencas
	estoque  *estoqueFalso
	emissor  *auth.Emissor
	// a: empresa A com tudo (e editar Estoque e Financeiro); semEstoque: A sem editar o Estoque; b: outra empresa;
	// leitor: A só visualiza.
	a, semEstoque, b, leitor string
	empresaA, empresaB       uuid.UUID
	ana                      uuid.UUID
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
		licencas: &licencas{sem: map[string]bool{}}}
	a.estoque = &estoqueFalso{licencas: a.licencas, entradas: map[string]estoqueapi.EntradaDeCompra{}}
	usuarios := usuariosFalsos{pessoas: map[string]Pessoa{a.ana.String(): {ID: a.ana.String(), Nome: "Ana Souza"}}}
	m := Novo(Deps{Dynamo: c, Relogio: r, Licencas: a.licencas, Usuarios: usuarios, Empresas: empresasFalsas{},
		Estoque: a.estoque})
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, m)
	todos := []string{AcessoVisualizar, AcessoEditar}
	a.a = a.token(a.ana, a.empresaA, append(todos, AcessoEditarEstoque, AcessoEditarFinanceiro))
	a.semEstoque = a.token(uuid.New(), a.empresaA, todos)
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

type pedidoJSON struct {
	ID         string          `json:"id"`
	Numero     int64           `json:"numero"`
	Situacao   string          `json:"situacao"`
	Subtotal   json.RawMessage `json:"subtotal"`
	Total      json.RawMessage `json:"total"`
	Atrasado   bool            `json:"atrasado"`
	EntradaID  *string         `json:"entradaId"`
	ContaIDs   []string        `json:"contaIds"`
	RecebidoEm *string         `json:"recebidoEm"`
	Previsao   *string         `json:"previsaoDeEntrega"`
	Fornecedor struct {
		Nome      string  `json:"nome"`
		Documento *string `json:"documento"`
	} `json:"fornecedor"`
	Itens []struct {
		MaterialID    *string         `json:"materialId"`
		ValorUnitario json.RawMessage `json:"valorUnitario"`
		Total         json.RawMessage `json:"total"`
	} `json:"itens"`
	CotacaoNumero *int64  `json:"cotacaoNumero"`
	AprovadoPor   *string `json:"aprovadoPor"`
	Historico     []struct {
		Descricao string `json:"descricao"`
	} `json:"historico"`
	Versao int64 `json:"versao"`
}

const material1 = "11111111-1111-4111-8111-111111111111"
const material2 = "22222222-2222-4222-8222-222222222222"
const local1 = "33333333-3333-4333-8333-333333333333"

func corpoDePedido(extra string) string {
	return `{"fornecedor":{"nome":"Casa do Cimento","documento":"11.222.333/0001-81"},
		"itens":[{"materialId":"` + material1 + `","descricao":"Cimento CP-II 50 kg","unidade":"sc","quantidade":10,"valorUnitario":"32.90"},
		{"materialId":"` + material2 + `","descricao":"Areia média","unidade":"m3","quantidade":2.5,"valorUnitario":120}],
		"frete":50,"desconto":"10.00","localId":"` + local1 + `"` + extra + `}`
}

func TestPedidoDoRascunhoAoRecebidoComEntradaNoEstoque(t *testing.T) {
	a := montar(t)
	var p pedidoJSON
	a.ok(201, a.a, "POST", "/pedidos", corpoDePedido(`,"previsaoDeEntrega":"2026-12-05"`), &p)
	// 10 × 32,90 = 329,00; 2,5 × 120 = 300,00; + 50 de frete − 10 de desconto
	if p.Numero != 1 || p.Situacao != Rascunho || string(p.Subtotal) != "629.00" || string(p.Total) != "669.00" {
		t.Fatalf("pedido novo: %+v", p)
	}
	if p.Fornecedor.Documento == nil || *p.Fornecedor.Documento != "11222333000181" {
		t.Fatalf("documento só com os dígitos: %+v", p.Fornecedor)
	}
	if p.Atrasado {
		t.Fatal("rascunho não fica atrasado")
	}
	// receber antes de aprovar não vale
	a.erro(422, "COMPRAS.PEDIDO_NAO_APROVADO", a.a, "POST", "/pedidos/"+p.ID+"/receber",
		`{"versao":`+itoa(p.Versao)+`}`)
	a.ok(200, a.a, "POST", "/pedidos/"+p.ID+"/aprovar", `{"versao":`+itoa(p.Versao)+`}`, &p)
	if p.Situacao != Aprovado || p.AprovadoPor == nil || *p.AprovadoPor != "Ana Souza" || !p.Atrasado {
		t.Fatalf("aprovado (e atrasado: previsão em 05/12, hoje 07/12): %+v", p)
	}
	// aprovado não se edita nem se exclui
	a.erro(422, "COMPRAS.PEDIDO_NAO_E_RASCUNHO", a.a, "PUT", "/pedidos/"+p.ID,
		corpoDePedido(`,"versao":`+itoa(p.Versao)))
	a.erro(422, "COMPRAS.PEDIDO_NAO_E_RASCUNHO", a.a, "DELETE", "/pedidos/"+p.ID, "")
	// a conta a pagar precisa somar o total
	a.campo("conta.parcelas", a.a, "POST", "/pedidos/"+p.ID+"/receber",
		`{"noEstoque":true,"versao":`+itoa(p.Versao)+`,"conta":{"parcelas":[{"vencimento":"2027-01-07","valor":600}]}}`)
	// sem o acesso de editar o Estoque
	a.erro(403, "COMPRAS.SEM_ACESSO_AO_ESTOQUE", a.semEstoque, "POST", "/pedidos/"+p.ID+"/receber",
		`{"noEstoque":true,"versao":`+itoa(p.Versao)+`}`)
	corpo := `{"noEstoque":true,"numeroNota":"4521","data":"2026-12-07","versao":` + itoa(p.Versao) +
		`,"conta":{"parcelas":[{"vencimento":"2027-01-07","valor":"334.50"},{"vencimento":"2027-02-07","valor":"334.50"}]}}`
	a.ok(200, a.a, "POST", "/pedidos/"+p.ID+"/receber", corpo, &p)
	if p.Situacao != Recebido || p.EntradaID == nil || len(p.ContaIDs) != 2 || *p.RecebidoEm != "2026-12-07" || p.Atrasado {
		t.Fatalf("recebido: %+v", p)
	}
	en := a.estoque.entradas[*p.EntradaID]
	if en.LocalID != local1 || en.NumeroNota != "4521" || len(en.Itens) != 2 || en.Itens[1].Quantidade != 2500 ||
		en.Itens[0].CustoUnitario != 3290 || en.Frete != 5000 || en.Desconto != 1000 || en.Conta.Categoria != "Material" {
		t.Fatalf("entrada no estoque: %+v", en)
	}
	// repetir devolve o mesmo pedido, sem outra entrada
	a.ok(200, a.a, "POST", "/pedidos/"+p.ID+"/receber", corpo, &p)
	if len(a.estoque.entradas) != 1 {
		t.Fatalf("repetir não grava outra entrada: %d", len(a.estoque.entradas))
	}
	// recebido não se cancela
	a.erro(422, "COMPRAS.PEDIDO_RECEBIDO", a.a, "POST", "/pedidos/"+p.ID+"/cancelar", `{"versao":`+itoa(p.Versao)+`}`)
}

func TestReceberSemEstoqueEItemSemMaterial(t *testing.T) {
	a := montar(t)
	var p pedidoJSON
	a.ok(201, a.a, "POST", "/pedidos", `{"fornecedor":{"nome":"Elétrica Luz"},
		"itens":[{"descricao":"Mão de obra da instalação","quantidade":1,"valorUnitario":800}]}`, &p)
	a.ok(200, a.a, "POST", "/pedidos/"+p.ID+"/aprovar", `{"versao":`+itoa(p.Versao)+`}`, &p)
	a.erro(422, "COMPRAS.ITEM_SEM_MATERIAL", a.a, "POST", "/pedidos/"+p.ID+"/receber",
		`{"noEstoque":true,"localId":"`+local1+`","versao":`+itoa(p.Versao)+`}`)
	a.campo("conta", a.a, "POST", "/pedidos/"+p.ID+"/receber",
		`{"versao":`+itoa(p.Versao)+`,"conta":{"parcelas":[{"vencimento":"2027-01-07","valor":800}]}}`)
	a.campo("data", a.a, "POST", "/pedidos/"+p.ID+"/receber", `{"data":"2026-12-08","versao":`+itoa(p.Versao)+`}`)
	a.ok(200, a.a, "POST", "/pedidos/"+p.ID+"/receber", `{"versao":`+itoa(p.Versao)+`}`, &p)
	if p.Situacao != Recebido || p.EntradaID != nil || *p.RecebidoEm != "2026-12-07" {
		t.Fatalf("recebido sem estoque: %+v", p)
	}
	if len(a.estoque.entradas) != 0 {
		t.Fatal("sem noEstoque não grava entrada")
	}
	// sem a licença do Estoque
	var q pedidoJSON
	a.ok(201, a.a, "POST", "/pedidos", corpoDePedido(""), &q)
	a.ok(200, a.a, "POST", "/pedidos/"+q.ID+"/aprovar", `{"versao":`+itoa(q.Versao)+`}`, &q)
	a.licencas.tirar(a.empresaA, ModuloEstoque)
	a.erro(422, "COMPRAS.ESTOQUE_INDISPONIVEL", a.a, "POST", "/pedidos/"+q.ID+"/receber",
		`{"noEstoque":true,"versao":`+itoa(q.Versao)+`}`)
}

func TestPedidoValidacaoEdicaoCancelamentoEDuplicar(t *testing.T) {
	a := montar(t)
	a.campo("fornecedor.nome", a.a, "POST", "/pedidos", `{"fornecedor":{"nome":" "},"itens":[]}`)
	a.campo("itens", a.a, "POST", "/pedidos", `{"fornecedor":{"nome":"X"},"itens":[]}`)
	a.campo("itens[0].quantidade", a.a, "POST", "/pedidos",
		`{"fornecedor":{"nome":"X"},"itens":[{"descricao":"A","quantidade":0,"valorUnitario":1}]}`)
	a.campo("fornecedor.documento", a.a, "POST", "/pedidos",
		`{"fornecedor":{"nome":"X","documento":"123"},"itens":[{"descricao":"A","quantidade":1,"valorUnitario":1}]}`)
	a.campo("desconto", a.a, "POST", "/pedidos",
		`{"fornecedor":{"nome":"X"},"itens":[{"descricao":"A","quantidade":1,"valorUnitario":10}],"desconto":11}`)
	var p pedidoJSON
	a.ok(201, a.a, "POST", "/pedidos", corpoDePedido(""), &p)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/pedidos/"+p.ID, corpoDePedido(`,"versao":99`))
	a.ok(200, a.a, "PUT", "/pedidos/"+p.ID, `{"fornecedor":{"nome":"Casa do Cimento"},
		"itens":[{"descricao":"Cimento","quantidade":20,"valorUnitario":30}],"versao":`+itoa(p.Versao)+`}`, &p)
	if string(p.Total) != "600.00" || len(p.Itens) != 1 || p.Itens[0].MaterialID != nil {
		t.Fatalf("editado: %+v", p)
	}
	var copia pedidoJSON
	a.ok(201, a.a, "POST", "/pedidos/"+p.ID+"/duplicar", "", &copia)
	if copia.Numero != 2 || copia.Situacao != Rascunho || string(copia.Total) != "600.00" {
		t.Fatalf("cópia: %+v", copia)
	}
	a.ok(200, a.a, "POST", "/pedidos/"+p.ID+"/cancelar", `{"motivo":"Fornecedor sem estoque","versao":`+itoa(p.Versao)+`}`, &p)
	if p.Situacao != Cancelado || !strings.Contains(p.Historico[0].Descricao, "Fornecedor sem estoque") {
		t.Fatalf("cancelado: %+v", p)
	}
	a.ok(204, a.a, "DELETE", "/pedidos/"+copia.ID, "", nil)
	a.erro(404, "COMPRAS.PEDIDO_NAO_ENCONTRADO", a.a, "GET", "/pedidos/"+copia.ID, "")
	// lista, filtros e resumo
	var outro pedidoJSON
	a.ok(201, a.a, "POST", "/pedidos", corpoDePedido(`,"previsaoDeEntrega":"2026-12-01"`), &outro)
	a.ok(200, a.a, "POST", "/pedidos/"+outro.ID+"/aprovar", `{"versao":`+itoa(outro.Versao)+`}`, nil)
	var pagina struct {
		Itens      []pedidoJSON `json:"itens"`
		TotalItens int          `json:"totalItens"`
	}
	a.ok(200, a.a, "GET", "/pedidos?situacao=APROVADO", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].ID != outro.ID {
		t.Fatalf("filtro de situação: %+v", pagina)
	}
	a.ok(200, a.a, "GET", "/pedidos?busca=cimento", "", &pagina)
	if pagina.TotalItens != 2 {
		t.Fatalf("busca: %+v", pagina)
	}
	a.ok(200, a.a, "GET", "/pedidos?atrasados=true", "", &pagina)
	if pagina.TotalItens != 1 {
		t.Fatalf("atrasados: %+v", pagina)
	}
	var resumo struct {
		ParaReceber int `json:"paraReceber"`
		Atrasados   int `json:"atrasados"`
	}
	a.ok(200, a.a, "GET", "/resumo", "", &resumo)
	if resumo.ParaReceber != 1 || resumo.Atrasados != 1 {
		t.Fatalf("resumo: %+v", resumo)
	}
	var fornecedores []struct {
		Nome string `json:"nome"`
	}
	a.ok(200, a.a, "GET", "/fornecedores", "", &fornecedores)
	if len(fornecedores) != 1 || fornecedores[0].Nome != "Casa do Cimento" {
		t.Fatalf("fornecedores usados sem repetir: %+v", fornecedores)
	}
	var doc struct {
		Empresa struct {
			RazaoSocial string `json:"razaoSocial"`
		} `json:"empresa"`
		Pedido pedidoJSON `json:"pedido"`
	}
	a.ok(200, a.leitor, "GET", "/pedidos/"+outro.ID+"/documento", "", &doc)
	if doc.Empresa.RazaoSocial != "CONSTRUTORA SOL LTDA" || doc.Pedido.ID != outro.ID {
		t.Fatalf("documento: %+v", doc)
	}
}

func TestAcessosLicencaEOutraEmpresa(t *testing.T) {
	a := montar(t)
	var p pedidoJSON
	a.ok(201, a.a, "POST", "/pedidos", corpoDePedido(""), &p)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/pedidos", corpoDePedido(""))
	a.ok(200, a.leitor, "GET", "/pedidos/"+p.ID, "", nil)
	a.erro(404, "COMPRAS.PEDIDO_NAO_ENCONTRADO", a.b, "GET", "/pedidos/"+p.ID, "")
	var pagina struct {
		TotalItens int `json:"totalItens"`
	}
	a.ok(200, a.b, "GET", "/pedidos", "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatal("a outra empresa não vê o pedido")
	}
	a.licencas.tirar(a.empresaA, Codigo)
	a.erro(403, "COMUM.MODULO_NAO_LICENCIADO", a.a, "GET", "/pedidos", "")
}

type cotacaoJSON struct {
	ID       string `json:"id"`
	Numero   int64  `json:"numero"`
	Situacao string `json:"situacao"`
	Itens    []struct {
		MelhorPropostaID *string `json:"melhorPropostaId"`
	} `json:"itens"`
	Propostas []struct {
		ID         string            `json:"id"`
		Total      json.RawMessage   `json:"total"`
		Completa   bool              `json:"completa"`
		MenorTotal bool              `json:"menorTotal"`
		Precos     []json.RawMessage `json:"precos"`
		Fornecedor struct {
			Nome string `json:"nome"`
		} `json:"fornecedor"`
	} `json:"propostas"`
	PedidoID     *string `json:"pedidoId"`
	PedidoNumero *int64  `json:"pedidoNumero"`
	VencedoraID  *string `json:"vencedoraId"`
	Versao       int64   `json:"versao"`
}

func TestCotacaoComparaEGeraPedido(t *testing.T) {
	a := montar(t)
	corpo := `{"titulo":"Material da laje","centroDeCustoId":"44444444-4444-4444-8444-444444444444",
		"itens":[{"materialId":"` + material1 + `","descricao":"Cimento","unidade":"sc","quantidade":10},
		{"descricao":"Ferro 10 mm","unidade":"br","quantidade":20}],
		"propostas":[
		{"fornecedor":{"nome":"Casa do Cimento"},"precos":[32,45],"frete":30,"prazoDeEntregaDias":3},
		{"fornecedor":{"nome":"Depósito Bom Preço"},"precos":[30,48],"frete":0,"prazoDeEntregaDias":5,"condicoes":"28 dias"},
		{"fornecedor":{"nome":"Ferragens Sul"},"precos":[null,40]}]}`
	var c cotacaoJSON
	a.ok(201, a.a, "POST", "/cotacoes", corpo, &c)
	// Casa: 320 + 900 + 30 = 1250; Bom Preço: 300 + 960 = 1260; Ferragens: incompleta (800)
	if c.Numero != 1 || c.Situacao != CotacaoAberta || len(c.Propostas) != 3 {
		t.Fatalf("cotação nova: %+v", c)
	}
	casa, bom, ferragens := c.Propostas[0], c.Propostas[1], c.Propostas[2]
	if string(casa.Total) != "1250.00" || !casa.MenorTotal || bom.MenorTotal || ferragens.Completa ||
		string(ferragens.Precos[0]) != "null" {
		t.Fatalf("totais: %+v", c.Propostas)
	}
	if *c.Itens[0].MelhorPropostaID != bom.ID || *c.Itens[1].MelhorPropostaID != ferragens.ID {
		t.Fatalf("melhor preço por item: %+v", c.Itens)
	}
	a.campo("propostas[1].fornecedor.nome", a.a, "PUT", "/cotacoes/"+c.ID, `{"titulo":"X",
		"itens":[{"descricao":"A","quantidade":1}],"propostas":[{"fornecedor":{"nome":"Sul"}},{"fornecedor":{"nome":"sul"}}],
		"versao":`+itoa(c.Versao)+`}`)
	a.erro(422, "COMPRAS.PROPOSTA_INCOMPLETA", a.a, "POST", "/cotacoes/"+c.ID+"/pedido",
		`{"propostaId":"`+ferragens.ID+`","versao":`+itoa(c.Versao)+`}`)
	var p pedidoJSON
	a.ok(201, a.a, "POST", "/cotacoes/"+c.ID+"/pedido", `{"propostaId":"`+bom.ID+`","versao":`+itoa(c.Versao)+`}`, &p)
	if p.Situacao != Rascunho || p.Fornecedor.Nome != "Depósito Bom Preço" || string(p.Total) != "1260.00" ||
		p.CotacaoNumero == nil || *p.CotacaoNumero != 1 || *p.Previsao != "2026-12-12" || *p.Itens[0].MaterialID != material1 {
		t.Fatalf("pedido da cotação: %+v", p)
	}
	a.ok(200, a.a, "GET", "/cotacoes/"+c.ID, "", &c)
	if c.Situacao != CotacaoFechada || *c.PedidoID != p.ID || *c.PedidoNumero != p.Numero || *c.VencedoraID != bom.ID {
		t.Fatalf("cotação fechada: %+v", c)
	}
	// repetir devolve o mesmo pedido
	var de2 pedidoJSON
	a.ok(201, a.a, "POST", "/cotacoes/"+c.ID+"/pedido", `{"propostaId":"`+bom.ID+`","versao":0}`, &de2)
	if de2.ID != p.ID {
		t.Fatal("repetir não gera outro pedido")
	}
	a.erro(422, "COMPRAS.COTACAO_FECHADA", a.a, "PUT", "/cotacoes/"+c.ID, corpo[:len(corpo)-1]+`,"versao":`+itoa(c.Versao)+`}`)
	a.erro(422, "COMPRAS.COTACAO_COM_PEDIDO", a.a, "DELETE", "/cotacoes/"+c.ID, "")
	var pagina struct {
		Itens []struct {
			MenorTotal   json.RawMessage `json:"menorTotal"`
			Respondidas  int             `json:"respondidas"`
			PedidoNumero *int64          `json:"pedidoNumero"`
		} `json:"itens"`
	}
	a.ok(200, a.a, "GET", "/cotacoes?busca=ferro", "", &pagina)
	if len(pagina.Itens) != 1 || string(pagina.Itens[0].MenorTotal) != "1250.00" || pagina.Itens[0].Respondidas != 3 {
		t.Fatalf("lista de cotações: %+v", pagina)
	}
	var outra cotacaoJSON
	a.ok(201, a.a, "POST", "/cotacoes", `{"titulo":"Tinta","itens":[{"descricao":"Tinta 18 L","quantidade":2}]}`, &outra)
	a.ok(200, a.a, "POST", "/cotacoes/"+outra.ID+"/cancelar", `{"versao":`+itoa(outra.Versao)+`}`, &outra)
	if outra.Situacao != CotacaoCancelada {
		t.Fatalf("cancelada: %+v", outra)
	}
	a.ok(204, a.a, "DELETE", "/cotacoes/"+outra.ID, "", nil)
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
