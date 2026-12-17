package financeiro

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// conferenciaVigente aceita todo token (o módulo plataforma não entra nestes testes).
type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

type licencaFixa struct{ ok bool }

func (l *licencaFixa) Vigente(context.Context, tenant.EmpresaID, string) (bool, error) {
	return l.ok, nil
}

type usuariosFixos map[string]Destinatario

func (u usuariosFixos) Buscar(_ context.Context, _ tenant.EmpresaID, id string) (Destinatario, bool, error) {
	d, ok := u[id]
	return d, ok, nil
}

type email struct {
	para, assunto, html string
	anexos              []AnexoDoEmail
}

type correioDeTeste struct{ enviados []email }

func (c *correioDeTeste) EnviarComAnexos(_ context.Context, para, assunto, html string, anexos []AnexoDoEmail) error {
	c.enviados = append(c.enviados, email{para, assunto, html, anexos})
	return nil
}

func (c *correioDeTeste) Enviar(_ context.Context, para, assunto, html string) error {
	c.enviados = append(c.enviados, email{para: para, assunto: assunto, html: html})
	return nil
}

type ambiente struct {
	t        *testing.T
	h        http.Handler
	m        *Modulo
	fila     *fila.Fila
	relogio  *relogio.Fixo
	licenca  *licencaFixa
	usuarios usuariosFixos
	correio  *correioDeTeste
	emissor  *auth.Emissor
	trilha   *trilhaDeTeste
	// tokens: A e B são duas empresas com acesso total; leitor (empresa A) só visualiza.
	a, b, leitor string
	empresaA     uuid.UUID
	usuarioA     uuid.UUID
}

func montar(t *testing.T, arqs arquivos.Arquivos) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) // 9h em São Paulo
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, append(app.Tabelas(&Modulo{}), tabelaDaTrilha)...)
	d := app.NovasDeps(c, r, emissor)
	a := &ambiente{t: t, fila: d.Fila, relogio: r, licenca: &licencaFixa{ok: true}, usuarios: usuariosFixos{},
		correio: &correioDeTeste{}, emissor: emissor, empresaA: uuid.New(), usuarioA: uuid.New(), trilha: novaTrilhaDeTeste(t, c)}
	a.m = Novo(Deps{Dynamo: c, Relogio: r, Fila: d.Fila, Travas: d.Travas, Arquivos: arqs, Licencas: a.licenca,
		Usuarios: a.usuarios, Correio: a.correio, Auditoria: a.trilha}, Config{URLDoApp: "https://app.modul.com.br/"})
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, a.m)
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
		a.t.Fatalf("%s %s: esperava %d %s, veio %d %s", metodo, caminho, status, codigo, rec.Code, rec.Body.String())
	}
	return p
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

type lanc struct {
	ID                      string  `json:"id"`
	Numero                  *int64  `json:"numero"`
	Tipo                    string  `json:"tipo"`
	Valor                   float64 `json:"valor"`
	Descricao               string  `json:"descricao"`
	Categoria               string  `json:"categoria"`
	Situacao                string  `json:"situacao"`
	DataVencimento          string  `json:"dataVencimento"`
	DataPagamento           *string `json:"dataPagamento"`
	Recorrente              bool    `json:"recorrente"`
	Versao                  *int64  `json:"versao"`
	CentroDeCustoID         *string `json:"centroDeCustoId"`
	CentroDeCustoNome       *string `json:"centroDeCustoNome"`
	FornecedorOuClienteID   *string `json:"fornecedorOuClienteId"`
	FornecedorOuClienteNome *string `json:"fornecedorOuClienteNome"`
	ParcelamentoID          *string `json:"parcelamentoId"`
	Parcela                 *int    `json:"parcela"`
	Parcelas                *int    `json:"parcelas"`
	QuantidadeDeAnexos      int     `json:"quantidadeDeAnexos"`
}

type comID struct {
	ID     string `json:"id"`
	Versao int64  `json:"versao"`
}

func (a *ambiente) lancar(token, corpo string) lanc {
	a.t.Helper()
	var l lanc
	a.ok(201, token, "POST", "/contas", corpo, &l)
	return l
}

func (a *ambiente) criarCentroDeCusto(token, nome string) string {
	a.t.Helper()
	var o comID
	a.ok(201, token, "POST", "/centros-de-custo", `{"nome":"`+nome+`"}`, &o)
	return o.ID
}

var uuidNoTexto = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// ---------------------------------------------------------------------------------------------------------------

func TestCategorias(t *testing.T) {
	a := montar(t, nil)
	a.ok(200, a.a, "GET", "/categorias", "", nil)
	if rec := a.chamar(a.a, "GET", "/categorias", ""); corpo(rec) != "[]" {
		t.Fatalf("lista vazia: %s", rec.Body.String())
	}
	rec := a.ok(201, a.a, "POST", "/categorias", `{"nome":"  Mão   de obra ","tipo":"despesa"}`, nil)
	var c struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &c)
	esperado := `{"id":"` + c.ID + `","nome":"Mão de obra","tipo":"DESPESA","ativa":true,"versao":0}`
	if corpo(rec) != esperado || rec.Header().Get("Location") != raiz+"/categorias/"+c.ID {
		t.Fatalf("criar: %s %s", rec.Body.String(), rec.Header().Get("Location"))
	}
	a.erro(409, "FINANCEIRO.CATEGORIA_JA_EXISTE", a.a, "POST", "/categorias", `{"nome":"mão de OBRA"}`)
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/categorias", `{"nome":" "}`)
	if !temCampo(p, "nome", "nome é obrigatório") {
		t.Fatalf("validação: %+v", p)
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/categorias", `{"nome":"X","tipo":"OUTRO"}`)
	// outra empresa pode ter o mesmo nome
	a.ok(201, a.b, "POST", "/categorias", `{"nome":"Mão de obra"}`, nil)

	a.ok(200, a.a, "PUT", "/categorias/"+c.ID, `{"nome":"Mão de Obra","versao":0,"ativa":false}`, nil)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/categorias/"+c.ID, `{"nome":"Outra","versao":0}`)
	a.ok(201, a.a, "POST", "/categorias", `{"nome":"Material"}`, nil)
	a.erro(409, "FINANCEIRO.CATEGORIA_JA_EXISTE", a.a, "PUT", "/categorias/"+c.ID, `{"nome":"MATERIAL"}`)

	var lista []struct {
		Nome  string `json:"nome"`
		Ativa bool   `json:"ativa"`
	}
	a.ok(200, a.a, "GET", "/categorias", "", &lista)
	if len(lista) != 2 || lista[0].Nome != "Material" || lista[1].Nome != "Mão de Obra" || lista[1].Ativa {
		t.Fatalf("lista: %+v", lista)
	}

	a.lancar(a.a, `{"tipo":"DESPESA","valor":10,"descricao":"x","categoria":"mão de obra","dataVencimento":"2026-12-10"}`)
	a.erro(409, "FINANCEIRO.CATEGORIA_EM_USO", a.a, "DELETE", "/categorias/"+c.ID, "")
	a.erro(404, "FINANCEIRO.CATEGORIA_NAO_ENCONTRADA", a.b, "DELETE", "/categorias/"+c.ID, "")
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "DELETE", "/categorias/abc", "")

	var material comID
	for _, it := range lista {
		_ = it
	}
	var todas []comID
	a.ok(200, a.a, "GET", "/categorias", "", &todas)
	material = todas[0]
	a.ok(204, a.a, "DELETE", "/categorias/"+material.ID, "", nil)
	a.ok(201, a.a, "POST", "/categorias", `{"nome":"Material"}`, nil) // o nome ficou livre
}

