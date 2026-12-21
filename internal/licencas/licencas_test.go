package licencas

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	"github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// vigente aceita todo token: a conferência é da plataforma, testada lá.
type vigente struct{}

func (vigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

// empresasFalsas faz o papel da plataforma: ativa é quem está no mapa.
type empresasFalsas map[string]bool

// Titular: nos testes das licenças, toda empresa é titular de si mesma.
func (e empresasFalsas) Titular(_ context.Context, id tenant.EmpresaID) (tenant.EmpresaID, error) {
	return id, nil
}

func (e empresasFalsas) EmpresaAtiva(_ context.Context, id tenant.EmpresaID) (bool, error) {
	return e[id.String()], nil
}

// moduloDeTeste simula as rotas de módulos de negócio protegidas pelo api.ExigirModulo.
type moduloDeTeste struct{ l api.Licencas }

func (moduloDeTeste) Tabelas() []dynamo.DefinicaoDeTabela { return nil }

func (t moduloDeTeste) Rotas(rt *web.Roteador) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	rt.Handle("GET /lia/acoes", api.ExigirModulo(t.l, "LIA")(ok))
	rt.Handle("GET /lia/status", api.ExigirModuloLigado(t.l, "LIA")(ok))
	rt.Handle("GET /estoque/materiais", api.ExigirModulo(t.l, "ESTOQUE")(ok))
	rt.Handle("GET /atividade/eventos", api.ExigirModulo(t.l, "ATIVIDADE")(ok))
}

type ambiente struct {
	t        *testing.T
	h        http.Handler
	m        *Modulo
	relogio  *relogio.Fixo
	emissor  *auth.Emissor
	empresaA uuid.UUID
	empresaB uuid.UUID
	inativa  uuid.UUID
	operador string
	membroA  string
	membroB  string
	trilha   *trilhaFalsa
}

func montar(t *testing.T, desligadosPorAmbiente ...string) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), 15*time.Minute, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	a := &ambiente{t: t, relogio: r, emissor: emissor, empresaA: uuid.New(), empresaB: uuid.New(), inativa: uuid.New()}
	empresas := empresasFalsas{a.empresaA.String(): true, a.empresaB.String(): true}
	a.trilha = &trilhaFalsa{tabela: c.Tabela(Tabela.Nome)}
	m, err := Novo(Deps{Dynamo: c, Relogio: r, Empresas: empresas, Auditoria: a.trilha},
		Config{DesligadosPorAmbiente: desligadosPorAmbiente})
	if err != nil {
		t.Fatal(err)
	}
	a.m = m
	d := app.NovasDeps(c, r, emissor)
	a.h = app.Handler(d, app.Opcoes{Conferencia: vigente{}}, m, moduloDeTeste{m})
	a.operador = a.token(uuid.Nil, "LICENCAS_VISUALIZAR", "LICENCAS_EDITAR")
	a.membroA = a.token(a.empresaA, "LICENCAS_VISUALIZAR", "LICENCAS_EDITAR")
	a.membroB = a.token(a.empresaB)
	return a
}

func (a *ambiente) token(empresa uuid.UUID, acessos ...string) string {
	a.t.Helper()
	versao := int64(0)
	tok, err := a.emissor.Emitir(auth.DadosDoToken{UsuarioID: uuid.New(), EmpresaID: empresa, Acessos: acessos, Versao: &versao})
	if err != nil {
		a.t.Fatal(err)
	}
	return tok.Token
}

