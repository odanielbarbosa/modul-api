package estoque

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
)

type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

type licencas struct {
	mu  sync.Mutex
	sem map[string]bool
}

func (l *licencas) Vigente(_ context.Context, e tenant.EmpresaID, modulo string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.sem[e.String()] && !l.sem[e.String()+"#"+modulo], nil
}

type ambiente struct {
	t        *testing.T
	h        http.Handler
	m        *Modulo
	relogio  *relogio.Fixo
	licencas *licencas
	emissor  *auth.Emissor
	a, b     string
	leitor   string
	empresaA uuid.UUID
	fin      *financeiroFalso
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
	a := &ambiente{t: t, relogio: r, emissor: emissor, empresaA: uuid.New(), licencas: &licencas{sem: map[string]bool{}}}
	a.fin = &financeiroFalso{contas: map[string][]string{}, centros: map[string]bool{}}
	a.m = Novo(Deps{Dynamo: c, Relogio: r, Licencas: a.licencas, Financeiro: a.fin, Usuarios: usuariosFalsos{}})
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, a.m)
	todos := []string{AcessoVisualizar, AcessoEditar}
	a.a = a.token(uuid.New(), a.empresaA, todos)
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
	if metodo != http.MethodGet && metodo != http.MethodDelete {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

// ok confere o status e devolve o corpo (e o lê em destino, se houver).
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
		a.t.Fatalf("%s %s %s: esperava %d %s, veio %d %s", metodo, caminho, corpo, status, codigo, rec.Code, rec.Body.String())
	}
	return p
}

type comID struct {
	ID     string `json:"id"`
	Versao int64  `json:"versao"`
}

func (a *ambiente) material(token, corpo string) string {
	a.t.Helper()
	var c comID
	a.ok(201, token, "POST", "/materiais", corpo, &c)
	return c.ID
}

func (a *ambiente) local(token, nome string) string {
	a.t.Helper()
	var c comID
	a.ok(201, token, "POST", "/locais", `{"nome":"`+nome+`"}`, &c)
	return c.ID
}

func (a *ambiente) movimento(tipo, corpo string) string {
	a.t.Helper()
	var c comID
	a.ok(201, a.a, "POST", "/movimentos/"+tipo, corpo, &c)
	return c.ID
}

type pagina struct {
	Itens      []map[string]any `json:"itens"`
	TotalItens int              `json:"totalItens"`
}

func (a *ambiente) total(caminho string) int {
	a.t.Helper()
	var p pagina
	a.ok(200, a.a, "GET", caminho, "", &p)
	return p.TotalItens
}