func TestFornecedoresOuClientes(t *testing.T) {
	a := montar(t, nil)
	var c comID
	rec := a.ok(201, a.a, "POST", "/fornecedores-e-clientes",
		`{"nome":"Depósito São Jorge","tipo":"FORNECEDOR","documento":"11.222.333/0001-81","email":"Compras@Deposito.com"}`, &c)
	esperado := `{"id":"` + c.ID + `","nome":"Depósito São Jorge","tipo":"FORNECEDOR","documento":"11222333000181",` +
		`"telefone":null,"email":"compras@deposito.com","observacoes":null,"funcao":null,"chavePix":null,"salario":null,"diaria":null,"ativa":true,"versao":0}`
	if corpo(rec) != esperado {
		t.Fatalf("criar: %s", rec.Body.String())
	}
	a.erro(422, "FINANCEIRO.DOCUMENTO_INVALIDO", a.a, "POST", "/fornecedores-e-clientes", `{"nome":"X","tipo":"CLIENTE","documento":"123"}`)
	a.erro(409, "FINANCEIRO.FORNECEDOR_OU_CLIENTE_JA_EXISTE", a.a, "POST", "/fornecedores-e-clientes", `{"nome":"depósito são jorge","tipo":"CLIENTE"}`)

	l := a.lancar(a.a, `{"tipo":"DESPESA","valor":"100.50","descricao":"Cimento","categoria":"Material",`+
		`"dataVencimento":"2026-12-10","fornecedorOuClienteId":"`+c.ID+`"}`)
	if l.FornecedorOuClienteNome == nil || *l.FornecedorOuClienteNome != "Depósito São Jorge" {
		t.Fatalf("lançamento: %+v", l)
	}
	a.ok(200, a.a, "POST", "/contas/"+l.ID+"/pagar", "", nil)
	a.lancar(a.a, `{"tipo":"DESPESA","valor":20,"descricao":"Areia","categoria":"Material",`+
		`"dataVencimento":"2026-12-11","fornecedorOuClienteId":"`+c.ID+`"}`)
	rec = a.ok(200, a.a, "GET", "/fornecedores-e-clientes/"+c.ID, "", nil)
	if !strings.Contains(rec.Body.String(), `"despesasPagas":100.50,"despesasPendentes":20.00,"quantidadeDeContas":2`) {
		t.Fatalf("resumo: %s", rec.Body.String())
	}
	a.erro(409, "FINANCEIRO.FORNECEDOR_OU_CLIENTE_EM_USO", a.a, "DELETE", "/fornecedores-e-clientes/"+c.ID, "")

	var pagina Pagina[comID]
	a.ok(200, a.a, "GET", "/fornecedores-e-clientes?busca=11222&tipo=CLIENTE", "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatalf("FORNECEDOR não entra no filtro CLIENTE: %+v", pagina)
	}
	a.ok(200, a.a, "GET", "/fornecedores-e-clientes?busca=11222", "", &pagina)
	if pagina.TotalItens != 1 {
		t.Fatalf("busca por documento: %+v", pagina)
	}
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", "/fornecedores-e-clientes?ordenar=email", "")
}

