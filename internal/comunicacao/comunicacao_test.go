package comunicacao

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

type pessoasFalsas struct{}

func (pessoasFalsas) Autor(_ context.Context, e tenant.EmpresaID, _ string) (Autor, error) {
	return Autor{Nome: "Ana Souza", Login: "ana.souza", Email: "ana@acme.com", EmpresaNome: "Acme " + e.String()[:4]}, nil
}

type ambiente struct {
	t                  *testing.T
	h                  http.Handler
	m                  *Modulo
	relogio            *relogio.Fixo
	emissor            *auth.Emissor
	ana, bia           string // empresa A
	beto               string // empresa B
	operador           string
	leitorOp           string
	membroComGestao    string
	empresaA, empresaB uuid.UUID
}

func montar(t *testing.T) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)) // 12h em São Paulo
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	c := dynamotest.Cliente(t, app.Tabelas(&Modulo{})...)
	d := app.NovasDeps(c, r, emissor)
	a := &ambiente{t: t, relogio: r, emissor: emissor, empresaA: uuid.New(), empresaB: uuid.New()}
	a.m = Novo(Deps{Dynamo: c, Relogio: r, Pessoas: pessoasFalsas{}})
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, a.m)
	a.ana = a.token(uuid.New(), a.empresaA, nil)
	a.bia = a.token(uuid.New(), a.empresaA, nil)
	a.beto = a.token(uuid.New(), a.empresaB, nil)
	a.operador = a.token(uuid.New(), uuid.Nil, []string{AcessoGestaoVisualizar, AcessoGestaoEditar})
	a.leitorOp = a.token(uuid.New(), uuid.Nil, []string{AcessoGestaoVisualizar})
	a.membroComGestao = a.token(uuid.New(), a.empresaA, []string{AcessoGestaoVisualizar, AcessoGestaoEditar})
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
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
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

func (a *ambiente) erro(status int, codigo, token, metodo, caminho, corpo string) {
	a.t.Helper()
	rec := a.chamar(token, metodo, caminho, corpo)
	var p erros.Problema
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if rec.Code != status || (codigo != "" && p.Codigo != codigo) {
		a.t.Fatalf("%s %s: esperava %d %s, veio %d %s", metodo, caminho, status, codigo, rec.Code, rec.Body.String())
	}
}

type novidade struct {
	ID          string  `json:"id"`
	Titulo      string  `json:"titulo"`
	Modulo      *string `json:"modulo"`
	PublicadaEm string  `json:"publicadaEm"`
	Versao      int64   `json:"versao"`
	Vista       bool    `json:"vista"`
}

type listaDoCliente struct {
	Itens     []novidade `json:"itens"`
	NaoVistas int        `json:"naoVistas"`
}

func (a *ambiente) novidade(titulo, data, modulo string) novidade {
	a.t.Helper()
	var n novidade
	a.ok(201, a.operador, "POST", "/operacao/novidades",
		`{"titulo":"`+titulo+`","texto":"Explicação curta.","publicadaEm":"`+data+`","modulo":"`+modulo+`"}`, &n)
	return n
}