func TestMaterialELocalComOJSONDoJava(t *testing.T) {
	a := montar(t)
	rec := a.chamar(a.a, "POST", "/materiais",
		`{"nome":"  Cimento CP II 50 kg ","codigo":"CIM-50","unidade":"saco","estoqueMinimo":10,"observacao":" "}`)
	var c comID
	_ = json.Unmarshal(rec.Body.Bytes(), &c)
	want := `{"id":"` + c.ID + `","nome":"Cimento CP II 50 kg","codigo":"CIM-50","unidade":"SACO",` +
		`"estoqueMinimo":10.000,"ativo":true,"observacao":null,"saldoTotal":0.000,"abaixoDoMinimo":true,` +
		`"criadoEm":"2026-12-07T12:00:00Z","versao":0,"custoMedio":null,"ultimoCusto":null,"valorEmEstoque":null}`
	if rec.Code != 201 || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("criar material: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Location") != "/estoque/materiais/"+c.ID {
		t.Fatalf("Location: %s", rec.Header().Get("Location"))
	}
	if got := a.ok(200, a.a, "GET", "/materiais/"+c.ID, "", nil); got != want {
		t.Fatalf("buscar: %s", got)
	}

	rec = a.chamar(a.a, "POST", "/locais", `{"nome":"Depósito","descricao":"Rua A, 10"}`)
	var l comID
	_ = json.Unmarshal(rec.Body.Bytes(), &l)
	wantLocal := `{"id":"` + l.ID + `","nome":"Depósito","descricao":"Rua A, 10","ativo":true,` +
		`"criadoEm":"2026-12-07T12:00:00Z","versao":0,"centroDeCustoId":null,"centroDeCustoNome":null}`
	if rec.Code != 201 || strings.TrimSpace(rec.Body.String()) != wantLocal {
		t.Fatalf("criar local: %d %s", rec.Code, rec.Body.String())
	}

	// Edição: substitui tudo, ativo ausente mantém, versão sobe; versão velha → 409.
	got := a.ok(200, a.a, "PUT", "/materiais/"+c.ID,
		`{"nome":"Cimento","unidade":"SACO","estoqueMinimo":null,"versao":0}`, nil)
	want = `{"id":"` + c.ID + `","nome":"Cimento","codigo":null,"unidade":"SACO","estoqueMinimo":null,"ativo":true,` +
		`"observacao":null,"saldoTotal":0.000,"abaixoDoMinimo":false,"criadoEm":"2026-12-07T12:00:00Z","versao":1,` +
		`"custoMedio":null,"ultimoCusto":null,"valorEmEstoque":null}`
	if got != want {
		t.Fatalf("editar: %s", got)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "PUT", "/materiais/"+c.ID, `{"nome":"X","unidade":"SACO","versao":0}`)
	a.ok(200, a.a, "PUT", "/locais/"+l.ID, `{"nome":"Depósito central","ativo":false}`, nil)
	var local struct {
		Ativo     bool    `json:"ativo"`
		Descricao *string `json:"descricao"`
		Versao    int64   `json:"versao"`
	}
	a.ok(200, a.a, "GET", "/locais/"+l.ID, "", &local)
	if local.Ativo || local.Descricao != nil || local.Versao != 1 {
		t.Fatalf("local editado: %+v", local)
	}
}

func TestValidacoesDosCadastros(t *testing.T) {
	a := montar(t)
	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/materiais", `{"nome":" ","unidade":"SACO"}`)
	if len(p.Campos) != 1 || p.Campos[0].Campo != "nome" || p.Campos[0].Mensagem != "nome é obrigatório" {
		t.Fatalf("campos: %+v", p.Campos)
	}
	p = a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/materiais", `{"nome":"Areia","unidade":"balde"}`)
	if p.Detail != "Unidade inválido: balde. Use UNIDADE, PECA, CAIXA, PACOTE, SACO, ROLO, BARRA, LATA, GALAO, PAR, "+
		"CONJUNTO, METRO, METRO_QUADRADO, METRO_CUBICO, QUILO, TONELADA, LITRO." {
		t.Fatalf("unidade: %s", p.Detail)
	}
	p = a.erro(422, "ESTOQUE.QUANTIDADE_INVALIDA", a.a, "POST", "/materiais", `{"nome":"Areia","unidade":"METRO_CUBICO","estoqueMinimo":-1}`)
	if p.Detail != "Estoque mínimo não pode ser negativa." {
		t.Fatalf("mínimo: %s", p.Detail)
	}
	a.erro(422, "ESTOQUE.QUANTIDADE_INVALIDA", a.a, "POST", "/materiais", `{"nome":"Areia","unidade":"QUILO","estoqueMinimo":1.0001}`)
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "POST", "/materiais", `{"nome":"Areia","unidade":"QUILO","estoqueMinimo":"x"}`)

	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	p = a.erro(409, "ESTOQUE.MATERIAL_JA_EXISTE", a.a, "POST", "/materiais", `{"nome":" CIMENTO ","unidade":"SACO"}`)
	if p.Detail != `Já existe um material chamado "CIMENTO".` {
		t.Fatalf("duplicado: %s", p.Detail)
	}
	areia := a.material(a.a, `{"nome":"Areia","unidade":"METRO_CUBICO"}`)
	a.erro(409, "ESTOQUE.MATERIAL_JA_EXISTE", a.a, "PUT", "/materiais/"+areia, `{"nome":"cimento","unidade":"SACO"}`)
	// Trocar só as maiúsculas do próprio nome pode; o nome antigo fica livre depois de renomear.
	a.ok(200, a.a, "PUT", "/materiais/"+cimento, `{"nome":"CIMENTO","unidade":"SACO"}`, nil)
	a.ok(200, a.a, "PUT", "/materiais/"+areia, `{"nome":"Areia fina","unidade":"METRO_CUBICO"}`, nil)
	a.material(a.a, `{"nome":"areia","unidade":"METRO_CUBICO"}`)

	deposito := a.local(a.a, "Depósito")
	a.erro(409, "ESTOQUE.LOCAL_JA_EXISTE", a.a, "POST", "/locais", `{"nome":"depósito"}`)
	a.erro(404, "ESTOQUE.MATERIAL_NAO_ENCONTRADO", a.a, "GET", "/materiais/"+uuid.NewString(), "")
	a.erro(404, "ESTOQUE.LOCAL_NAO_ENCONTRADO", a.a, "PUT", "/locais/"+uuid.NewString(), `{"nome":"X"}`)
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/locais/123", "")

	// Sem movimentos, exclui de verdade (e o nome fica livre).
	a.ok(204, a.a, "DELETE", "/locais/"+deposito, "", nil)
	a.erro(404, "ESTOQUE.LOCAL_NAO_ENCONTRADO", a.a, "DELETE", "/locais/"+deposito, "")
	a.local(a.a, "Depósito")
	a.ok(204, a.a, "DELETE", "/materiais/"+cimento, "", nil)
	a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
}