func TestCentrosDeCustoResumoEOrcamento(t *testing.T) {
	a := montar(t, nil)
	var o comID
	rec := a.ok(201, a.a, "POST", "/centros-de-custo", `{"nome":" Reforma da Escola ","cliente":"Prefeitura",`+
		`"dataInicio":"2026-01-10","valorContratado":150000}`, &o)
	esperado := `{"id":"` + o.ID + `","nome":"Reforma da Escola","cliente":"Prefeitura","endereco":null,` +
		`"dataInicio":"2026-01-10","dataFim":null,"situacao":"EM_ANDAMENTO","valorContratado":150000.00,` +
		`"criadoEm":"2026-12-07T12:00:00Z","versao":0,"tipo":"OBRA"}`
	if corpo(rec) != esperado {
		t.Fatalf("criar centro de custo:\n%s\n%s", rec.Body.String(), esperado)
	}
	a.erro(409, "FINANCEIRO.CENTRO_DE_CUSTO_JA_EXISTE", a.a, "POST", "/centros-de-custo", `{"nome":"reforma da escola"}`)
	a.erro(422, "FINANCEIRO.PERIODO_DO_CENTRO_DE_CUSTO_INVALIDO", a.a, "POST", "/centros-de-custo", `{"nome":"X","dataInicio":"2026-02-01","dataFim":"2026-01-01"}`)
	a.erro(422, "FINANCEIRO.TIPO_DE_CENTRO_INVALIDO", a.a, "POST", "/centros-de-custo", `{"nome":"X","tipo":"CASA"}`)
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/centros-de-custo", `{"nome":"X","valorContratado":-1}`)
	if !temCampo(p, "valorContratado", "valor contratado não pode ser negativo") {
		t.Fatalf("validação: %+v", p)
	}
	escritorio := a.criarCentroDeCusto(a.a, "Escritório")

	// edição: situação e tipo ausentes mantêm os atuais; o resto ausente fica vazio (valorContratado vira null)
	var editada struct {
		Situacao string `json:"situacao"`
		Tipo     string `json:"tipo"`
		Versao   int64  `json:"versao"`
		Cliente  *string
	}
	a.ok(200, a.a, "PUT", "/centros-de-custo/"+o.ID, `{"nome":"Reforma da Escola Municipal","situacao":"concluida","versao":0}`, &editada)
	if editada.Situacao != "CONCLUIDA" || editada.Tipo != "OBRA" || editada.Versao != 1 || editada.Cliente != nil {
		t.Fatalf("editar: %+v", editada)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/centros-de-custo/"+o.ID, `{"nome":"Y","versao":0}`)

	var pagina Pagina[struct {
		Nome string `json:"nome"`
	}]
	a.ok(200, a.a, "GET", "/centros-de-custo?situacao=EM_ANDAMENTO", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].Nome != "Escritório" {
		t.Fatalf("filtro: %+v", pagina)
	}
	a.ok(200, a.a, "GET", "/centros-de-custo?ordenar=nome,desc", "", &pagina)
	if pagina.Itens[0].Nome != "Reforma da Escola Municipal" {
		t.Fatalf("ordem: %+v", pagina)
	}
	// várias separadas por vírgula, como o filtro "Encerrados" do front
	a.ok(200, a.a, "GET", "/centros-de-custo?situacao=CONCLUIDA,CANCELADA", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].Nome != "Reforma da Escola Municipal" {
		t.Fatalf("encerrados: %+v", pagina)
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/centros-de-custo?situacao=X", "")
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/centros-de-custo?situacao=CONCLUIDA,X", "")

	// contas do centro de custo alimentam o resumo e o orçado × realizado
	base := `"descricao":"x","dataVencimento":"2026-12-10","centroDeCustoId":"` + o.ID + `"`
	a.lancar(a.a, `{"tipo":"RECEITA","valor":1000,"categoria":"Medição",`+base+`}`)
	rec1 := a.lancar(a.a, `{"tipo":"DESPESA","valor":300,"categoria":"Material",`+base+`}`)
	a.lancar(a.a, `{"tipo":"DESPESA","valor":50,"categoria":"Frete",`+base+`}`)
	cancelado := a.lancar(a.a, `{"tipo":"DESPESA","valor":999,"categoria":"Material",`+base+`}`)
	a.ok(200, a.a, "POST", "/contas/"+rec1.ID+"/pagar", `{"dataPagamento":"2026-12-05"}`, nil)
	a.ok(200, a.a, "POST", "/contas/"+cancelado.ID+"/cancelar", "", nil)

	rec = a.ok(200, a.a, "GET", "/centros-de-custo/"+o.ID+"/resumo", "", nil)
	esperado = `{"centroDeCustoId":"` + o.ID + `","nome":"Reforma da Escola Municipal","situacao":"CONCLUIDA",` +
		`"valorContratado":null,"totalReceitas":1000.00,"receitasRecebidas":0.00,"receitasPendentes":1000.00,` +
		`"totalDespesas":350.00,"despesasPagas":300.00,"despesasPendentes":50.00,"resultado":650.00,` +
		`"resultadoRealizado":-300.00,"quantidadeDeContas":3}`
	if corpo(rec) != esperado {
		t.Fatalf("resumo:\n%s\n%s", rec.Body.String(), esperado)
	}

	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "PUT", "/centros-de-custo/"+o.ID+"/orcamento",
		`{"itens":[{"categoria":"Material","valor":1},{"categoria":" material ","valor":2}]}`)
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "PUT", "/centros-de-custo/"+o.ID+"/orcamento", `{"itens":[{"categoria":"","valor":-1}]}`)
	if !temCampo(p, "itens[0].categoria", "categoria é obrigatória") || !temCampo(p, "itens[0].valor", "valor não pode ser negativo") {
		t.Fatalf("validação do orçamento: %+v", p)
	}
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "PUT", "/centros-de-custo/"+o.ID+"/orcamento", `{}`)
	if !temCampo(p, "itens", "itens é obrigatório") {
		t.Fatalf("itens: %+v", p)
	}
	rec = a.ok(200, a.a, "PUT", "/centros-de-custo/"+o.ID+"/orcamento",
		`{"itens":[{"categoria":"material","valor":200},{"categoria":"Elétrica","valor":"80.005"}]}`, nil)
	esperado = `{"centroDeCustoId":"` + o.ID + `","nome":"Reforma da Escola Municipal","linhas":[` +
		`{"categoria":"Elétrica","orcada":true,"orcado":80.01,"pago":0.00,"pendente":0.00,"realizado":0.00,"saldo":80.01,"estourou":false},` +
		`{"categoria":"Material","orcada":true,"orcado":200.00,"pago":300.00,"pendente":0.00,"realizado":300.00,"saldo":-100.00,"estourou":true},` +
		`{"categoria":"Frete","orcada":false,"orcado":0.00,"pago":0.00,"pendente":50.00,"realizado":50.00,"saldo":-50.00,"estourou":true}],` +
		`"totalOrcado":280.01,"totalPago":300.00,"totalPendente":50.00,"totalRealizado":350.00,"saldo":-69.99}`
	if corpo(rec) != esperado {
		t.Fatalf("orçamento:\n%s\n%s", rec.Body.String(), esperado)
	}
	if rec2 := a.ok(200, a.a, "GET", "/centros-de-custo/"+o.ID+"/orcamento", "", nil); corpo(rec2) != esperado {
		t.Fatalf("consultar orçamento: %s", rec2.Body.String())
	}
	// categoria do orçamento está em uso
	var cats []struct {
		ID   string `json:"id"`
		Nome string `json:"nome"`
	}
	a.ok(200, a.a, "GET", "/categorias", "", &cats)
	for _, c := range cats {
		if c.Nome == "Elétrica" {
			a.erro(409, "FINANCEIRO.CATEGORIA_EM_USO", a.a, "DELETE", "/categorias/"+c.ID, "")
		}
	}

	a.erro(409, "FINANCEIRO.CENTRO_DE_CUSTO_EM_USO", a.a, "DELETE", "/centros-de-custo/"+o.ID, "")
	a.ok(204, a.a, "DELETE", "/centros-de-custo/"+escritorio, "", nil)
	a.erro(404, "FINANCEIRO.CENTRO_DE_CUSTO_NAO_ENCONTRADO", a.a, "GET", "/centros-de-custo/"+escritorio, "")
}