func TestNovidades(t *testing.T) {
	a := montar(t)

	// Só o operador com o acesso de gestão grava; membro de empresa, mesmo com o acesso, não.
	corpo := `{"titulo":"Conciliação","texto":"Agora dá.","publicadaEm":"2026-12-01"}`
	a.erro(403, "", a.ana, "POST", "/operacao/novidades", corpo)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.membroComGestao, "POST", "/operacao/novidades", corpo)
	a.erro(403, "", a.leitorOp, "POST", "/operacao/novidades", corpo)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.operador, "POST", "/operacao/novidades",
		`{"titulo":"","texto":"x","publicadaEm":"01/12/2026","modulo":"financeiro"}`)

	velha := a.novidade("Extrato OFX", "2026-11-20", "FINANCEIRO")
	nova := a.novidade("Entrada com nota", "2026-12-05", "")
	a.novidade("Ainda não publicada", "2026-12-20", "")

	var lista []novidade
	a.ok(200, a.leitorOp, "GET", "/operacao/novidades", "", &lista)
	if len(lista) != 3 || lista[0].Titulo != "Ainda não publicada" || lista[2].ID != velha.ID {
		t.Fatalf("lista do operador: %+v", lista)
	}

	// O cliente só vê as publicadas até hoje, mais novas primeiro, todas por ver.
	var c listaDoCliente
	a.ok(200, a.ana, "GET", "/novidades", "", &c)
	if c.NaoVistas != 2 || len(c.Itens) != 2 || c.Itens[0].ID != nova.ID || c.Itens[1].Modulo == nil ||
		*c.Itens[1].Modulo != "FINANCEIRO" {
		t.Fatalf("novidades da Ana: %+v", c)
	}
	// O operador não usa a rota do cliente.
	a.erro(403, "COMUM.OPERADOR_SEM_EMPRESA", a.operador, "GET", "/novidades", "")

	// Marcar vista vale para a pessoa (a Bia, da mesma empresa, continua sem ver).
	a.ok(204, a.ana, "POST", "/novidades/vistas", `{"ids":["`+nova.ID+`","`+nova.ID+`"]}`, nil)
	a.ok(204, a.ana, "POST", "/novidades/vistas", `{"ids":["`+velha.ID+`"]}`, nil)
	a.ok(200, a.ana, "GET", "/novidades", "", &c)
	if c.NaoVistas != 0 || !c.Itens[0].Vista || !c.Itens[1].Vista {
		t.Fatalf("depois de ver: %+v", c)
	}
	a.ok(200, a.bia, "GET", "/novidades", "", &c)
	if c.NaoVistas != 2 {
		t.Fatalf("Bia: %+v", c)
	}
	a.erro(422, "COMUNICACAO.DADOS_INVALIDOS", a.ana, "POST", "/novidades/vistas", `{"ids":["x"]}`)

	// Editar com a versão lida; versão velha = 409; publicada no futuro some do cliente.
	a.ok(200, a.operador, "PUT", "/operacao/novidades/"+nova.ID,
		`{"titulo":"Entrada com nota fiscal","texto":"Com XML.","publicadaEm":"2026-12-30","versao":0}`, nil)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.operador, "PUT", "/operacao/novidades/"+nova.ID,
		`{"titulo":"x","texto":"y","publicadaEm":"2026-12-05","versao":0}`)
	a.ok(200, a.beto, "GET", "/novidades", "", &c)
	if len(c.Itens) != 1 || c.Itens[0].ID != velha.ID {
		t.Fatalf("depois de adiar: %+v", c)
	}

	a.ok(204, a.operador, "DELETE", "/operacao/novidades/"+velha.ID, "", nil)
	a.erro(404, "COMUNICACAO.NOVIDADE_NAO_ENCONTRADA", a.operador, "DELETE", "/operacao/novidades/"+velha.ID, "")
	a.ok(200, a.beto, "GET", "/novidades", "", &c)
	if len(c.Itens) != 0 {
		t.Fatalf("depois de excluir: %+v", c)
	}
}

type sugestao struct {
	ID           string  `json:"id"`
	EmpresaID    string  `json:"empresaId"`
	EmpresaNome  *string `json:"empresaNome"`
	UsuarioNome  *string `json:"usuarioNome"`
	UsuarioLogin *string `json:"usuarioLogin"`
	Texto        string  `json:"texto"`
	Modulo       *string `json:"modulo"`
	PodeContatar bool    `json:"podeContatar"`
	Situacao     string  `json:"situacao"`
	NotaInterna  *string `json:"notaInterna"`
	Versao       int64   `json:"versao"`
}

type paginaDeSugestoesTeste struct {
	Itens      []sugestao `json:"itens"`
	TotalItens int        `json:"totalItens"`
}