func TestListasDeCadastros(t *testing.T) {
	a := montar(t)
	tubo := a.material(a.a, `{"nome":"tubo PVC","codigo":"T-1","unidade":"BARRA","estoqueMinimo":5}`)
	a.material(a.a, `{"nome":"Areia","unidade":"METRO_CUBICO"}`)
	luva := a.material(a.a, `{"nome":"Luva","codigo":"L_1","unidade":"PAR"}`)
	a.ok(200, a.a, "PUT", "/materiais/"+luva, `{"nome":"Luva","codigo":"L_1","unidade":"PAR","ativo":false}`, nil)
	a.local(a.a, "Obra")
	a.local(a.a, "almoxarifado")

	nomes := func(caminho string) string {
		var p pagina
		a.ok(200, a.a, "GET", caminho, "", &p)
		var n []string
		for _, i := range p.Itens {
			n = append(n, i["nome"].(string))
		}
		return strings.Join(n, ",")
	}
	if got := nomes("/materiais"); got != "Areia,Luva,tubo PVC" {
		t.Fatalf("ordem padrão: %s", got)
	}
	if got := nomes("/materiais?ordenar=codigo,desc"); got != "tubo PVC,Luva,Areia" {
		t.Fatalf("código desc (nulo por último): %s", got)
	}
	if got := nomes("/materiais?busca=_1"); got != "Luva" {
		t.Fatalf("busca no código: %s", got)
	}
	if got := nomes("/materiais?ativo=true&abaixoDoMinimo=true"); got != "tubo PVC" {
		t.Fatalf("abaixo do mínimo: %s", got)
	}
	if got := nomes("/materiais?ativo=false"); got != "Luva" {
		t.Fatalf("inativos: %s", got)
	}
	if got := nomes("/locais?ordenar=nome,desc"); got != "Obra,almoxarifado" {
		t.Fatalf("locais: %s", got)
	}
	if got := nomes("/locais?busca=OBR"); got != "Obra" {
		t.Fatalf("busca local: %s", got)
	}
	var p struct {
		Pagina, Tamanho, TotalItens, TotalPaginas int
		Itens                                     []any
	}
	a.ok(200, a.a, "GET", "/materiais?pagina=1&tamanho=2", "", &p)
	if p.Pagina != 1 || p.Tamanho != 2 || p.TotalItens != 3 || p.TotalPaginas != 2 || len(p.Itens) != 1 {
		t.Fatalf("página: %+v", p)
	}
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", "/materiais?ordenar=unidade", "")
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/materiais?ativo=talvez", "")
	_ = tubo
}