func TestContaAvulso(t *testing.T) {
	a := montar(t, nil)
	rec := a.ok(201, a.a, "POST", "/contas", `{"tipo":"despesa","valor":"1234.565","descricao":"  Aluguel ",`+
		`"categoria":"Aluguel","dataVencimento":"2026-12-15"}`, nil)
	id := uuidNoTexto.FindString(rec.Body.String())
	esperado := `{"id":"` + id + `","numero":1,"empresaId":"` + a.empresaA.String() + `","tipo":"DESPESA",` +
		`"valor":1234.57,"descricao":"Aluguel","categoria":"Aluguel","situacao":"PENDENTE",` +
		`"dataVencimento":"2026-12-15","dataPagamento":null,"criadoEm":"2026-12-07T12:00:00Z","recorrente":false,` +
		`"versao":0,"centroDeCustoId":null,"centroDeCustoNome":null,"fornecedorOuClienteId":null,"fornecedorOuClienteNome":null,` +
		`"parcelamentoId":null,"parcela":null,"parcelas":null,"quantidadeDeAnexos":0,"contratoId":null,"contaBancariaId":null,` +
		`"competencia":null,"desconto":0.00,"acrescimo":0.00,"valorLiquido":1234.57,"formaDePagamento":null,"etiquetas":[],` +
		`"cartaoId":null,"faturaDoCartaoId":null,"fatura":null,"rateio":null,"semReguaDeCobranca":false}`
	if corpo(rec) != esperado {
		t.Fatalf("registrar:\n%s\n%s", rec.Body.String(), esperado)
	}
	if rec.Header().Get("Location") != raiz+"/contas/"+id {
		t.Fatalf("Location: %s", rec.Header().Get("Location"))
	}
	segundo := a.lancar(a.a, `{"tipo":"RECEITA","valor":5,"descricao":"x","categoria":"Venda","dataVencimento":"2026-12-01"}`)
	if *segundo.Numero != 2 {
		t.Fatalf("numeração: %+v", segundo)
	}
	if outra := a.lancar(a.b, `{"tipo":"RECEITA","valor":5,"descricao":"x","categoria":"Venda","dataVencimento":"2026-12-01"}`); *outra.Numero != 1 {
		t.Fatalf("a numeração é por empresa: %+v", outra)
	}

	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/contas", `{"valor":0}`)
	for campo, msg := range map[string]string{"tipo": "tipo é obrigatório (RECEITA ou DESPESA)", "valor": "valor deve ser maior que zero",
		"descricao": "descrição é obrigatória", "categoria": "categoria é obrigatória", "dataVencimento": "data de vencimento é obrigatória"} {
		if !temCampo(p, campo, msg) {
			t.Fatalf("falta %s: %+v", campo, p)
		}
	}
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":1,"descricao":"x",`+
		`"categoria":"y","dataVencimento":"2026-13-01"}`)
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/contas", `{"tipo":"TRANSFERENCIA","valor":1,"descricao":"x","categoria":"y","dataVencimento":"2026-12-01"}`)
	a.erro(422, "FINANCEIRO.VALOR_INVALIDO", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":0.001,"descricao":"x","categoria":"y","dataVencimento":"2026-12-01"}`)
	a.erro(404, "FINANCEIRO.CENTRO_DE_CUSTO_NAO_ENCONTRADO", a.a, "POST", "/contas", `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"y","dataVencimento":"2026-12-01","centroDeCustoId":"`+uuid.NewString()+`"}`)

	// editar troca o vencimento (a chave muda) e confere a versão
	var editado lanc
	a.ok(200, a.a, "PUT", "/contas/"+id, `{"tipo":"DESPESA","valor":1500,"descricao":"Aluguel jan","categoria":"aluguel",`+
		`"dataVencimento":"2027-01-15","versao":0}`, &editado)
	if editado.DataVencimento != "2027-01-15" || *editado.Versao != 1 || editado.Valor != 1500 || editado.Categoria != "Aluguel" {
		t.Fatalf("editar: %+v", editado)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/contas/"+id, `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"y","dataVencimento":"2027-01-15","versao":0}`)
	p = a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "PUT", "/contas/"+id, `{"tipo":"DESPESA","descricao":"x","categoria":"y"}`)
	if !temCampo(p, "valor", "não deve ser nulo") || !temCampo(p, "dataVencimento", "não deve ser nulo") {
		t.Fatalf("mensagens padrão: %+v", p)
	}

	// pagar (sem corpo = hoje em São Paulo), pagar de novo, cancelar pago, editar pago
	var pago lanc
	a.ok(200, a.a, "POST", "/contas/"+id+"/pagar", "", &pago)
	if pago.Situacao != "PAGO" || *pago.DataPagamento != "2026-12-07" || *pago.Versao != 2 {
		t.Fatalf("pagar: %+v", pago)
	}
	a.erro(422, "FINANCEIRO.CONTA_JA_PAGA", a.a, "POST", "/contas/"+id+"/pagar", "")
	p = a.erro(422, "FINANCEIRO.CONTA_JA_PAGA", a.a, "POST", "/contas/"+id+"/cancelar", "")
	if p.Detail != "Não é possível cancelar um lançamento pago." {
		t.Fatalf("mensagem: %s", p.Detail)
	}
	a.erro(422, "FINANCEIRO.CONTA_NAO_PENDENTE", a.a, "PUT", "/contas/"+id, `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"y","dataVencimento":"2027-01-15"}`)
	var cancelado lanc
	a.ok(200, a.a, "POST", "/contas/"+segundo.ID+"/cancelar", "", &cancelado)
	a.erro(422, "FINANCEIRO.CONTA_CANCELADA", a.a, "POST", "/contas/"+segundo.ID+"/pagar", "")
	a.ok(200, a.a, "POST", "/contas/"+segundo.ID+"/cancelar", "", nil) // cancelar de novo não muda nada
	a.erro(404, "FINANCEIRO.CONTA_NAO_ENCONTRADA", a.a, "POST", "/contas/"+uuid.NewString()+"/pagar", "")

	// quem só visualiza não edita
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/contas/"+id+"/cancelar", "")
	a.ok(200, a.leitor, "GET", "/contas", "", nil)
}

