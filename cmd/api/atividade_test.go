package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/atividade"
	"github.com/odanielbarbosa/modul-api/internal/auditoria"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/financeiro"
	"github.com/odanielbarbosa/modul-api/internal/licencas"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

// De ponta a ponta, montado como o main (o AtividadeTest do Java): a empresa nasce no cadastro, cria e altera uma
// conta no financeiro, e a Atividade da empresa mostra a trilha gravada na transação de cada mudança, com quem fez,
// os campos e o detalhe, sem a senha; a outra empresa não vê nada.
func TestAtividadeMostraATrilhaGravadaPelosModulos(t *testing.T) {
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	cliente := dynamotest.Cliente(t, app.Tabelas(&plataforma.Modulo{}, &licencas.Modulo{}, &financeiro.Modulo{},
		&auditoria.Modulo{}, &atividade.Modulo{})...)
	empresas := &empresasDaPlataforma{}
	deps := app.NovasDeps(cliente, r, emissor)
	modAuditoria := auditoria.Novo(cliente, r)
	modLicencas, err := licencas.Novo(licencas.Deps{Dynamo: cliente, Relogio: r, Empresas: empresas, Auditoria: modAuditoria},
		licencas.Config{})
	if err != nil {
		t.Fatal(err)
	}
	modPlataforma := plataforma.Novo(plataforma.Deps{Dynamo: cliente, Relogio: r, Emissor: emissor, Limites: deps.Limites,
		Fila: deps.Fila, Licencas: modLicencas, Auditoria: modAuditoria}, plataforma.Config{})
	empresas.p = modPlataforma
	modFinanceiro := financeiro.Novo(financeiro.Deps{Dynamo: cliente, Relogio: r, Fila: deps.Fila, Travas: deps.Travas,
		Licencas: licencaDoFinanceiro{modLicencas}, Usuarios: usuariosDaPlataforma{modPlataforma},
		Correio: correioPelaFila{deps.Fila}, Auditoria: modAuditoria}, financeiro.Config{})
	modAtividade := atividade.Novo(atividade.Deps{Relogio: r, Licencas: modLicencas, Contratado: modLicencas,
		Auditoria: modAuditoria, Usuarios: usuariosDaAtividade{modPlataforma}})
	h := app.Handler(deps, app.Opcoes{Conferencia: modPlataforma, RotaComSenhaProvisoria: modPlataforma.RotaComSenhaProvisoria},
		modPlataforma, modLicencas, modFinanceiro, modAuditoria, modAtividade)

	chamar := func(metodo, caminho, token, corpo string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
		req.RemoteAddr = "203.0.113.7:5000"
		if corpo != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", uuid.NewString())
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		if strings.Contains(rec.Body.String(), "senha-forte-123") {
			t.Fatalf("%s %s mostrou a senha: %s", metodo, caminho, rec.Body.String())
		}
		return rec.Code, m
	}
	cadastrar := func(cnpj, email string) (string, string) {
		t.Helper()
		st, m := chamar(http.MethodPost, "/cadastro", "", `{"empresa":{"razaoSocial":"Empresa `+cnpj+`","cnpj":"`+cnpj+
			`"},"email":"`+email+`","nome":"Ana Gestora","senha":"senha-forte-123","versaoDosTermos":"2026-12-01"}`)
		if st != http.StatusCreated && st != http.StatusOK {
			t.Fatalf("cadastro: %d %+v", st, m)
		}
		return m["token"].(string), m["empresaId"].(string)
	}
	tokenA, _ := cadastrar("11444777000161", "ana@alfa.com.br")
	tokenB, _ := cadastrar("11222333000181", "bia@beta.com.br")

	st, lanc := chamar(http.MethodPost, "/gestao-financeira/lancamentos", tokenA,
		`{"tipo":"RECEITA","valor":10,"descricao":"Venda","categoria":"Vendas","dataVencimento":"2026-12-07"}`)
	if st != http.StatusCreated {
		t.Fatalf("lançamento: %d %+v", st, lanc)
	}
	id := lanc["id"].(string)
	if st, m := chamar(http.MethodPut, "/gestao-financeira/lancamentos/"+id, tokenA,
		`{"tipo":"RECEITA","valor":12,"descricao":"Venda grande","categoria":"Vendas","dataVencimento":"2026-12-07","versao":0}`); st != http.StatusOK {
		t.Fatalf("editar: %d %+v", st, m)
	}

	st, lista := chamar(http.MethodGet, "/atividade/auditoria?entidade=lancamento&acao=alterou&de=2026-12-07&ate=2026-12-07",
		tokenA, "")
	if st != http.StatusOK || lista["totalItens"] != 1.0 {
		t.Fatalf("trilha: %d %+v", st, lista)
	}
	item := lista["itens"].([]any)[0].(map[string]any)
	quem := item["quem"].(map[string]any)
	if item["entidadeId"] != id || item["modulo"] != "gestaofinanceira" || quem["nome"] != "Ana Gestora" ||
		quem["email"] != "a***@alfa.com.br" || quem["operador"] != false {
		t.Fatalf("item: %+v", item)
	}
	_, det := chamar(http.MethodGet, "/atividade/auditoria/"+item["id"].(string), tokenA, "")
	descricao, _ := det["alteracoes"].(map[string]any)["descricao"].([]any)
	if len(descricao) != 2 || descricao[0] != "Venda" || descricao[1] != "Venda grande" {
		t.Fatalf("detalhe: %+v", det)
	}

	// o cadastro também está na trilha (empresa e usuário), com a senha omitida
	if _, m := chamar(http.MethodGet, "/atividade/auditoria?entidade=usuario", tokenA, ""); m["totalItens"] != 1.0 {
		t.Fatalf("usuário do cadastro: %+v", m)
	}
	// a outra empresa não vê a conta de A, nem pelo id
	if _, m := chamar(http.MethodGet, "/atividade/auditoria?entidade=lancamento", tokenB, ""); m["totalItens"] != 0.0 {
		t.Fatalf("B viu a trilha de A: %+v", m)
	}
	if st, m := chamar(http.MethodGet, "/atividade/auditoria/"+item["id"].(string), tokenB, ""); st != http.StatusNotFound ||
		m["codigo"] != "ATIVIDADE.REGISTRO_NAO_ENCONTRADO" {
		t.Fatalf("B buscando o registro de A: %d %+v", st, m)
	}
	// acessos e uso e plano, com os módulos de verdade
	if st, m := chamar(http.MethodGet, "/atividade/acessos", tokenA, ""); st != http.StatusOK ||
		len(m["usuarios"].([]any)) != 1 {
		t.Fatalf("acessos: %d %+v", st, m)
	}
	if st, m := chamar(http.MethodGet, "/atividade/uso-e-plano", tokenA, ""); st != http.StatusOK || m["usuariosAtivos"] != 1.0 {
		t.Fatalf("uso e plano: %d %+v", st, m)
	}
}