// O fluxo do MovimentoControllerTest do Java.
func TestMovimentosESaldos(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","codigo":"CIM","unidade":"SACO","estoqueMinimo":10}`)
	deposito := a.local(a.a, "Depósito")
	obra := a.local(a.a, "Obra Centro")

	rec := a.chamar(a.a, "POST", "/movimentos/entrada", `{"materialId":"`+cimento+`","localId":"`+deposito+
		`","quantidade":20,"custoUnitario":38.9,"observacao":" NF 123 "}`)
	var c comID
	_ = json.Unmarshal(rec.Body.Bytes(), &c)
	want := `{"id":"` + c.ID + `","tipo":"ENTRADA","materialId":"` + cimento + `","materialNome":"Cimento",` +
		`"unidade":"SACO","localOrigemId":null,"localOrigemNome":null,"localDestinoId":"` + deposito + `",` +
		`"localDestinoNome":"Depósito","quantidade":20.000,"custoUnitario":38.90,"saldoContado":null,` +
		`"data":"2026-12-07","observacao":"NF 123","cancelado":false,"canceladoEm":null,` +
		`"criadoEm":"2026-12-07T12:00:00Z","entradaId":null,"numeroNota":null,"fornecedorNome":null,"requisicaoId":null,"centroDeCustoId":null,"centroDeCustoNome":null,"valor":null,"inventarioId":null}`
	if rec.Code != 201 || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("entrada: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Location") != "/estoque/movimentos/"+c.ID {
		t.Fatalf("Location: %s", rec.Header().Get("Location"))
	}
	entrada := c.ID

	p := a.erro(422, "ESTOQUE.SALDO_INSUFICIENTE", a.a, "POST", "/movimentos/saida",
		`{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":25}`)
	if p.Detail != "Saldo insuficiente de Cimento em Depósito: há 20 e o movimento tira 25." {
		t.Fatalf("saldo insuficiente: %s", p.Detail)
	}
	a.erro(422, "ESTOQUE.SALDO_INSUFICIENTE", a.a, "POST", "/movimentos/saida",
		`{"materialId":"`+cimento+`","localId":"`+obra+`","quantidade":1}`)

	a.relogio.Avancar(time.Minute)
	transferencia := a.movimento("transferencia", `{"materialId":"`+cimento+`","localOrigemId":"`+deposito+
		`","localDestinoId":"`+obra+`","quantidade":12.5,"data":"2026-12-06"}`)
	a.relogio.Avancar(time.Minute)
	a.movimento("saida", `{"materialId":"`+cimento+`","localId":"`+obra+`","quantidade":"0.5"}`)

	// Depósito tem 7,5; contou 6,5: faltou 1 (sai pela origem).
	a.relogio.Avancar(time.Minute)
	var ajuste map[string]any
	a.ok(201, a.a, "POST", "/movimentos/ajuste", `{"materialId":"`+cimento+`","localId":"`+deposito+
		`","saldoContado":6.5}`, &ajuste)
	if ajuste["tipo"] != "AJUSTE" || ajuste["quantidade"] != 1.0 || ajuste["localOrigemNome"] != "Depósito" ||
		ajuste["saldoContado"] != 6.5 || ajuste["localDestinoId"] != nil {
		t.Fatalf("ajuste: %v", ajuste)
	}
	a.erro(422, "ESTOQUE.AJUSTE_SEM_DIFERENCA", a.a, "POST", "/movimentos/ajuste",
		`{"materialId":"`+cimento+`","localId":"`+deposito+`","saldoContado":6.5}`)
	// Num local sem saldo, contar 3 é uma sobra (entra pelo destino).
	galpao := a.local(a.a, "Galpão")
	a.relogio.Avancar(time.Minute)
	sobra := a.movimento("ajuste", `{"materialId":"`+cimento+`","localId":"`+galpao+`","saldoContado":3}`)

	var material map[string]any
	a.ok(200, a.a, "GET", "/materiais/"+cimento, "", &material)
	if material["saldoTotal"] != 21.5 || material["abaixoDoMinimo"] != false { // 6,5 + 12 + 3
		t.Fatalf("material: %v", material)
	}
	if got := a.ok(200, a.a, "GET", "/saldos?materialId="+cimento+"&localId="+obra, "", nil); !strings.Contains(got,
		`{"materialId":"`+cimento+`","materialNome":"Cimento","materialCodigo":"CIM","unidade":"SACO","localId":"`+obra+
			`","localNome":"Obra Centro","quantidade":12.000,"custoMedio":38.90,"valorEmEstoque":466.80}`) {
		t.Fatalf("saldo da obra: %s", got)
	}

	// Cancelar desfaz no saldo; cancelar de novo = 409; o que entrou e já saiu não se cancela.
	var cancelado map[string]any
	a.ok(200, a.a, "POST", "/movimentos/"+sobra+"/cancelar", "", &cancelado)
	if cancelado["cancelado"] != true || cancelado["canceladoEm"] != "2026-12-07T12:04:00Z" {
		t.Fatalf("cancelado: %v", cancelado)
	}
	a.erro(409, "ESTOQUE.MOVIMENTO_JA_CANCELADO", a.a, "POST", "/movimentos/"+sobra+"/cancelar", "")
	p = a.erro(422, "ESTOQUE.SALDO_INSUFICIENTE", a.a, "POST", "/movimentos/"+entrada+"/cancelar", "")
	if p.Detail != "Saldo insuficiente de Cimento em Depósito: há 6.5 e o movimento tira 20." {
		t.Fatalf("cancelar entrada: %s", p.Detail)
	}
	a.erro(404, "ESTOQUE.MOVIMENTO_NAO_ENCONTRADO", a.a, "POST", "/movimentos/"+uuid.NewString()+"/cancelar", "")

	// Listas e filtros.
	var lista pagina
	a.ok(200, a.a, "GET", "/movimentos", "", &lista)
	var ordem []string
	for _, i := range lista.Itens {
		ordem = append(ordem, i["tipo"].(string))
	}
	// Data desc e, no mesmo dia, o mais novo primeiro; a transferência é de ontem.
	if strings.Join(ordem, ",") != "AJUSTE,AJUSTE,SAIDA,ENTRADA,TRANSFERENCIA" || lista.Itens[4]["id"] != transferencia {
		t.Fatalf("ordem: %v", ordem)
	}
	if n := a.total("/movimentos?localId=" + obra); n != 2 {
		t.Fatalf("por local: %d", n)
	}
	if n := a.total("/movimentos?tipo=ajuste&materialId=" + cimento); n != 2 {
		t.Fatalf("por tipo: %d", n)
	}
	if n := a.total("/movimentos?inicio=2026-12-06&fim=2026-12-06"); n != 1 {
		t.Fatalf("por período: %d", n)
	}
	p = a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "GET", "/movimentos?tipo=OUTRO", "")
	if p.Detail != "Tipo inválido: OUTRO. Use ENTRADA, SAIDA, TRANSFERENCIA, AJUSTE." {
		t.Fatalf("tipo: %s", p.Detail)
	}
	a.erro(422, "ESTOQUE.PERIODO_INVALIDO", a.a, "GET", "/movimentos?inicio=2026-12-07&fim=2026-12-01", "")
	a.erro(422, "COMUM.DATA_FORA_DO_INTERVALO", a.a, "GET", "/movimentos?inicio=1800-01-01", "")
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "GET", "/movimentos?materialId=x", "")

	var saldos pagina
	a.ok(200, a.a, "GET", "/saldos?comSaldo=true&busca=cim", "", &saldos)
	if saldos.TotalItens != 2 || saldos.Itens[0]["localNome"] != "Depósito" || saldos.Itens[1]["localNome"] != "Obra Centro" {
		t.Fatalf("saldos com saldo: %+v", saldos)
	}
	if n := a.total("/saldos"); n != 3 { // o galpão voltou a zero
		t.Fatalf("saldos: %d", n)
	}

	// Com movimentos, não se exclui: desative.
	a.erro(409, "ESTOQUE.MATERIAL_EM_USO", a.a, "DELETE", "/materiais/"+cimento, "")
	a.erro(409, "ESTOQUE.LOCAL_EM_USO", a.a, "DELETE", "/locais/"+obra, "")
	// Renomear vale na hora nas listas (o nome vem do cadastro).
	a.ok(200, a.a, "PUT", "/locais/"+obra, `{"nome":"Obra Norte"}`, nil)
	a.ok(200, a.a, "GET", "/movimentos?localId="+obra+"&tipo=SAIDA", "", &lista)
	if lista.Itens[0]["localOrigemNome"] != "Obra Norte" {
		t.Fatalf("nome novo: %v", lista.Itens[0])
	}
}