func (a *ambiente) chamar(metodo, caminho, token, corpo string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	if corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if metodo == http.MethodPost {
		req.Header.Set("Idempotency-Key", uuid.NewString())
	}
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

// exigir confere o status e, se houver, o JSON (comparado como valor, sem ligar para a ordem dos campos).
func (a *ambiente) exigir(rec *httptest.ResponseRecorder, status int, esperado string) {
	a.t.Helper()
	if rec.Code != status {
		a.t.Fatalf("status %d (esperado %d): %s", rec.Code, status, rec.Body.String())
	}
	if esperado == "" {
		return
	}
	var veio, quer any
	if err := json.Unmarshal(rec.Body.Bytes(), &veio); err != nil {
		a.t.Fatalf("resposta não é JSON: %s", rec.Body.String())
	}
	if err := json.Unmarshal([]byte(esperado), &quer); err != nil {
		a.t.Fatalf("JSON esperado inválido: %v", err)
	}
	if !reflect.DeepEqual(veio, quer) {
		a.t.Fatalf("JSON diferente.\nveio:     %s\nesperado: %s", rec.Body.String(), esperado)
	}
}

// erro confere o status e o código do ProblemDetail.
func (a *ambiente) erro(rec *httptest.ResponseRecorder, status int, codigo string) erros.Problema {
	a.t.Helper()
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != status || p.Codigo != codigo {
		a.t.Fatalf("esperado %d %s, veio %d %s", status, codigo, rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		a.t.Fatalf("Content-Type do erro: %s", ct)
	}
	return p
}

func (a *ambiente) licencas(empresa uuid.UUID) string {
	return "/empresas/" + empresa.String() + "/licencas"
}

func TestModulosDaPlataforma(t *testing.T) {
	a := montar(t)
	a.erro(a.chamar("GET", "/plataforma/modulos", "", ""), 401, "COMUM.NAO_AUTENTICADO")
	a.erro(a.chamar("GET", "/plataforma/modulos", a.membroB, ""), 403, "COMUM.ACESSO_NEGADO")
	// Membro com o acesso também não: a rota é do operador.
	a.erro(a.chamar("GET", "/plataforma/modulos", a.membroA, ""), 403, "COMUM.ACESSO_NEGADO")

	rec := a.chamar("GET", "/plataforma/modulos", a.operador, "")
	a.exigir(rec, 200, "")
	var lista []moduloDaPlataforma
	_ = json.Unmarshal(rec.Body.Bytes(), &lista)
	var codigos []string
	for _, m := range lista {
		codigos = append(codigos, m.Codigo)
	}
	ordem := "AUDITORIA CONTRATO_LICENCA EMPRESA IDENTIDADE_ACESSO OPERACAO PLATAFORMA " +
		"ATIVIDADE COMPRAS CONTRATOS ESTOQUE FINANCEIRO LIA ORCAMENTOS"
	if strings.Join(codigos, " ") != ordem {
		t.Fatalf("ordem do catálogo: %v", codigos)
	}

	desligar := a.chamar("PUT", "/plataforma/modulos/estoque", a.operador, `{"ligado":false}`)
	a.exigir(desligar, 200, `{"codigo":"ESTOQUE","nome":"Estoque",
		"descricao":"Materiais, locais e saldo de cada um: entradas, saídas, transferências, contagem e alerta de estoque baixo.",
		"tipo":"NEGOCIO","licenciavel":true,"ligado":false,"desligadoPorAmbiente":false,"podeDesligar":true,
		"desligadoEm":"2026-12-07T12:00:00Z"}`)
	// Idempotente: desligar de novo não muda quando.
	a.relogio.Avancar(10 * time.Minute)
	a.exigir(a.chamar("PUT", "/plataforma/modulos/ESTOQUE", a.operador, `{"ligado":false}`), 200,
		strings.Replace(desligar.Body.String(), "\n", "", 1))
	a.exigir(a.chamar("GET", "/plataforma/modulos", a.operador, ""), 200, "")

	// Desligado: some do catálogo e as rotas dele respondem 404, como rota que não existe.
	if strings.Contains(a.chamar("GET", "/modulos/catalogo", a.membroA, "").Body.String(), "ESTOQUE") {
		t.Fatal("ESTOQUE desligado continua no catálogo")
	}
	a.erro(a.chamar("GET", "/estoque/materiais", a.membroA, ""), 404, "COMUM.NAO_ENCONTRADO")
	invalido := a.erro(a.chamar("POST", a.licencas(a.empresaA), a.operador, `{"modulo":"ESTOQUE"}`), 422,
		"CONTRATO_LICENCA.MODULO_INVALIDO")
	if invalido.Detail != "Módulo inválido: ESTOQUE. Valores aceitos: ATIVIDADE, COMPRAS, CONTRATOS, FINANCEIRO, LIA, ORCAMENTOS." {
		t.Fatalf("mensagem: %s", invalido.Detail)
	}

	ligar := a.chamar("PUT", "/plataforma/modulos/ESTOQUE", a.operador, `{"ligado":true}`)
	a.exigir(ligar, 200, "")
	if !strings.Contains(ligar.Body.String(), `"ligado":true`) || !strings.Contains(ligar.Body.String(), `"desligadoEm":null`) {
		t.Fatalf("ligar: %s", ligar.Body.String())
	}
	a.erro(a.chamar("GET", "/estoque/materiais", a.membroA, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")

	a.erro(a.chamar("PUT", "/plataforma/modulos/EMPRESA", a.operador, `{"ligado":false}`), 422,
		"CONTRATO_LICENCA.MODULO_NAO_DESLIGAVEL")
	p := a.erro(a.chamar("PUT", "/plataforma/modulos/xyz", a.operador, `{"ligado":false}`), 404,
		"CONTRATO_LICENCA.MODULO_NAO_ENCONTRADO")
	if p.Detail != "Módulo não encontrado: xyz" {
		t.Fatalf("mensagem: %s", p.Detail)
	}
	sem := a.erro(a.chamar("PUT", "/plataforma/modulos/ESTOQUE", a.operador, `{}`), 400, "COMUM.DADOS_INVALIDOS")
	if len(sem.Campos) != 1 || sem.Campos[0].Campo != "ligado" || sem.Campos[0].Mensagem != "ligado é obrigatório" {
		t.Fatalf("campos: %+v", sem.Campos)
	}
	a.erro(a.chamar("PUT", "/plataforma/modulos/ESTOQUE", a.membroA, `{"ligado":false}`), 403, "COMUM.ACESSO_NEGADO")
}

func TestModuloDesligadoPorAmbiente(t *testing.T) {
	a := montar(t, "lia")
	a.erro(a.chamar("PUT", "/plataforma/modulos/LIA", a.operador, `{"ligado":true}`), 409,
		"CONTRATO_LICENCA.MODULO_DESLIGADO_POR_AMBIENTE")
	if !strings.Contains(a.chamar("GET", "/plataforma/modulos", a.operador, "").Body.String(),
		`"codigo":"LIA","nome":"LIA","descricao":"Assistente: peça em texto (\"adicionar uma despesa de R$ 130\") e o formulário do módulo abre preenchido.","tipo":"NEGOCIO","licenciavel":true,"ligado":false,"desligadoPorAmbiente":true,"podeDesligar":false,"desligadoEm":null`) {
		t.Fatal("LIA desligado por ambiente fora da lista")
	}
	a.erro(a.chamar("GET", "/lia/status", a.membroA, ""), 404, "COMUM.NAO_ENCONTRADO")

	c := dynamotest.Cliente(t)
	for _, ruim := range []string{"NAO_EXISTE", "EMPRESA"} {
		if _, err := Novo(Deps{Dynamo: c, Relogio: a.relogio}, Config{DesligadosPorAmbiente: []string{ruim}}); err == nil {
			t.Fatalf("%s desligado por ambiente deveria impedir a subida", ruim)
		}
	}
}

func TestMeusModulosECatalogo(t *testing.T) {
	a := montar(t)
	a.erro(a.chamar("GET", "/modulos", a.operador, ""), 403, "COMUM.OPERADOR_SEM_EMPRESA")
	a.erro(a.chamar("GET", "/modulos", "", ""), 401, "COMUM.NAO_AUTENTICADO")

	a.exigir(a.chamar("POST", a.licencas(a.empresaA), a.operador, `{"modulo":"financeiro","validade":"2026-12-31"}`), 200, "")
	a.exigir(a.chamar("GET", "/modulos", a.membroA, ""), 200, `[
		{"codigo":"ATIVIDADE","nome":"Atividade da empresa","descricao":"Quem mudou o quê, acessos, uso e plano e os erros que afetaram a empresa.",
		 "licenciavel":false,"disponivel":true,"status":null,"validade":null,"incluidoNoPlano":false},
		{"codigo":"COMPRAS","nome":"Compras","descricao":"Cotação de preços com vários fornecedores, pedido de compra com aprovação e o recebimento, que dá entrada no estoque e gera a conta a pagar.",
		 "licenciavel":true,"disponivel":false,"status":null,"validade":null,"incluidoNoPlano":false},
		{"codigo":"CONTRATOS","nome":"Contratos","descricao":"Contratos com clientes, fornecedores e parceiros: vigência, reajuste, medição com retenção, aviso de vencimento por e-mail e PDF anexado.",
		 "licenciavel":true,"disponivel":false,"status":null,"validade":null,"incluidoNoPlano":false},
		{"codigo":"ESTOQUE","nome":"Estoque","descricao":"Materiais, locais e saldo de cada um: entradas, saídas, transferências, contagem e alerta de estoque baixo.",
		 "licenciavel":true,"disponivel":false,"status":null,"validade":null,"incluidoNoPlano":false},
		{"codigo":"FINANCEIRO","nome":"Financeiro","descricao":"Contas a pagar e a receber, caixa e bancos, centros de custo (obras), DRE e resumo do mês.",
		 "licenciavel":true,"disponivel":true,"status":"ATIVA","validade":"2026-12-31","incluidoNoPlano":false},
		{"codigo":"LIA","nome":"LIA","descricao":"Assistente: peça em texto (\"adicionar uma despesa de R$ 130\") e o formulário do módulo abre preenchido.",
		 "licenciavel":true,"disponivel":false,"status":null,"validade":null,"incluidoNoPlano":false},
		{"codigo":"ORCAMENTOS","nome":"Orçamentos","descricao":"Orçamentos para os seus clientes com proposta em PDF, o funil da negociação (Kanban) e o motivo de cada perda; o orçamento ganho vira contrato.",
		 "licenciavel":true,"disponivel":false,"status":null,"validade":null,"incluidoNoPlano":false}]`)

	// Passou da validade (no fuso de São Paulo): a licença continua ATIVA, mas não está mais disponível.
	a.relogio.Avancar(24*24*time.Hour + 14*time.Hour) // 2027-01-01 02:00 UTC = 31/12 23:00 em São Paulo
	a.membroA = a.token(a.empresaA)
	if !strings.Contains(a.chamar("GET", "/modulos", a.membroA, "").Body.String(), `"disponivel":true,"status":"ATIVA","validade":"2026-12-31"`) {
		t.Fatal("no último dia da validade (São Paulo) a licença ainda vale")
	}
	a.relogio.Avancar(2 * time.Hour)
	a.membroA = a.token(a.empresaA)
	a.operador = a.token(uuid.Nil, "LICENCAS_VISUALIZAR")
	if !strings.Contains(a.chamar("GET", "/modulos", a.membroA, "").Body.String(), `"disponivel":false,"status":"ATIVA","validade":"2026-12-31"`) {
		t.Fatal("licença vencida continua disponível")
	}

	a.exigir(a.chamar("GET", "/modulos/catalogo", a.operador, ""), 200, `[
		{"codigo":"ATIVIDADE","nome":"Atividade da empresa","descricao":"Quem mudou o quê, acessos, uso e plano e os erros que afetaram a empresa.","licenciavel":false},
		{"codigo":"COMPRAS","nome":"Compras","descricao":"Cotação de preços com vários fornecedores, pedido de compra com aprovação e o recebimento, que dá entrada no estoque e gera a conta a pagar.","licenciavel":true},
		{"codigo":"CONTRATOS","nome":"Contratos","descricao":"Contratos com clientes, fornecedores e parceiros: vigência, reajuste, medição com retenção, aviso de vencimento por e-mail e PDF anexado.","licenciavel":true},
		{"codigo":"ESTOQUE","nome":"Estoque","descricao":"Materiais, locais e saldo de cada um: entradas, saídas, transferências, contagem e alerta de estoque baixo.","licenciavel":true},
		{"codigo":"FINANCEIRO","nome":"Financeiro","descricao":"Contas a pagar e a receber, caixa e bancos, centros de custo (obras), DRE e resumo do mês.","licenciavel":true},
		{"codigo":"LIA","nome":"LIA","descricao":"Assistente: peça em texto (\"adicionar uma despesa de R$ 130\") e o formulário do módulo abre preenchido.","licenciavel":true},
		{"codigo":"ORCAMENTOS","nome":"Orçamentos","descricao":"Orçamentos para os seus clientes com proposta em PDF, o funil da negociação (Kanban) e o motivo de cada perda; o orçamento ganho vira contrato.","licenciavel":true}]`)
	a.erro(a.chamar("GET", "/modulos/catalogo", "", ""), 401, "COMUM.NAO_AUTENTICADO")
}

func TestLicencasDaEmpresa(t *testing.T) {
	a := montar(t)
	caminho := a.licencas(a.empresaA)
	a.exigir(a.chamar("GET", caminho, a.operador, ""), 200, `[]`)

	a.exigir(a.chamar("POST", caminho, a.operador, `{"modulo":" lia ","validade":"2027-06-30"}`), 200,
		`{"modulo":"LIA","nome":"LIA","status":"ATIVA","validade":"2027-06-30","vigente":true}`)
	a.exigir(a.chamar("POST", caminho, a.operador, `{"modulo":"CONTRATOS"}`), 200,
		`{"modulo":"CONTRATOS","nome":"Contratos","status":"ATIVA","validade":null,"vigente":true}`)
	a.exigir(a.chamar("POST", caminho+"/lia/suspender", a.operador, ""), 200,
		`{"modulo":"LIA","nome":"LIA","status":"SUSPENSA","validade":"2027-06-30","vigente":false}`)
	a.exigir(a.chamar("GET", caminho, a.operador, ""), 200, `[
		{"modulo":"CONTRATOS","nome":"Contratos","status":"ATIVA","validade":null,"vigente":true},
		{"modulo":"LIA","nome":"LIA","status":"SUSPENSA","validade":"2027-06-30","vigente":false}]`)
	a.exigir(a.chamar("POST", caminho+"/LIA/reativar", a.operador, ""), 200,
		`{"modulo":"LIA","nome":"LIA","status":"ATIVA","validade":"2027-06-30","vigente":true}`)
	// Conceder de novo renova: ATIVA com a validade nova (aqui, sem validade).
	a.exigir(a.chamar("POST", caminho+"/LIA/suspender", a.operador, ""), 200, "")
	a.exigir(a.chamar("POST", caminho, a.operador, `{"modulo":"LIA","validade":null}`), 200,
		`{"modulo":"LIA","nome":"LIA","status":"ATIVA","validade":null,"vigente":true}`)

	p := a.erro(a.chamar("POST", caminho+"/ESTOQUE/suspender", a.operador, ""), 404, "CONTRATO_LICENCA.LICENCA_NAO_ENCONTRADA")
	if p.Detail != "Licença não encontrada para o módulo ESTOQUE da empresa "+a.empresaA.String()+"." {
		t.Fatalf("mensagem: %s", p.Detail)
	}
	a.erro(a.chamar("POST", caminho, a.operador, `{"modulo":"EMPRESA"}`), 422, "CONTRATO_LICENCA.MODULO_INVALIDO")
	vazio := a.erro(a.chamar("POST", caminho, a.operador, `{"modulo":" "}`), 400, "COMUM.DADOS_INVALIDOS")
	if vazio.Campos[0].Campo != "modulo" || vazio.Campos[0].Mensagem != "módulo é obrigatório" {
		t.Fatalf("campos: %+v", vazio.Campos)
	}
	a.erro(a.chamar("POST", caminho, a.operador, `{"modulo":"LIA","validade":"31/12/2027"}`), 400, "COMUM.REQUISICAO_INVALIDA")
	a.erro(a.chamar("POST", a.licencas(a.inativa), a.operador, `{"modulo":"LIA"}`), 422, "CONTRATO_LICENCA.EMPRESA_INATIVA")
	a.erro(a.chamar("GET", "/empresas/nao-e-uuid/licencas", a.operador, ""), 400, "COMUM.REQUISICAO_INVALIDA")
	a.erro(a.chamar("GET", caminho, a.membroB, ""), 403, "COMUM.ACESSO_NEGADO")
	a.erro(a.chamar("POST", caminho, "", `{"modulo":"LIA"}`), 401, "COMUM.NAO_AUTENTICADO")
}

// Isolamento: o que é da empresa A não vale nem aparece para a B.
func TestIsolamentoEntreEmpresas(t *testing.T) {
	a := montar(t)
	a.exigir(a.chamar("POST", a.licencas(a.empresaA), a.operador, `{"modulo":"LIA"}`), 200, "")

	if !strings.Contains(a.chamar("GET", "/modulos", a.membroA, "").Body.String(), `"codigo":"LIA","nome":"LIA"`) {
		t.Fatal("A sem a LIA")
	}
	b := a.chamar("GET", "/modulos", a.membroB, "").Body.String()
	if strings.Contains(b, `"status":"ATIVA"`) {
		t.Fatalf("B vê a licença de A: %s", b)
	}
	a.exigir(a.chamar("GET", a.licencas(a.empresaB), a.operador, ""), 200, `[]`)
	a.erro(a.chamar("POST", a.licencas(a.empresaB)+"/LIA/suspender", a.operador, ""), 404,
		"CONTRATO_LICENCA.LICENCA_NAO_ENCONTRADA")
	// Membro de A com os acessos de licença não age sobre a B (nem sobre a própria: é rota do operador).
	a.erro(a.chamar("POST", a.licencas(a.empresaB), a.membroA, `{"modulo":"LIA"}`), 403, "COMUM.ACESSO_NEGADO")
	a.erro(a.chamar("GET", "/empresas/"+a.empresaB.String()+"/plano", a.membroA, ""), 403, "COMUM.ACESSO_NEGADO")

	// O bloqueio por módulo.
	a.exigir(a.chamar("GET", "/lia/acoes", a.membroA, ""), 204, "")
	a.erro(a.chamar("GET", "/lia/acoes", a.membroB, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")
	a.erro(a.chamar("GET", "/lia/acoes", a.operador, ""), 403, "COMUM.OPERADOR_SEM_EMPRESA")
	a.erro(a.chamar("GET", "/lia/acoes", "", ""), 401, "COMUM.NAO_AUTENTICADO")
	a.exigir(a.chamar("GET", "/lia/status", a.membroB, ""), 204, "")        // parte gratuita: só ligado
	a.exigir(a.chamar("GET", "/atividade/eventos", a.membroB, ""), 204, "") // não licenciável
	p := a.erro(a.chamar("GET", "/lia/acoes", a.membroB, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")
	if p.Detail != "Empresa sem licença ativa para o módulo LIA." {
		t.Fatalf("mensagem: %s", p.Detail)
	}

	// Suspender a licença de A bloqueia na hora (o cache desta instância é limpo).
	a.exigir(a.chamar("POST", a.licencas(a.empresaA)+"/LIA/suspender", a.operador, ""), 200, "")
	a.erro(a.chamar("GET", "/lia/acoes", a.membroA, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")
}

const corpoDoPlano = `{"codigo":" basico ","nome":"Básico","descricao":"Para começar","modulos":["financeiro","FINANCEIRO","lia"],"limiteDeUsuarios":5}`

func (a *ambiente) criarPlano(corpo string) planoResposta {
	a.t.Helper()
	rec := a.chamar("POST", "/planos", a.operador, corpo)
	a.exigir(rec, 201, "")
	var p planoResposta
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Header().Get("Location") != "/planos/"+p.ID {
		a.t.Fatalf("Location: %s", rec.Header().Get("Location"))
	}
	return p
}

func TestPlanos(t *testing.T) {
	a := montar(t)
	a.exigir(a.chamar("GET", "/planos", a.operador, ""), 200, `[]`)
	basico := a.criarPlano(corpoDoPlano)
	esperado := `{"id":"` + basico.ID + `","codigo":"BASICO","nome":"Básico","descricao":"Para começar",
		"modulos":["FINANCEIRO","LIA"],"limiteDeUsuarios":5,"limiteDeEmpresas":1,"ativo":true,"padrao":false,"versao":0,"pedidosDaLiaPorMes":null,"precoMensal":null,"precoAnual":null,"precoMensalDepois":null,"destaque":false,"itens":[],"ordemNoSite":null,"pedidosDoPacoteDaLia":null,"precoDoPacoteDaLia":null,"precoDaEmpresaExtra":null}`
	a.exigir(a.chamar("GET", "/planos/"+basico.ID, a.operador, ""), 200, esperado)

	a.erro(a.chamar("POST", "/planos", a.operador, corpoDoPlano), 409, "CONTRATO_LICENCA.PLANO_JA_EXISTE")
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"1X","nome":"X","modulos":[]}`), 422, "CONTRATO_LICENCA.DADOS_INVALIDOS")
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"X","nome":"X","modulos":["EMPRESA"]}`), 422, "CONTRATO_LICENCA.MODULO_INVALIDO")
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"X","nome":"X","modulos":[],"ativo":false,"padrao":true}`), 422,
		"CONTRATO_LICENCA.DADOS_INVALIDOS")
	sem := a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"X","nome":"X","limiteDeUsuarios":0}`), 400, "COMUM.DADOS_INVALIDOS")
	if len(sem.Campos) != 2 {
		t.Fatalf("campos: %+v", sem.Campos)
	}
	a.erro(a.chamar("GET", "/planos/"+uuid.NewString(), a.operador, ""), 404, "CONTRATO_LICENCA.PLANO_NAO_ENCONTRADO")
	a.erro(a.chamar("GET", "/planos/abc", a.operador, ""), 400, "COMUM.REQUISICAO_INVALIDA")
	a.erro(a.chamar("GET", "/planos", a.membroA, ""), 403, "COMUM.ACESSO_NEGADO")

	// O padrão é um só: marcar outro tira o do anterior.
	avancado := a.criarPlano(`{"codigo":"AVANCADO","nome":"avançado","modulos":[],"padrao":true}`)
	a.criarPlano(`{"codigo":"ZETA","nome":"Zeta","modulos":["CONTRATOS"],"padrao":true}`)
	lista := a.chamar("GET", "/planos", a.operador, "").Body.String()
	if !strings.Contains(lista, `"codigo":"AVANCADO","nome":"avançado","descricao":null,"modulos":[],"limiteDeUsuarios":null,"limiteDeEmpresas":1,"ativo":true,"padrao":false,"versao":1`) ||
		strings.Index(lista, "AVANCADO") > strings.Index(lista, "BASICO") || strings.Index(lista, "BASICO") > strings.Index(lista, "ZETA") {
		t.Fatalf("lista por nome, com o padrão trocado: %s", lista)
	}

	editar := `{"nome":"Básico 2","modulos":["CONTRATOS"],"ativo":false,"versao":0}`
	a.exigir(a.chamar("PUT", "/planos/"+basico.ID, a.operador, editar), 200, `{"id":"`+basico.ID+`","codigo":"BASICO",
		"nome":"Básico 2","descricao":null,"modulos":["CONTRATOS"],"limiteDeUsuarios":null,"limiteDeEmpresas":1,"ativo":false,"padrao":false,"versao":1,"pedidosDaLiaPorMes":null,"precoMensal":null,"precoAnual":null,"precoMensalDepois":null,"destaque":false,"itens":[],"ordemNoSite":null,"pedidosDoPacoteDaLia":null,"precoDoPacoteDaLia":null,"precoDaEmpresaExtra":null}`)
	a.erro(a.chamar("PUT", "/planos/"+basico.ID, a.operador, editar), 409, "COMUM.CONFLITO_DE_VERSAO")
	a.erro(a.chamar("PUT", "/planos/"+basico.ID, a.operador, `{"nome":"B","modulos":[]}`), 400, "COMUM.DADOS_INVALIDOS")
	a.erro(a.chamar("PUT", "/planos/"+uuid.NewString(), a.operador, editar), 404, "CONTRATO_LICENCA.PLANO_NAO_ENCONTRADO")

	// Plano em uso não sai.
	a.exigir(a.chamar("PUT", "/empresas/"+a.empresaA.String()+"/plano", a.operador, `{"planoId":"`+avancado.ID+`"}`), 200, "")
	p := a.erro(a.chamar("DELETE", "/planos/"+avancado.ID, a.operador, ""), 409, "CONTRATO_LICENCA.PLANO_EM_USO")
	if p.Detail != "O plano AVANCADO está em 1 empresa(s): troque o plano delas (ou desative o plano) antes de excluir." {
		t.Fatalf("mensagem: %s", p.Detail)
	}
	a.exigir(a.chamar("DELETE", "/empresas/"+a.empresaA.String()+"/plano", a.operador, ""), 204, "")
	a.exigir(a.chamar("DELETE", "/planos/"+avancado.ID, a.operador, ""), 204, "")
	a.erro(a.chamar("GET", "/planos/"+avancado.ID, a.operador, ""), 404, "CONTRATO_LICENCA.PLANO_NAO_ENCONTRADO")
	// O código fica livre de novo.
	a.criarPlano(`{"codigo":"AVANCADO","nome":"De novo","modulos":[]}`)
}

func TestPlanoDaEmpresa(t *testing.T) {
	a := montar(t)
	caminho := "/empresas/" + a.empresaA.String() + "/plano"
	a.exigir(a.chamar("GET", caminho, a.operador, ""), 200, `{"empresaId":"`+a.empresaA.String()+`","plano":null,"atribuidoEm":null,"validoAte":null}`)

	basico := a.criarPlano(corpoDoPlano)
	inativo := a.criarPlano(`{"codigo":"VELHO","nome":"Velho","modulos":[],"ativo":false}`)
	a.erro(a.chamar("PUT", caminho, a.operador, `{"planoId":"`+inativo.ID+`"}`), 422, "CONTRATO_LICENCA.PLANO_INATIVO")
	a.erro(a.chamar("PUT", caminho, a.operador, `{"planoId":"`+uuid.NewString()+`"}`), 404, "CONTRATO_LICENCA.PLANO_NAO_ENCONTRADO")
	a.erro(a.chamar("PUT", caminho, a.operador, `{}`), 400, "COMUM.DADOS_INVALIDOS")
	a.erro(a.chamar("PUT", "/empresas/"+a.inativa.String()+"/plano", a.operador, `{"planoId":"`+basico.ID+`"}`), 422,
		"CONTRATO_LICENCA.EMPRESA_INATIVA")

	esperado := `{"empresaId":"` + a.empresaA.String() + `","atribuidoEm":"2026-12-07T12:00:00Z","validoAte":null,"plano":{"id":"` + basico.ID +
		`","codigo":"BASICO","nome":"Básico","descricao":"Para começar","modulos":["FINANCEIRO","LIA"],
		"limiteDeUsuarios":5,"limiteDeEmpresas":1,"ativo":true,"padrao":false,"versao":0,"pedidosDaLiaPorMes":null,"precoMensal":null,"precoAnual":null,"precoMensalDepois":null,"destaque":false,"itens":[],"ordemNoSite":null,"pedidosDoPacoteDaLia":null,"precoDoPacoteDaLia":null,"precoDaEmpresaExtra":null}}`
	a.exigir(a.chamar("PUT", caminho, a.operador, `{"planoId":"`+basico.ID+`"}`), 200, esperado)
	a.exigir(a.chamar("GET", caminho, a.operador, ""), 200, esperado)

	// O módulo do plano fica disponível sem licença, e o bloqueio deixa passar.
	if !strings.Contains(a.chamar("GET", "/modulos", a.membroA, "").Body.String(),
		`"licenciavel":true,"disponivel":true,"status":null,"validade":null,"incluidoNoPlano":true`) {
		t.Fatal("módulo do plano indisponível")
	}
	a.exigir(a.chamar("GET", "/lia/acoes", a.membroA, ""), 204, "")
	a.erro(a.chamar("GET", "/lia/acoes", a.membroB, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")
	if limite, err := a.m.LimiteDeUsuarios(context.Background(), tenant.ParaOperador(a.empresaA)); err != nil || limite == nil || *limite != 5 {
		t.Fatalf("limite: %v %v", limite, err)
	}

	a.exigir(a.chamar("DELETE", caminho, a.operador, ""), 204, "")
	a.exigir(a.chamar("DELETE", caminho, a.operador, ""), 204, "")
	a.erro(a.chamar("GET", "/lia/acoes", a.membroA, ""), 403, "COMUM.MODULO_NAO_LICENCIADO")
	a.exigir(a.chamar("GET", caminho, a.operador, ""), 200, `{"empresaId":"`+a.empresaA.String()+`","plano":null,"atribuidoEm":null,"validoAte":null}`)
}

// O trial do cadastro: os módulos até a data (inclusive) e, havendo, o plano padrão somado aos módulos.
func TestItensDoCadastro(t *testing.T) {
	a := montar(t)
	ctx := context.Background()
	gravar := func(e tenant.EmpresaID, fim string) []string {
		t.Helper()
		nova, err := a.m.ItensDoCadastro(ctx, e, []string{"LIA", "FINANCEIRO"}, fim)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: nova.Itens}); err != nil {
			t.Fatal(err)
		}
		return nova.Modulos
	}
	tem := func(e tenant.EmpresaID, modulo string) bool {
		t.Helper()
		pode, err := a.m.EmpresaTemAcessoAoModulo(ctx, e, modulo)
		if err != nil {
			t.Fatal(err)
		}
		return pode
	}

	noTrial := tenant.ParaOperador(uuid.New())
	if m := gravar(noTrial, "2099-01-31"); strings.Join(m, ",") != "LIA,FINANCEIRO" {
		t.Fatalf("módulos do trial: %v", m)
	}
	if !tem(noTrial, "FINANCEIRO") || !tem(noTrial, "LIA") || tem(noTrial, "ESTOQUE") {
		t.Fatal("licenças do trial")
	}
	rec := a.chamar("GET", a.licencas(noTrial.UUID()), a.operador, "")
	a.exigir(rec, 200, `[{"modulo":"FINANCEIRO","nome":"Financeiro","status":"ATIVA","validade":"2099-01-31","vigente":true},
		{"modulo":"LIA","nome":"LIA","status":"ATIVA","validade":"2099-01-31","vigente":true}]`)

	vencido := tenant.ParaOperador(uuid.New())
	gravar(vencido, "2000-01-31")
	if tem(vencido, "FINANCEIRO") {
		t.Fatal("trial vencido ainda libera")
	}

	a.criarPlano(`{"codigo":"INICIAL","nome":"Inicial","modulos":["ESTOQUE"],"padrao":true}`)
	comPlano := tenant.ParaOperador(uuid.New())
	if m := gravar(comPlano, "2099-01-31"); strings.Join(m, ",") != "ESTOQUE,FINANCEIRO,LIA" {
		t.Fatalf("trial com o plano padrão: %v", m)
	}
	if !tem(comPlano, "ESTOQUE") {
		t.Fatal("plano padrão no cadastro")
	}
}

// A função do setup: contrato padrão, módulos informados ou o plano padrão, na transação de quem cria a empresa.
func TestItensDaEmpresaNova(t *testing.T) {
	a := montar(t)
	ctx := context.Background()
	gravar := func(e tenant.EmpresaID, modulos []string) []string {
		t.Helper()
		nova, err := a.m.ItensDaEmpresaNova(ctx, e, modulos)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: nova.Itens}); err != nil {
			t.Fatal(err)
		}
		return nova.Modulos
	}
	tem := func(e tenant.EmpresaID, modulo string) bool {
		t.Helper()
		pode, err := a.m.EmpresaTemAcessoAoModulo(ctx, e, modulo)
		if err != nil {
			t.Fatal(err)
		}
		return pode
	}

	padrao := tenant.ParaOperador(uuid.New())
	if m := gravar(padrao, nil); strings.Join(m, ",") != "FINANCEIRO" {
		t.Fatalf("contrato padrão: %v", m)
	}
	if !tem(padrao, "FINANCEIRO") || tem(padrao, "LIA") {
		t.Fatal("licenças do contrato padrão")
	}
	deNovo, err := a.m.ItensDaEmpresaNova(ctx, padrao, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: deNovo.Itens}); !dynamo.CondicaoFalhou(err) {
		t.Fatalf("a mesma empresa não pode nascer duas vezes: %v", err)
	}

	informados := tenant.ParaOperador(uuid.New())
	if m := gravar(informados, []string{"lia", "CONTRATOS"}); strings.Join(m, ",") != "lia,CONTRATOS" {
		t.Fatalf("informados: %v", m)
	}
	if !tem(informados, "LIA") || !tem(informados, "contratos") || tem(informados, "FINANCEIRO") {
		t.Fatal("licenças dos módulos informados")
	}
	rec := a.chamar("GET", a.licencas(informados.UUID()), a.operador, "")
	a.exigir(rec, 200, `[{"modulo":"CONTRATOS","nome":"Contratos","status":"ATIVA","validade":null,"vigente":true},
		{"modulo":"LIA","nome":"LIA","status":"ATIVA","validade":null,"vigente":true}]`)
	if _, err := a.m.ItensDaEmpresaNova(ctx, tenant.ParaOperador(uuid.New()), []string{"EMPRESA"}); err == nil {
		t.Fatal("módulo de plataforma no contrato")
	} else if e, ok := erros.Como(err); !ok || e.Codigo != "CONTRATO_LICENCA.MODULO_INVALIDO" {
		t.Fatalf("erro: %v", err)
	}

	// COMERCIAL saiu do catálogo (virou área do operador): no plano, some sem erro.
	plano := a.criarPlano(`{"codigo":"INICIAL","nome":"Inicial","modulos":["COMERCIAL","ESTOQUE"],"padrao":true}`)
	comPlano := tenant.ParaOperador(uuid.New())
	if m := gravar(comPlano, nil); strings.Join(m, ",") != "ESTOQUE" {
		t.Fatalf("plano padrão: %v", m)
	}
	if !tem(comPlano, "ESTOQUE") || tem(comPlano, "FINANCEIRO") {
		t.Fatal("módulos do plano padrão")
	}
	a.exigir(a.chamar("GET", "/empresas/"+comPlano.String()+"/plano", a.operador, ""), 200, "")
	if !strings.Contains(a.chamar("GET", "/empresas/"+comPlano.String()+"/plano", a.operador, "").Body.String(), plano.ID) {
		t.Fatal("empresa nova sem o plano padrão")
	}
}

// O plano diz quantos pedidos da Lia a empresa tem por mês (nulo = o padrão do ambiente); editar sem o campo mantém.
func TestPedidosDaLiaPorMesDoPlano(t *testing.T) {
	a := montar(t)
	ctx := context.Background()
	empresa := tenant.ParaOperador(a.empresaA)
	if n, err := a.m.PedidosDaLiaPorMes(ctx, empresa); err != nil || n != nil {
		t.Fatalf("sem plano: %v %v", n, err)
	}
	p := a.criarPlano(`{"codigo":"BASICO","nome":"Básico","modulos":["LIA"],"pedidosDaLiaPorMes":150}`)
	a.exigir(a.chamar("PUT", "/empresas/"+a.empresaA.String()+"/plano", a.operador, `{"planoId":"`+p.ID+`"}`), 200, "")
	if n, err := a.m.PedidosDaLiaPorMes(ctx, empresa); err != nil || n == nil || *n != 150 {
		t.Fatalf("do plano: %v %v", n, err)
	}
	a.exigir(a.chamar("PUT", "/planos/"+p.ID, a.operador, `{"nome":"Básico","modulos":["LIA"],"ativo":true}`), 200, "")
	if !strings.Contains(a.chamar("GET", "/planos/"+p.ID, a.operador, "").Body.String(), `"pedidosDaLiaPorMes":150`) {
		t.Fatal("editar sem o campo apagou o saldo do plano")
	}
	a.exigir(a.chamar("PUT", "/planos/"+p.ID, a.operador, `{"nome":"Básico","modulos":["LIA"],"ativo":true,"pedidosDaLiaPorMes":0}`), 200, "")
	if n, _ := a.m.PedidosDaLiaPorMes(ctx, empresa); n == nil || *n != 0 {
		t.Fatalf("zero = plano sem a LIA: %v", n)
	}
	e := a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"X","nome":"X","modulos":[],"pedidosDaLiaPorMes":-1}`), 400, "COMUM.DADOS_INVALIDOS")
	if len(e.Campos) != 1 || e.Campos[0].Campo != "pedidosDaLiaPorMes" || e.Campos[0].Mensagem != "pedidos da LIA por mês não pode ser negativo" {
		t.Fatalf("campos: %+v", e.Campos)
	}
}

func TestPlanosNoSite(t *testing.T) {
	a := montar(t)
	a.exigir(a.chamar("GET", "/site/planos", "", ""), 200, `[]`)
	completo := a.criarPlano(`{"codigo":"COMPLETO","nome":"Completo","descricao":"Pra equipe inteira","modulos":["FINANCEIRO","LIA"],` +
		`"pedidosDaLiaPorMes":5000,"precoMensal":349.90,"precoAnual":3499,"precoMensalDepois":449.90,"destaque":true,` +
		`"itens":[{"texto":" 1h de consultoria inclusa "},{"texto":"Empresa adicional","precoMensal":99}]}`)
	a.criarPlano(`{"codigo":"BASICO","nome":"Básico","modulos":["FINANCEIRO"],"limiteDeUsuarios":2,"precoMensal":149.90}`)
	a.criarPlano(`{"codigo":"SEM_PRECO","nome":"Cortesia","modulos":[]}`)
	a.criarPlano(`{"codigo":"VELHO","nome":"Velho","modulos":[],"precoMensal":10,"ativo":false}`)
	// público, do mais barato ao mais caro, só os ativos com preço mensal
	a.exigir(a.chamar("GET", "/site/planos", "", ""), 200, `[
		{"nome":"Básico","descricao":null,"modulos":["FINANCEIRO"],"limiteDeUsuarios":2,"limiteDeEmpresas":1,"pedidosDaLiaPorMes":null,
		 "precoMensal":149.90,"precoAnual":null,"precoMensalDepois":null,"destaque":false,"itens":[],"ordemNoSite":null,"pedidosDoPacoteDaLia":null,"precoDoPacoteDaLia":null,"precoDaEmpresaExtra":null},
		{"nome":"Completo","descricao":"Pra equipe inteira","modulos":["FINANCEIRO","LIA"],"limiteDeUsuarios":null,"limiteDeEmpresas":1,
		 "pedidosDaLiaPorMes":5000,"precoMensal":349.90,"precoAnual":3499.00,"precoMensalDepois":449.90,"destaque":true,
		 "itens":[{"texto":"1h de consultoria inclusa","precoMensal":null},{"texto":"Empresa adicional","precoMensal":99.00}],"ordemNoSite":null,
		 "pedidosDoPacoteDaLia":null,"precoDoPacoteDaLia":null,"precoDaEmpresaExtra":null}]`)

	// editar sem os campos novos (o app de gestão antigo) mantém; zero tira o preço do 2º ano
	base := `{"nome":"Completo","modulos":["FINANCEIRO","LIA"],"ativo":true,"precoMensal":349.90`
	a.exigir(a.chamar("PUT", "/planos/"+completo.ID, a.operador, base+`}`), 200, "")
	if b := a.chamar("GET", "/planos/"+completo.ID, a.operador, "").Body.String(); !strings.Contains(b, `"precoMensalDepois":449.90,"destaque":true`) {
		t.Fatalf("editar sem os campos apagou: %s", b)
	}
	a.exigir(a.chamar("PUT", "/planos/"+completo.ID, a.operador, base+`,"precoMensalDepois":0,"destaque":false}`), 200, "")
	if b := a.chamar("GET", "/planos/"+completo.ID, a.operador, "").Body.String(); !strings.Contains(b, `"precoMensalDepois":null,"destaque":false`) {
		t.Fatalf("zero tira, false desmarca: %s", b)
	}
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"X","nome":"X","modulos":[],"precoMensalDepois":10}`), 422,
		"CONTRATO_LICENCA.DADOS_INVALIDOS")

	// itens: editar sem eles mantém, [] tira; texto vazio e preço zero recusados
	if b := a.chamar("GET", "/planos/"+completo.ID, a.operador, "").Body.String(); !strings.Contains(b, `"itens":[{"texto":"1h de consultoria inclusa","precoMensal":null}`) {
		t.Fatalf("editar sem itens apagou: %s", b)
	}
	a.exigir(a.chamar("PUT", "/planos/"+completo.ID, a.operador, base+`,"itens":[]}`), 200, "")
	if b := a.chamar("GET", "/planos/"+completo.ID, a.operador, "").Body.String(); !strings.Contains(b, `"itens":[]`) {
		t.Fatalf("[] tira os itens: %s", b)
	}
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"Y","nome":"Y","modulos":[],"itens":[{"texto":" "}]}`), 422,
		"CONTRATO_LICENCA.DADOS_INVALIDOS")
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"Y","nome":"Y","modulos":[],"itens":[{"texto":"A","precoMensal":0}]}`), 422,
		"CONTRATO_LICENCA.DADOS_INVALIDOS")
}