func TestParcelado(t *testing.T) {
	a := montar(t, nil)
	var parcelas []lanc
	a.ok(201, a.a, "POST", "/contas/parcelado", `{"tipo":"DESPESA","valor":100,"parcelas":3,`+
		`"primeiroVencimento":"2027-01-31","descricao":"Betoneira","categoria":"Equipamento"}`, &parcelas)
	if len(parcelas) != 3 {
		t.Fatalf("parcelas: %+v", parcelas)
	}
	esperado := []struct {
		valor float64
		venc  string
		desc  string
	}{{33.34, "2027-01-31", "Betoneira (1/3)"}, {33.33, "2027-02-28", "Betoneira (2/3)"}, {33.33, "2027-03-31", "Betoneira (3/3)"}}
	for i, e := range esperado {
		p := parcelas[i]
		if p.Valor != e.valor || p.DataVencimento != e.venc || p.Descricao != e.desc || *p.Parcela != i+1 ||
			*p.Parcelas != 3 || *p.Numero != int64(i+1) || p.ParcelamentoID == nil {
			t.Fatalf("parcela %d: %+v", i, p)
		}
	}
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/contas/parcelado", `{"tipo":"DESPESA","valor":100,"parcelas":1,`+
		`"primeiroVencimento":"2027-01-31","descricao":"x","categoria":"y"}`)
	if !temCampo(p, "parcelas", "informe de 2 a 120 parcelas") {
		t.Fatalf("parcelas: %+v", p)
	}
	a.erro(422, "FINANCEIRO.VALOR_INVALIDO", a.a, "POST", "/contas/parcelado", `{"tipo":"DESPESA","valor":0.02,"parcelas":3,`+
		`"primeiroVencimento":"2027-01-31","descricao":"x","categoria":"y"}`)
	var cadaUma []lanc
	a.ok(201, a.a, "POST", "/contas/parcelado", `{"tipo":"RECEITA","valor":10,"valorEhDaParcela":true,"parcelas":2,`+
		`"primeiroVencimento":"2027-01-10","descricao":"x","categoria":"y"}`, &cadaUma)
	if cadaUma[1].Valor != 10 || *cadaUma[1].Numero != 5 {
		t.Fatalf("valor da parcela: %+v", cadaUma)
	}

	// muitas parcelas: blocos de transação
	var muitas []lanc
	a.ok(201, a.a, "POST", "/contas/parcelado", `{"tipo":"DESPESA","valor":1200,"parcelas":120,`+
		`"primeiroVencimento":"2027-01-05","descricao":"Financiamento","categoria":"Financiamento"}`, &muitas)
	if len(muitas) != 120 || *muitas[119].Numero != 125 || muitas[119].DataVencimento != "2036-12-05" {
		t.Fatalf("120 parcelas: %d %+v", len(muitas), muitas[119])
	}

	a.ok(200, a.a, "POST", "/contas/"+parcelas[0].ID+"/pagar", "", nil)
	var canceladas []lanc
	a.ok(200, a.a, "POST", "/contas/parcelamentos/"+*parcelas[0].ParcelamentoID+"/cancelar", "", &canceladas)
	if len(canceladas) != 2 || canceladas[0].Situacao != "CANCELADO" || canceladas[0].Descricao != "Betoneira (2/3)" {
		t.Fatalf("cancelar parcelamento: %+v", canceladas)
	}
	a.erro(404, "FINANCEIRO.PARCELAMENTO_NAO_ENCONTRADO", a.b, "POST", "/contas/parcelamentos/"+*parcelas[0].ParcelamentoID+"/cancelar", "")
}