func TestSugestoes(t *testing.T) {
	a := montar(t)

	a.erro(400, "COMUM.DADOS_INVALIDOS", a.ana, "POST", "/sugestoes", `{"texto":"   "}`)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.ana, "POST", "/sugestoes",
		`{"texto":"`+strings.Repeat("a", 2001)+`"}`)
	a.erro(403, "COMUM.OPERADOR_SEM_EMPRESA", a.operador, "POST", "/sugestoes", `{"texto":"x"}`)

	var s1, s2, s3 sugestao
	a.ok(201, a.ana, "POST", "/sugestoes", `{"texto":"Exportar o estoque em planilha","modulo":"ESTOQUE","podeContatar":true}`, &s1)
	a.relogio.Avancar(time.Minute)
	a.ok(201, a.beto, "POST", "/sugestoes", `{"texto":"Boleto no celular","modulo":"FINANCEIRO"}`, &s2)
	a.relogio.Avancar(time.Minute)
	a.ok(201, a.bia, "POST", "/sugestoes", `{"texto":"Tema mais escuro"}`, &s3)
	if s1.Texto == "" || !s1.PodeContatar {
		t.Fatalf("resposta ao cliente: %+v", s1)
	}

	// Membro de empresa não lê a lista; o operador lê todas as empresas, mais novas primeiro.
	a.erro(403, "COMUM.ACESSO_NEGADO", a.membroComGestao, "GET", "/operacao/sugestoes", "")
	var p paginaDeSugestoesTeste
	a.ok(200, a.leitorOp, "GET", "/operacao/sugestoes", "", &p)
	if p.TotalItens != 3 || p.Itens[0].ID != s3.ID || p.Itens[2].ID != s1.ID {
		t.Fatalf("lista: %+v", p)
	}
	ultima := p.Itens[2]
	if ultima.Situacao != SituacaoNova || ultima.UsuarioNome == nil || *ultima.UsuarioLogin != "ana.souza" ||
		ultima.EmpresaNome == nil || ultima.EmpresaID != a.empresaA.String() {
		t.Fatalf("cópia do autor: %+v", ultima)
	}

	a.ok(200, a.leitorOp, "GET", "/operacao/sugestoes?modulo=FINANCEIRO", "", &p)
	if p.TotalItens != 1 || p.Itens[0].ID != s2.ID {
		t.Fatalf("filtro módulo: %+v", p)
	}
	a.ok(200, a.leitorOp, "GET", "/operacao/sugestoes?modulo=SEM", "", &p)
	if p.TotalItens != 1 || p.Itens[0].ID != s3.ID {
		t.Fatalf("filtro sem módulo: %+v", p)
	}
	a.ok(200, a.leitorOp, "GET", "/operacao/sugestoes?tamanho=2&pagina=1", "", &p)
	if p.TotalItens != 3 || len(p.Itens) != 1 {
		t.Fatalf("página 2: %+v", p)
	}
	a.erro(422, "COMUNICACAO.DADOS_INVALIDOS", a.leitorOp, "GET", "/operacao/sugestoes?situacao=QUALQUER", "")

	// Mudar a situação e anotar (na empresa certa; com a empresa errada, 404).
	caminho := "/operacao/empresas/" + a.empresaA.String() + "/sugestoes/" + s1.ID
	a.erro(403, "", a.leitorOp, "PUT", caminho, `{"situacao":"LIDA"}`)
	a.erro(404, "COMUNICACAO.SUGESTAO_NAO_ENCONTRADA", a.operador, "PUT",
		"/operacao/empresas/"+a.empresaB.String()+"/sugestoes/"+s1.ID, `{"situacao":"LIDA"}`)
	a.erro(400, "COMUM.DADOS_INVALIDOS", a.operador, "PUT", caminho, `{"situacao":"TALVEZ"}`)
	var alterada sugestao
	a.ok(200, a.operador, "PUT", caminho, `{"situacao":"PLANEJADA","notaInterna":"Entra em janeiro","versao":0}`, &alterada)
	if alterada.Situacao != SituacaoPlanejada || alterada.NotaInterna == nil || alterada.Versao != 1 {
		t.Fatalf("alterada: %+v", alterada)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.operador, "PUT", caminho, `{"situacao":"FEITA","versao":0}`)
	a.ok(200, a.operador, "PUT", caminho, `{"situacao":"FEITA","versao":1}`, &alterada)
	if alterada.NotaInterna == nil || *alterada.NotaInterna != "Entra em janeiro" {
		t.Fatalf("nota ausente deveria manter: %+v", alterada)
	}
	a.ok(200, a.leitorOp, "GET", "/operacao/sugestoes?situacao=NOVA,LIDA", "", &p)
	if p.TotalItens != 2 {
		t.Fatalf("filtro situação: %+v", p)
	}

	// A exclusão da empresa A leva as sugestões dela.
	ctx := context.Background()
	for {
		apagados, err := a.m.LimparEmpresa(ctx, tenant.ParaOperador(a.empresaA), 10)
		if err != nil {
			t.Fatal(err)
		}
		if apagados == 0 {
			break
		}
	}
	a.ok(200, a.leitorOp, "GET", "/operacao/sugestoes", "", &p)
	if p.TotalItens != 1 || p.Itens[0].ID != s2.ID {
		t.Fatalf("depois de limpar a empresa A: %+v", p)
	}
}