func TestRegrasDoMovimento(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	deposito := a.local(a.a, "Depósito")
	galpao := a.local(a.a, "Galpão")
	entrada := func(extra string) string {
		return `{"materialId":"` + cimento + `","localId":"` + deposito + `"` + extra + `}`
	}

	p := a.erro(400, "COMUM.DADOS_INVALIDOS", a.a, "POST", "/movimentos/entrada", entrada(``))
	if len(p.Campos) != 1 || p.Campos[0].Campo != "quantidade" || p.Campos[0].Mensagem != "quantidade é obrigatória" {
		t.Fatalf("sem quantidade: %+v", p.Campos)
	}
	a.erro(400, "COMUM.REQUISICAO_INVALIDA", a.a, "POST", "/movimentos/entrada",
		`{"materialId":"x","localId":"`+deposito+`","quantidade":1}`)
	p = a.erro(422, "ESTOQUE.QUANTIDADE_INVALIDA", a.a, "POST", "/movimentos/entrada", entrada(`,"quantidade":0`))
	if p.Detail != "Quantidade deve ser maior que zero." {
		t.Fatalf("zero: %s", p.Detail)
	}
	p = a.erro(422, "ESTOQUE.QUANTIDADE_INVALIDA", a.a, "POST", "/movimentos/entrada", entrada(`,"quantidade":1.2345`))
	if p.Detail != "Quantidade admite no máximo 3 casas decimais." {
		t.Fatalf("casas: %s", p.Detail)
	}
	a.erro(422, "COMUM.DINHEIRO_INVALIDO", a.a, "POST", "/movimentos/entrada", entrada(`,"quantidade":1,"custoUnitario":1.234`))
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/movimentos/entrada", entrada(`,"quantidade":1,"custoUnitario":-1`))
	a.erro(422, "ESTOQUE.DATA_FUTURA", a.a, "POST", "/movimentos/entrada", entrada(`,"quantidade":1,"data":"2026-12-08"`))
	a.erro(422, "COMUM.DATA_FORA_DO_INTERVALO", a.a, "POST", "/movimentos/entrada", entrada(`,"quantidade":1,"data":"1899-12-31"`))
	a.erro(404, "ESTOQUE.LOCAL_NAO_ENCONTRADO", a.a, "POST", "/movimentos/entrada",
		`{"materialId":"`+cimento+`","localId":"`+uuid.NewString()+`","quantidade":1}`)
	a.erro(422, "ESTOQUE.LOCAIS_IGUAIS", a.a, "POST", "/movimentos/transferencia", `{"materialId":"`+cimento+
		`","localOrigemId":"`+deposito+`","localDestinoId":"`+deposito+`","quantidade":1}`)

	a.ok(200, a.a, "PUT", "/locais/"+galpao, `{"nome":"Galpão","ativo":false}`, nil)
	p = a.erro(422, "ESTOQUE.LOCAL_INATIVO", a.a, "POST", "/movimentos/entrada",
		`{"materialId":"`+cimento+`","localId":"`+galpao+`","quantidade":1}`)
	if p.Detail != `O local "Galpão" está desativado: ative-o para movimentar.` {
		t.Fatalf("inativo: %s", p.Detail)
	}
	a.ok(200, a.a, "PUT", "/materiais/"+cimento, `{"nome":"Cimento","unidade":"SACO","ativo":false}`, nil)
	a.erro(422, "ESTOQUE.MATERIAL_INATIVO", a.a, "POST", "/movimentos/entrada", entrada(`,"quantidade":1`))
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/movimentos/entrada", entrada(`,"quantidade":1`))
	if a.total("/movimentos") != 0 || a.total("/saldos") != 0 {
		t.Fatal("nada devia ter sido gravado")
	}
}