func TestOrdemDosPlanosNoSite(t *testing.T) {
	a := montar(t)
	barato := a.criarPlano(`{"codigo":"BARATO","nome":"Barato","modulos":[],"precoMensal":100,"ordemNoSite":3}`)
	a.criarPlano(`{"codigo":"CARO","nome":"Caro","modulos":[],"precoMensal":300,"ordemNoSite":1}`)
	a.criarPlano(`{"codigo":"MEIO","nome":"Meio","modulos":[],"precoMensal":200,"ordemNoSite":2}`)
	a.criarPlano(`{"codigo":"SEM","nome":"Sem ordem","modulos":[],"precoMensal":50}`)
	nomes := func() []string {
		var lista []struct{ Nome string }
		if err := json.Unmarshal(a.chamar("GET", "/site/planos", "", "").Body.Bytes(), &lista); err != nil {
			t.Fatal(err)
		}
		r := []string{}
		for _, p := range lista {
			r = append(r, p.Nome)
		}
		return r
	}
	if n := nomes(); strings.Join(n, ",") != "Caro,Meio,Barato,Sem ordem" {
		t.Fatalf("na ordem do operador, os sem ordem no fim: %v", n)
	}
	// editar sem o campo mantém; 0 tira (vai para o fim, pelo preço)
	base := `{"nome":"Barato","modulos":[],"ativo":true,"precoMensal":100`
	a.exigir(a.chamar("PUT", "/planos/"+barato.ID, a.operador, base+`}`), 200, "")
	if n := nomes(); n[2] != "Barato" {
		t.Fatalf("editar sem a ordem apagou: %v", n)
	}
	a.exigir(a.chamar("PUT", "/planos/"+barato.ID, a.operador, base+`,"ordemNoSite":0}`), 200, "")
	if n := nomes(); strings.Join(n, ",") != "Caro,Meio,Sem ordem,Barato" {
		t.Fatalf("0 tira a ordem: %v", n)
	}
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"Y","nome":"Y","modulos":[],"ordemNoSite":-1}`), 400, "COMUM.DADOS_INVALIDOS")
}

func TestPacoteDaLiaNoPlano(t *testing.T) {
	a := montar(t)
	p := a.criarPlano(`{"codigo":"PACOTE","nome":"Com pacote","modulos":["LIA"],"precoMensal":100,` +
		`"pedidosDoPacoteDaLia":100,"precoDoPacoteDaLia":10.90}`)
	if b := a.chamar("GET", "/site/planos", "", "").Body.String(); !strings.Contains(b, `"pedidosDoPacoteDaLia":100,"precoDoPacoteDaLia":10.90`) {
		t.Fatalf("o site mostra o pacote: %s", b)
	}
	base := `{"nome":"Com pacote","modulos":["LIA"],"ativo":true,"precoMensal":100`
	// sem os campos mantém; só o preço troca o preço
	a.exigir(a.chamar("PUT", "/planos/"+p.ID, a.operador, base+`,"precoDoPacoteDaLia":12.5}`), 200, "")
	if b := a.chamar("GET", "/planos/"+p.ID, a.operador, "").Body.String(); !strings.Contains(b, `"pedidosDoPacoteDaLia":100,"precoDoPacoteDaLia":12.50`) {
		t.Fatalf("só o preço troca o preço: %s", b)
	}
	// 0 tira os dois
	a.exigir(a.chamar("PUT", "/planos/"+p.ID, a.operador, base+`,"pedidosDoPacoteDaLia":0}`), 200, "")
	if b := a.chamar("GET", "/planos/"+p.ID, a.operador, "").Body.String(); !strings.Contains(b, `"pedidosDoPacoteDaLia":null,"precoDoPacoteDaLia":null`) {
		t.Fatalf("0 tira o pacote: %s", b)
	}
	// pedidos sem preço, preço sem pedidos e preço zero recusados
	for _, corpo := range []string{`"pedidosDoPacoteDaLia":100`, `"precoDoPacoteDaLia":10`, `"pedidosDoPacoteDaLia":100,"precoDoPacoteDaLia":0`} {
		a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"Y","nome":"Y","modulos":[],`+corpo+`}`), 422,
			"CONTRATO_LICENCA.DADOS_INVALIDOS")
	}
	a.erro(a.chamar("POST", "/planos", a.operador, `{"codigo":"Y","nome":"Y","modulos":[],"pedidosDoPacoteDaLia":-1,"precoDoPacoteDaLia":1}`), 400,
		"COMUM.DADOS_INVALIDOS")
}