func TestRecorrenteEListagem(t *testing.T) {
	a := montar(t, nil)
	centroDeCusto := a.criarCentroDeCusto(a.a, "Galpão")
	var regra struct {
		ID                string  `json:"id"`
		Periodicidade     string  `json:"periodicidade"`
		Ativo             bool    `json:"ativo"`
		CentroDeCustoNome *string `json:"centroDeCustoNome"`
		VigenciaFim       *string `json:"vigenciaFim"`
	}
	rec := a.ok(201, a.a, "POST", "/contas-recorrentes", `{"tipo":"DESPESA","valor":2000,"descricao":"Aluguel do galpão",`+
		`"categoria":"Aluguel","periodicidade":"mensal","dataBase":"2026-01-31","vigenciaInicio":"2026-01-01",`+
		`"vigenciaFim":"2027-03-31","centroDeCustoId":"`+centroDeCusto+`"}`, &regra)
	if regra.Periodicidade != "MENSAL" || !regra.Ativo || *regra.CentroDeCustoNome != "Galpão" || *regra.VigenciaFim != "2027-03-31" ||
		rec.Header().Get("Location") != raiz+"/contas-recorrentes/"+regra.ID {
		t.Fatalf("regra: %s", rec.Body.String())
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "POST", "/contas-recorrentes", `{"tipo":"DESPESA","valor":1,"descricao":"x",`+
		`"categoria":"x","periodicidade":"SEMANAL","dataBase":"2026-01-31","vigenciaInicio":"2026-01-01"}`)

	a.lancar(a.a, `{"tipo":"RECEITA","valor":5000,"descricao":"Medição","categoria":"Medição","dataVencimento":"2026-12-20"}`)
	a.lancar(a.a, `{"tipo":"DESPESA","valor":10,"descricao":"Antigo","categoria":"Outros","dataVencimento":"2026-11-02"}`)

	// dezembro: a ocorrência do dia 31 aparece projetada
	var pagina Pagina[lanc]
	a.ok(200, a.a, "GET", "/contas?inicio=2026-12-01&fim=2026-12-31", "", &pagina)
	if pagina.TotalItens != 2 || pagina.Itens[0].ID != regra.ID+"@2026-12-31" || !pagina.Itens[0].Recorrente ||
		pagina.Itens[0].Numero != nil || pagina.Itens[0].Versao != nil || *pagina.Itens[0].CentroDeCustoNome != "Galpão" {
		t.Fatalf("dezembro: %+v", pagina)
	}
	// a vigência é de janeiro, mas a regra foi criada em dezembro: os meses de antes não viram atrasados
	a.ok(200, a.a, "GET", "/contas?fim=2026-11-30", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].Descricao != "Antigo" {
		t.Fatalf("antes da criação: %+v", pagina)
	}
	// até o fim da vigência: dez, jan, fev (28), mar
	a.ok(200, a.a, "GET", "/contas?tipo=DESPESA&centroDeCustoId="+centroDeCusto+"&ordenar=dataVencimento,asc", "", &pagina)
	datas := []string{}
	for _, l := range pagina.Itens {
		datas = append(datas, l.DataVencimento)
	}
	if strings.Join(datas, ",") != "2026-12-31,2027-01-31,2027-02-28,2027-03-31" {
		t.Fatalf("projeções: %v", datas)
	}
	// efetivar a ocorrência: some da projeção, herda o centro de custo
	efetivada := a.lancar(a.a, `{"tipo":"DESPESA","valor":2000,"descricao":"Aluguel do galpão","categoria":"Aluguel",`+
		`"dataVencimento":"2027-01-31","recorrenteId":"`+regra.ID+`"}`)
	if efetivada.CentroDeCustoID == nil || *efetivada.CentroDeCustoID != centroDeCusto || efetivada.Recorrente {
		t.Fatalf("efetivada: %+v", efetivada)
	}
	a.ok(200, a.a, "GET", "/contas?centroDeCustoId="+centroDeCusto+"&ordenar=dataVencimento,asc", "", &pagina)
	if pagina.TotalItens != 4 || pagina.Itens[1].ID != efetivada.ID {
		t.Fatalf("depois de efetivar: %+v", pagina)
	}
	// situação PAGO não traz projeção; paginação e ordenação
	a.ok(200, a.a, "GET", "/contas?situacao=pago", "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatalf("pagos: %+v", pagina)
	}
	a.ok(200, a.a, "GET", "/contas?semCentroDeCusto=true&ordenar=valor,desc&tamanho=1&pagina=1", "", &pagina)
	if pagina.TotalItens != 2 || pagina.TotalPaginas != 2 || pagina.Itens[0].Descricao != "Antigo" {
		t.Fatalf("semCentroDeCusto: %+v", pagina)
	}
	a.ok(200, a.a, "GET", "/contas?categoria=ALUGUEL&inicio=2027-01-01&fim=2027-01-31", "", &pagina)
	if pagina.TotalItens != 1 {
		t.Fatalf("categoria: %+v", pagina)
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/contas?centroDeCustoId="+centroDeCusto+"&semCentroDeCusto=true", "")
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/contas?pagina=10000", "")
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", "/contas?ordenar=criadoEm", "")
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/contas?inicio=ontem", "")

	// fluxo de caixa e por categoria incluem as projeções
	rec = a.ok(200, a.a, "GET", "/contas/fluxo-de-caixa?inicio=2026-12-01&fim=2027-01-31", "", nil)
	if corpo(rec) != `{"totalReceitas":5000.00,"totalDespesas":4000.00,"saldo":1000.00}` {
		t.Fatalf("fluxo: %s", rec.Body.String())
	}
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/contas/fluxo-de-caixa?inicio=2026-12-01", "")
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/contas/fluxo-de-caixa?inicio=2020-01-01&fim=2025-01-01", "")
	rec = a.ok(200, a.a, "GET", "/contas/por-categoria?inicio=2026-11-01&fim=2027-01-31", "", nil)
	esperado := `[{"categoria":"Medição","tipo":"RECEITA","pago":0.00,"pendente":5000.00,"total":5000.00,"quantidade":1},` +
		`{"categoria":"Aluguel","tipo":"DESPESA","pago":0.00,"pendente":4000.00,"total":4000.00,"quantidade":2},` +
		`{"categoria":"Outros","tipo":"DESPESA","pago":0.00,"pendente":10.00,"total":10.00,"quantidade":1}]`
	if corpo(rec) != esperado {
		t.Fatalf("por categoria:\n%s\n%s", rec.Body.String(), esperado)
	}
	a.erro(422, "FINANCEIRO.DADOS_INVALIDOS", a.a, "GET", "/contas/por-categoria?inicio=2027-01-01&fim=2026-01-01", "")

	// cancelar a regra tira as projeções
	a.ok(200, a.a, "POST", "/contas-recorrentes/"+regra.ID+"/cancelar", "", &regra)
	if regra.Ativo {
		t.Fatal("regra continua ativa")
	}
	a.ok(200, a.a, "GET", "/contas?centroDeCustoId="+centroDeCusto, "", &pagina)
	if pagina.TotalItens != 1 {
		t.Fatalf("sem projeções: %+v", pagina)
	}
	a.erro(404, "FINANCEIRO.RECORRENTE_NAO_ENCONTRADO", a.b, "POST", "/contas-recorrentes/"+regra.ID+"/cancelar", "")
	a.erro(404, "FINANCEIRO.RECORRENTE_NAO_ENCONTRADO", a.b, "POST", "/contas", `{"tipo":"DESPESA","valor":1,"descricao":"x",`+
		`"categoria":"x","dataVencimento":"2027-01-31","recorrenteId":"`+regra.ID+`"}`)
}

func TestExportar(t *testing.T) {
	a := montar(t, nil)
	centroDeCusto := a.criarCentroDeCusto(a.a, `Casa \"Azul\"`)
	l := a.lancar(a.a, `{"tipo":"DESPESA","valor":1234.5,"descricao":"=SOMA(A1)","categoria":"Material",`+
		`"dataVencimento":"2026-12-10","centroDeCustoId":"`+centroDeCusto+`"}`)
	a.ok(200, a.a, "POST", "/contas/"+l.ID+"/pagar", `{"dataPagamento":"2026-12-09"}`, nil)
	a.lancar(a.a, `{"tipo":"RECEITA","valor":10,"descricao":"Venda","categoria":"Venda","dataVencimento":"2026-12-01"}`)
	rec := a.ok(200, a.a, "GET", "/contas/exportar", "", nil)
	esperado := bom + "Número;Tipo;Situação;Vencimento;Pagamento;Descrição;Categoria;Fornecedor ou cliente;Centro de custo;" +
		"Parcela;Valor;Comprovantes;Competência;Desconto;Acréscimo;Valor líquido;Forma de pagamento;Etiquetas\r\n" +
		"2;Receita;Pendente;01/12/2026;;\"Venda\";\"Venda\";;;;10,00;0;12/2026;0,00;0,00;10,00;;\r\n" +
		"1;Despesa;Pago;10/12/2026;09/12/2026;\"'=SOMA(A1)\";\"Material\";;\"Casa \"\"Azul\"\"\";;1234,50;0;12/2026;0,00;0,00;1234,50;;\r\n"
	if rec.Body.String() != esperado {
		t.Fatalf("csv:\n%q\n%q", rec.Body.String(), esperado)
	}
	if rec.Header().Get("Content-Type") != "text/csv;charset=UTF-8" ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="contas-2026-12-07.csv"` {
		t.Fatalf("cabeçalhos: %v", rec.Header())
	}
}

func TestAvisos(t *testing.T) {
	a := montar(t, nil)
	if rec := a.ok(200, a.leitor, "GET", "/avisos/meu", "", nil); corpo(rec) != `{"receberPorEmail":false,"diasDeAntecedencia":3}` {
		t.Fatalf("padrão: %s", rec.Body.String())
	}
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "PUT", "/avisos/meu", `{"diasDeAntecedencia":31}`)
	if !temCampo(p, "receberPorEmail", "receberPorEmail é obrigatório") || !temCampo(p, "diasDeAntecedencia", "antecedência de 0 a 30 dias") {
		t.Fatalf("validação: %+v", p)
	}
	// quem só visualiza também liga o próprio aviso
	a.ok(200, a.leitor, "PUT", "/avisos/meu", `{"receberPorEmail":false,"diasDeAntecedencia":5}`, nil)
	if rec := a.ok(200, a.a, "PUT", "/avisos/meu", `{"receberPorEmail":true}`, nil); corpo(rec) != `{"receberPorEmail":true,"diasDeAntecedencia":3}` {
		t.Fatalf("definir: %s", rec.Body.String())
	}

	a.lancar(a.a, `{"tipo":"DESPESA","valor":100,"descricao":"Atrasada <b>","categoria":"x","dataVencimento":"2026-12-01"}`)
	a.lancar(a.a, `{"tipo":"RECEITA","valor":50,"descricao":"Hoje","categoria":"y","dataVencimento":"2026-12-07"}`)
	a.lancar(a.a, `{"tipo":"DESPESA","valor":70,"descricao":"Longe","categoria":"x","dataVencimento":"2026-12-20"}`)
	ctx := context.Background()

	// sem usuário conhecido: não manda, mas marca o dia
	if n, err := a.m.EnviarAvisos(ctx); err != nil || n != 0 {
		t.Fatalf("sem usuário: %d %v", n, err)
	}
	a.relogio.Avancar(24 * time.Hour)
	a.usuarios[a.usuarioA.String()] = Destinatario{Email: "dono@empresa.com", Ativo: true, EmpresaID: a.empresaA.String(),
		Acessos: []string{AcessoVisualizar}}
	if n, err := a.m.EnviarAvisos(ctx); err != nil || n != 1 {
		t.Fatalf("enviar: %d %v", n, err)
	}
	e := a.correio.enviados[0]
	if e.para != "dono@empresa.com" || e.assunto != "Contas: 2 a vencer ou atrasadas (2 atrasadas)" ||
		!strings.Contains(e.html, "Atrasada &lt;b&gt;") || strings.Contains(e.html, "Longe") ||
		!strings.Contains(e.html, "A pagar: <b>R$ 100,00</b> · A receber: <b>R$ 50,00</b>") ||
		!strings.Contains(e.html, `href="https://app.modul.com.br/financeiro/contas"`) {
		t.Fatalf("e-mail: %+v", e)
	}
	// uma vez por dia
	if n, _ := a.m.EnviarAvisos(ctx); n != 0 {
		t.Fatal("mandou duas vezes no mesmo dia")
	}
}

func TestRenomearSegueParaOsContas(t *testing.T) {
	a := montar(t, nil)
	centroDeCusto := a.criarCentroDeCusto(a.a, "Obra A")
	l := a.lancar(a.a, `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"Materiais","dataVencimento":"2026-12-10","centroDeCustoId":"`+centroDeCusto+`"}`)
	a.ok(200, a.a, "PUT", "/centros-de-custo/"+centroDeCusto+"/orcamento", `{"itens":[{"categoria":"materiais","valor":5}]}`, nil)
	var cats []comID
	a.ok(200, a.a, "GET", "/categorias", "", &cats)
	a.ok(200, a.a, "PUT", "/categorias/"+cats[0].ID, `{"nome":"Material"}`, nil)
	a.ok(200, a.a, "PUT", "/centros-de-custo/"+centroDeCusto, `{"nome":"Obra B"}`, nil)
	a.processarFila()
	var pagina Pagina[lanc]
	a.ok(200, a.a, "GET", "/contas", "", &pagina)
	if pagina.Itens[0].ID != l.ID || pagina.Itens[0].Categoria != "Material" || *pagina.Itens[0].CentroDeCustoNome != "Obra B" {
		t.Fatalf("cópias: %+v", pagina.Itens[0])
	}
	rec := a.ok(200, a.a, "GET", "/centros-de-custo/"+centroDeCusto+"/orcamento", "", nil)
	if !strings.Contains(rec.Body.String(), `"categoria":"Material","orcada":true`) {
		t.Fatalf("orçamento: %s", rec.Body.String())
	}
}

func TestConferenciaDosResumos(t *testing.T) {
	a := montar(t, nil)
	centroDeCusto := a.criarCentroDeCusto(a.a, "Obra")
	a.lancar(a.a, `{"tipo":"DESPESA","valor":10,"descricao":"x","categoria":"c","dataVencimento":"2026-12-10","centroDeCustoId":"`+centroDeCusto+`"}`)
	ctx := context.Background()
	if n, err := a.m.ConferirResumos(ctx); err != nil || n != 0 {
		t.Fatalf("sem divergência: %d %v", n, err)
	}
	// estraga o resumo do centro de custo
	e := tenant.DaRotina(a.empresaA)
	_, err := a.m.c.Atualizar(ctx, updateDeTeste(a.m, e, skResumoDoCentroDeCusto(centroDeCusto)))
	if err != nil {
		t.Fatal(err)
	}
	if n, err := a.m.ConferirResumos(ctx); err != nil || n != 1 {
		t.Fatalf("corrigir: %d %v", n, err)
	}
	rec := a.ok(200, a.a, "GET", "/centros-de-custo/"+centroDeCusto+"/resumo", "", nil)
	if !strings.Contains(rec.Body.String(), `"despesasPendentes":10.00`) {
		t.Fatalf("resumo: %s", rec.Body.String())
	}
}

func TestLicencaEAcesso(t *testing.T) {
	a := montar(t, nil)
	a.licenca.ok = false
	p := a.erro(403, "COMUM.MODULO_NAO_LICENCIADO", a.a, "GET", "/categorias", "")
	if p.Detail != "Empresa sem licença ativa para o módulo FINANCEIRO." {
		t.Fatalf("mensagem: %s", p.Detail)
	}
	a.licenca.ok = true
	semAcesso := a.token(uuid.New(), a.empresaA, nil)
	a.erro(403, "COMUM.ACESSO_NEGADO", semAcesso, "GET", "/categorias", "")
	operador := a.token(uuid.New(), uuid.Nil, []string{AcessoVisualizar})
	a.erro(403, "COMUM.OPERADOR_SEM_EMPRESA", operador, "GET", "/categorias", "")
}

// TestIsolamento: a empresa B pede, por id, cada coisa da empresa A e recebe 404, como se não existisse.
func TestIsolamento(t *testing.T) {
	a := montar(t, nil)
	var cat, cp comID
	a.ok(201, a.a, "POST", "/categorias", `{"nome":"Material"}`, &cat)
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Fornecedor","tipo":"FORNECEDOR"}`, &cp)
	centroDeCusto := a.criarCentroDeCusto(a.a, "Obra")
	l := a.lancar(a.a, `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"Material","dataVencimento":"2026-12-10"}`)
	var parcelas []lanc
	a.ok(201, a.a, "POST", "/contas/parcelado", `{"tipo":"DESPESA","valor":10,"parcelas":2,`+
		`"primeiroVencimento":"2027-01-31","descricao":"x","categoria":"y"}`, &parcelas)
	var regra comID
	a.ok(201, a.a, "POST", "/contas-recorrentes", `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"x",`+
		`"periodicidade":"ANUAL","dataBase":"2026-01-31","vigenciaInicio":"2026-01-01"}`, &regra)
	edicao := `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"x","dataVencimento":"2026-12-10"}`
	casos := []struct{ metodo, caminho, corpo, codigo string }{
		{"PUT", "/categorias/" + cat.ID, `{"nome":"Outra"}`, "CATEGORIA_NAO_ENCONTRADA"},
		{"DELETE", "/categorias/" + cat.ID, "", "CATEGORIA_NAO_ENCONTRADA"},
		{"GET", "/fornecedores-e-clientes/" + cp.ID, "", "FORNECEDOR_OU_CLIENTE_NAO_ENCONTRADO"},
		{"PUT", "/fornecedores-e-clientes/" + cp.ID, `{"nome":"X","tipo":"CLIENTE"}`, "FORNECEDOR_OU_CLIENTE_NAO_ENCONTRADO"},
		{"DELETE", "/fornecedores-e-clientes/" + cp.ID, "", "FORNECEDOR_OU_CLIENTE_NAO_ENCONTRADO"},
		{"GET", "/centros-de-custo/" + centroDeCusto, "", "CENTRO_DE_CUSTO_NAO_ENCONTRADO"},
		{"PUT", "/centros-de-custo/" + centroDeCusto, `{"nome":"X"}`, "CENTRO_DE_CUSTO_NAO_ENCONTRADO"},
		{"DELETE", "/centros-de-custo/" + centroDeCusto, "", "CENTRO_DE_CUSTO_NAO_ENCONTRADO"},
		{"GET", "/centros-de-custo/" + centroDeCusto + "/resumo", "", "CENTRO_DE_CUSTO_NAO_ENCONTRADO"},
		{"GET", "/centros-de-custo/" + centroDeCusto + "/orcamento", "", "CENTRO_DE_CUSTO_NAO_ENCONTRADO"},
		{"PUT", "/centros-de-custo/" + centroDeCusto + "/orcamento", `{"itens":[]}`, "CENTRO_DE_CUSTO_NAO_ENCONTRADO"},
		{"PUT", "/contas/" + l.ID, edicao, "CONTA_NAO_ENCONTRADA"},
		{"POST", "/contas/" + l.ID + "/pagar", "", "CONTA_NAO_ENCONTRADA"},
		{"POST", "/contas/" + l.ID + "/cancelar", "", "CONTA_NAO_ENCONTRADA"},
		{"POST", "/contas/" + l.ID + "/estornar", "", "CONTA_NAO_ENCONTRADA"},
		{"POST", "/contas/parcelamentos/" + *parcelas[0].ParcelamentoID + "/cancelar", "", "PARCELAMENTO_NAO_ENCONTRADO"},
		{"POST", "/contas-recorrentes/" + regra.ID + "/cancelar", "", "RECORRENTE_NAO_ENCONTRADO"},
		{"POST", "/contas-recorrentes/" + regra.ID + "/dispensar", `{"data":"2027-01-31"}`, "RECORRENTE_NAO_ENCONTRADO"},
		{"GET", "/contas/" + l.ID + "/comprovantes", "", "CONTA_NAO_ENCONTRADA"},
		{"GET", "/contas/" + l.ID + "/comprovantes/" + uuid.NewString(), "", "ANEXO_NAO_ENCONTRADO"},
		{"DELETE", "/contas/" + l.ID + "/comprovantes/" + uuid.NewString(), "", "ANEXO_NAO_ENCONTRADO"},
		{"POST", "/contas", `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"x","dataVencimento":"2026-12-10","centroDeCustoId":"` + centroDeCusto + `"}`, "CENTRO_DE_CUSTO_NAO_ENCONTRADO"},
		{"POST", "/contas", `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"x","dataVencimento":"2026-12-10","fornecedorOuClienteId":"` + cp.ID + `"}`, "FORNECEDOR_OU_CLIENTE_NAO_ENCONTRADO"},
	}
	for _, c := range casos {
		a.erro(404, "FINANCEIRO."+c.codigo, a.b, c.metodo, c.caminho, c.corpo)
	}
	// e as listagens da B não mostram nada da A
	var pagina Pagina[lanc]
	a.ok(200, a.b, "GET", "/contas?centroDeCustoId="+centroDeCusto, "", &pagina)
	if pagina.TotalItens != 0 {
		t.Fatalf("listagem da B: %+v", pagina)
	}
	if rec := a.ok(200, a.b, "GET", "/contas/exportar", "", nil); strings.Count(rec.Body.String(), "\r\n") != 1 {
		t.Fatalf("exportação da B: %q", rec.Body.String())
	}
}

// corpo é a resposta sem a quebra de linha que o encoder põe no fim.
func corpo(rec *httptest.ResponseRecorder) string { return strings.TrimSuffix(rec.Body.String(), "\n") }