// Saídas ao mesmo tempo nunca deixam o saldo negativo (a condição da retirada).
func TestSaidasConcorrentes(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	deposito := a.local(a.a, "Depósito")
	a.movimento("entrada", `{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":5}`)
	var wg sync.WaitGroup
	codigos := make(chan int, 8)
	for range 8 {
		wg.Go(func() {
			codigos <- a.chamar(a.a, "POST", "/movimentos/saida",
				`{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":1}`).Code
		})
	}
	wg.Wait()
	close(codigos)
	criados := 0
	for c := range codigos {
		if c == 201 {
			criados++
		}
	}
	var material map[string]any
	a.ok(200, a.a, "GET", "/materiais/"+cimento, "", &material)
	if material["saldoTotal"].(float64) != float64(5-criados) || material["saldoTotal"].(float64) < 0 {
		t.Fatalf("saldo %v com %d saídas", material["saldoTotal"], criados)
	}
}

func TestIsolamentoEntreEmpresas(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	deposito := a.local(a.a, "Depósito")
	entrada := a.movimento("entrada", `{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":5}`)

	a.erro(404, "ESTOQUE.MATERIAL_NAO_ENCONTRADO", a.b, "GET", "/materiais/"+cimento, "")
	a.erro(404, "ESTOQUE.MATERIAL_NAO_ENCONTRADO", a.b, "PUT", "/materiais/"+cimento, `{"nome":"X","unidade":"SACO"}`)
	a.erro(404, "ESTOQUE.MATERIAL_NAO_ENCONTRADO", a.b, "DELETE", "/materiais/"+cimento, "")
	a.erro(404, "ESTOQUE.LOCAL_NAO_ENCONTRADO", a.b, "GET", "/locais/"+deposito, "")
	a.erro(404, "ESTOQUE.LOCAL_NAO_ENCONTRADO", a.b, "DELETE", "/locais/"+deposito, "")
	a.erro(404, "ESTOQUE.MOVIMENTO_NAO_ENCONTRADO", a.b, "POST", "/movimentos/"+entrada+"/cancelar", "")
	a.erro(404, "ESTOQUE.MATERIAL_NAO_ENCONTRADO", a.b, "POST", "/movimentos/saida",
		`{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":1}`)
	// O mesmo nome em outra empresa pode.
	a.material(a.b, `{"nome":"Cimento","unidade":"SACO"}`)
	for _, caminho := range []string{"/movimentos", "/saldos", "/locais"} {
		var p pagina
		a.ok(200, a.b, "GET", caminho, "", &p)
		if p.TotalItens != 0 {
			t.Fatalf("%s da outra empresa: %+v", caminho, p)
		}
	}
	if a.total("/saldos") != 1 || a.total("/materiais") != 1 {
		t.Fatal("a empresa A perdeu os dados")
	}
}

func TestLicencaELimpezaDaEmpresa(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	deposito := a.local(a.a, "Depósito")
	a.movimento("entrada", `{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":5}`)
	a.licencas.sem[a.empresaA.String()] = true
	a.erro(403, "COMUM.MODULO_NAO_LICENCIADO", a.a, "GET", "/materiais", "")
	a.licencas.sem[a.empresaA.String()] = false

	e := tenant.DaRotina(a.empresaA)
	total := 0
	for {
		n, err := a.m.LimparEmpresa(context.Background(), e, 3)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		total += n
	}
	// material, local, 2 nomes, saldo, movimento e 2 marcas de uso.
	if total != 8 || a.total("/materiais") != 0 || a.total("/movimentos") != 0 {
		t.Fatalf("limpeza: %d itens", total)
	}
}
