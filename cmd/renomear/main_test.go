package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// As tabelas como estão na produção antes da migração (leads e cognitivo; comercial e lia ainda não existem).
var tabelasAntigas = []dynamo.DefinicaoDeTabela{
	tabelaLeads, tabelaCognitivo,
	{Nome: "financeiro", Indices: 5}, {Nome: "contratos", Indices: 1}, {Nome: "licencas", Indices: 1},
	{Nome: "plataforma", Indices: 1}, {Nome: "auditoria"}, {Nome: "operacao", Indices: 1}, {Nome: "comum", Indices: 1},
}

// semente é um item antigo e o que ele vira. Com chave nova, o antigo sai da tabela; em tabelaDoNovo (cópia), fica.
type semente struct {
	tabela        string
	antigo, novo  map[string]any
	tabelaDoNovo  string // vazio = a mesma
	naoMudaNenhum bool
}

func empresaDoTeste() (tenant.EmpresaID, string) {
	id := uuid.MustParse("0193a000-0000-7000-8000-000000000001")
	e := tenant.DaRotina(id)
	return e, dynamo.DaEmpresa(e)
}

// sementes: um item antigo de cada tipo, tirado do código de antes de 09/12/2026 (dc32432), e o item novo exato.
func sementes() []semente {
	e, pk := empresaDoTeste()
	pkDe := func(partes ...string) string { return dynamo.DaEmpresa(e, partes...) }
	conta := func(sk string, centro, fornecedor string, nomes [2]string, ids [2]string, gsi map[string]any) map[string]any {
		m := map[string]any{"PK": pk, "SK": sk, "id": "c1", "numero": 1, "tipo": "DESPESA", "valor": 1250,
			"descricao": "Cimento", "categoriaId": "k1", "categoria": "Material", "situacao": "PENDENTE",
			"dataVencimento": "2026-12-10", "criadoEm": 1, "quantidadeDeAnexos": 1, "versao": 0,
			centro + "Id": ids[0], centro + "Nome": nomes[0], fornecedor + "Id": ids[1], fornecedor + "Nome": nomes[1],
			"GSI3PK": pkDe("PENDENTE"), "GSI3SK": "2026-12-10#000000000001#c1", "GSI4PK": pkDe("CATEGORIA", "k1")}
		for k, v := range gsi {
			m[k] = v
		}
		return m
	}
	nomes, ids := [2]string{"Obra Norte", "Fornecedor X"}, [2]string{"o1", "p1"}
	regra := func(centro, fornecedor, pkCentro, pkFornecedor string) map[string]any {
		return map[string]any{"PK": pk, "SK": "RECORRENTE#r1", "id": "r1", "tipo": "DESPESA", "valor": 100,
			"descricao": "Aluguel", "categoriaId": "k1", "categoria": "Material", "periodicidade": "MENSAL",
			"dataBase": "2026-01-10", "vigenciaInicio": "2026-01-01", "ativo": true, "criadoEm": 1, "versao": 0,
			centro + "Id": "o1", centro + "Nome": "Obra Norte", fornecedor + "Id": "p1", fornecedor + "Nome": "Fornecedor X",
			"GSI1PK": pkCentro, "GSI1SK": "RECORRENTE#r1", "GSI2PK": pkFornecedor, "GSI2SK": "RECORRENTE#r1",
			"GSI4PK": pkDe("CATEGORIA", "k1"), "GSI4SK": "RECORRENTE#r1"}
	}
	resumo := func(sk string, extra map[string]any) map[string]any {
		m := map[string]any{"PK": pk, "SK": sk, "quantidade": 1, "versao": 1, "GSI5PK": "FINANCEIRO#RESUMOS",
			"GSI5SK": e.String() + "#" + sk}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	movida := func(tabela string, antigo, novo map[string]any) semente {
		return semente{tabela: tabela, antigo: antigo, novo: novo}
	}
	igual := func(tabela string, item map[string]any) semente {
		return semente{tabela: tabela, antigo: item, novo: item, naoMudaNenhum: true}
	}
	fila := func(tipo string) map[string]any {
		return map[string]any{"PK": "FILA#f1", "SK": "FILA", "id": "f1", "tipo": tipo,
			"dados": []byte(`{"empresaId":"` + e.String() + `","id":"o1","nome":"Obra Sul"}`), "tentativas": 0,
			"GSI1PK": "FILA#PENDENTE", "GSI1SK": "000001765280000000#f1", "criadoEm": 1}
	}
	trilha := func(sk, modulo, entidade, id string, campos []string, alteracoes string) map[string]any {
		return map[string]any{"PK": pk, "SK": sk, "id": strings.TrimPrefix(sk, "REG#"), "quando": 1, "operador": false,
			"modulo": modulo, "entidade": entidade, "entidadeId": id, "acao": "ALTEROU", "campos": campos,
			"alteracoes": alteracoes, "expiraEm": 4102444800}
	}
	usuario := func(acessos []string, versao int) map[string]any {
		return map[string]any{"PK": "USUARIO#u1", "SK": "META", "id": "u1", "tipo": "MEMBRO", "empresaId": e.String(),
			"nome": "Ana", "email": "ana@alfa.com.br", "senhaHash": "x", "acessos": acessos, "situacao": "ATIVO",
			"criadoEm": 1, "senhaProvisoria": false, "primeiroAcessoPendente": false, "versao": versao,
			"geracaoDeSessoes": 0, "GSI1PK": pkDe("USUARIOS"), "GSI1SK": "ana#u1"}
	}
	licenca := func(modulo string) map[string]any {
		return map[string]any{"modulo": modulo, "status": "ATIVA", "criadaEm": 1}
	}
	return []semente{
		// ---- financeiro ----
		movida("financeiro",
			conta("LANC#2026-12-10#c1", "obra", "contraparte", nomes, ids, map[string]any{
				"GSI1PK": pkDe("OBRA", "o1"), "GSI1SK": "LANC#2026-12-10#c1",
				"GSI2PK": pkDe("CONTRAPARTE", "p1"), "GSI2SK": "LANC#2026-12-10#c1", "GSI4SK": "LANC#2026-12-10#c1"}),
			conta("CONTA#2026-12-10#c1", "centroDeCusto", "fornecedorOuCliente", nomes, ids, map[string]any{
				"GSI1PK": pkDe("CENTRO", "o1"), "GSI1SK": "CONTA#2026-12-10#c1",
				"GSI2PK": pkDe("FORNECEDORCLIENTE", "p1"), "GSI2SK": "CONTA#2026-12-10#c1", "GSI4SK": "CONTA#2026-12-10#c1"})),
		movida("financeiro", map[string]any{"PK": pk, "SK": "LANCID#c1", "onde": "LANC#2026-12-10#c1"},
			map[string]any{"PK": pk, "SK": "CONTAID#c1", "onde": "CONTA#2026-12-10#c1"}),
		movida("financeiro", map[string]any{"PK": pk, "SK": "SEQ#LANC", "ultimo": 7},
			map[string]any{"PK": pk, "SK": "SEQ#CONTA", "ultimo": 7}),
		movida("financeiro", map[string]any{"PK": pk, "SK": "CONTRATOLANC#ct1", "ids": []string{"c1"}},
			map[string]any{"PK": pk, "SK": "CONTRATOCONTA#ct1", "ids": []string{"c1"}}),
		movida("financeiro", map[string]any{"PK": pk, "SK": "OBRA#o1", "id": "o1", "nome": "Obra Norte", "tipo": "OBRA"},
			map[string]any{"PK": pk, "SK": "CENTRO#o1", "id": "o1", "nome": "Obra Norte", "tipo": "OBRA"}),
		movida("financeiro", map[string]any{"PK": pk, "SK": "OBRANOME#obra norte", "id": "o1"},
			map[string]any{"PK": pk, "SK": "CENTRONOME#obra norte", "id": "o1"}),
		movida("financeiro", map[string]any{"PK": pk, "SK": "CONTRAPARTE#p1", "id": "p1", "nome": "Fornecedor X"},
			map[string]any{"PK": pk, "SK": "FORNECEDORCLIENTE#p1", "id": "p1", "nome": "Fornecedor X"}),
		movida("financeiro", map[string]any{"PK": pk, "SK": "CONTRAPARTENOME#fornecedor x", "id": "p1"},
			map[string]any{"PK": pk, "SK": "FORNECEDORCLIENTENOME#fornecedor x", "id": "p1"}),
		movida("financeiro", resumo("RESUMO#OBRA#o1", map[string]any{"despesasPendentes": 1250}),
			resumo("RESUMO#CENTRO#o1", map[string]any{"despesasPendentes": 1250})),
		movida("financeiro", resumo("RESUMO#OBRA#o1#CAT#k1", map[string]any{"pendente": 1250, "categoriaId": "k1"}),
			resumo("RESUMO#CENTRO#o1#CAT#k1", map[string]any{"pendente": 1250, "categoriaId": "k1"})),
		movida("financeiro", resumo("RESUMO#CONTRAPARTE#p1", map[string]any{"despesasPendentes": 1250}),
			resumo("RESUMO#FORNECEDORCLIENTE#p1", map[string]any{"despesasPendentes": 1250})),
		movida("financeiro", resumo("RESUMO#CONTA#b1", map[string]any{"entradas": 10, "saidas": 3}),
			resumo("RESUMO#CONTABANCARIA#b1", map[string]any{"entradas": 10, "saidas": 3})),
		{tabela: "financeiro", antigo: regra("obra", "contraparte", pkDe("OBRA", "o1"), pkDe("CONTRAPARTE", "p1")),
			novo: regra("centroDeCusto", "fornecedorOuCliente", pkDe("CENTRO", "o1"), pkDe("FORNECEDORCLIENTE", "p1"))},
		{tabela: "financeiro",
			antigo: map[string]any{"PK": pk, "SK": "ORCAMENTO#o1", "obraId": "o1", "atualizadoEm": 1,
				"itens": []any{map[string]any{"categoriaId": "k1", "categoria": "Material", "valor": 5000}}},
			novo: map[string]any{"PK": pk, "SK": "ORCAMENTO#o1", "centroDeCustoId": "o1", "atualizadoEm": 1,
				"itens": []any{map[string]any{"categoriaId": "k1", "categoria": "Material", "valor": 5000}}}},
		{tabela: "financeiro",
			antigo: map[string]any{"PK": pk, "SK": "ANEXO#c1#a1", "id": "a1", "lancamentoId": "c1", "nomeArquivo": "nota.pdf",
				"tipoConteudo": "application/pdf", "tamanho": 10, "sha256": "ab", "criadoEm": 1},
			novo: map[string]any{"PK": pk, "SK": "ANEXO#c1#a1", "id": "a1", "contaId": "c1", "nomeArquivo": "nota.pdf",
				"tipoConteudo": "application/pdf", "tamanho": 10, "sha256": "ab", "criadoEm": 1}},
		igual("financeiro", map[string]any{"PK": pk, "SK": "CONTABANCARIA#b1", "id": "b1", "nome": "Banco"}),
		igual("financeiro", map[string]any{"PK": pk, "SK": "AVISO#u1", "usuarioId": "u1", "GSI5PK": "FINANCEIRO#AVISOS",
			"GSI5SK": e.String() + "#u1"}),

		// ---- contratos ----
		{tabela: "contratos", antigo: map[string]any{"PK": pk, "SK": "CONTRATO#ct1", "id": "ct1", "obraId": "o1"},
			novo: map[string]any{"PK": pk, "SK": "CONTRATO#ct1", "id": "ct1", "centroDeCustoId": "o1"}},

		// ---- licenças ----
		{tabela: "licencas",
			antigo: map[string]any{"PK": pk, "SK": "CONTRATACAO", "versao": 2, "planoId": "pl1", "GSI1PK": "PLANO#pl1",
				"GSI1SK": e.String(), "licencas": map[string]any{"GESTAO_FINANCEIRA": licenca("GESTAO_FINANCEIRA"),
					"LEADS": licenca("LEADS"), "COGNITIVO": licenca("COGNITIVO"), "CONTRATOS": licenca("CONTRATOS")}},
			novo: map[string]any{"PK": pk, "SK": "CONTRATACAO", "versao": 2, "planoId": "pl1", "GSI1PK": "PLANO#pl1",
				"GSI1SK": e.String(), "licencas": map[string]any{"FINANCEIRO": licenca("FINANCEIRO"),
					"COMERCIAL": licenca("COMERCIAL"), "LIA": licenca("LIA"), "CONTRATOS": licenca("CONTRATOS")}}},
		{tabela: "licencas",
			antigo: map[string]any{"PK": "PLANOS", "SK": "PLANO#pl1", "id": "pl1", "codigo": "BASICO", "nome": "Básico",
				"modulos": []string{"GESTAO_FINANCEIRA", "CONTRATOS", "COGNITIVO"}, "ativo": true, "padrao": true, "versao": 0},
			novo: map[string]any{"PK": "PLANOS", "SK": "PLANO#pl1", "id": "pl1", "codigo": "BASICO", "nome": "Básico",
				"modulos": []string{"FINANCEIRO", "CONTRATOS", "LIA"}, "ativo": true, "padrao": true, "versao": 0}},
		movida("licencas", map[string]any{"PK": "MODULOS_DESLIGADOS", "SK": "LEADS", "codigo": "LEADS", "desligadoEm": 1},
			map[string]any{"PK": "MODULOS_DESLIGADOS", "SK": "COMERCIAL", "codigo": "COMERCIAL", "desligadoEm": 1}),
		igual("licencas", map[string]any{"PK": "PLANOS", "SK": "CODIGO#BASICO", "id": "pl1"}),

		// ---- plataforma ----
		{tabela: "plataforma",
			antigo: usuario([]string{"CONTRATOS_VISUALIZAR", "GESTAO_FINANCEIRA_EDITAR", "GESTAO_FINANCEIRA_VISUALIZAR",
				"LEADS_VISUALIZAR", "COGNITIVO_VISUALIZAR"}, 3),
			novo: usuario([]string{"COMERCIAL_VISUALIZAR", "CONTRATOS_VISUALIZAR", "FINANCEIRO_EDITAR",
				"FINANCEIRO_VISUALIZAR", "LIA_VISUALIZAR"}, 4)},
		igual("plataforma", map[string]any{"PK": "USUARIO#op", "SK": "META", "id": "op", "tipo": "OPERADOR",
			"acessos": []string{"OPERACAO_EDITAR", "OPERACAO_VISUALIZAR"}, "versao": 1}),

		// ---- auditoria ----
		{tabela: "auditoria",
			antigo: trilha("REG#1", "gestaofinanceira", "lancamento", "c1", []string{"contraparteId", "descricao", "obraId", "obraNome"},
				`{"contraparteId":[null,"p1"],"descricao":["a","b \u003c c"],"obraId":[null,"o1"],"obraNome":[null,"Obra Norte"]}`),
			novo: trilha("REG#1", "financeiro", "conta", "c1", []string{"centroDeCustoId", "centroDeCustoNome", "descricao", "fornecedorOuClienteId"},
				`{"centroDeCustoId":[null,"o1"],"centroDeCustoNome":[null,"Obra Norte"],"descricao":["a","b \u003c c"],"fornecedorOuClienteId":[null,"p1"]}`)},
		{tabela: "auditoria",
			antigo: trilha("REG#2", "gestaofinanceira", "lancamento_recorrente", "r1", []string{"valor"}, `{"valor":[1,2.5]}`),
			novo:   trilha("REG#2", "financeiro", "conta_recorrente", "r1", []string{"valor"}, `{"valor":[1,2.5]}`)},
		{tabela: "auditoria",
			antigo: trilha("REG#3", "gestaofinanceira", "obra", "o1", []string{"nome"}, `{"nome":["A","B"]}`),
			novo:   trilha("REG#3", "financeiro", "centro_de_custo", "o1", []string{"nome"}, `{"nome":["A","B"]}`)},
		{tabela: "auditoria",
			antigo: trilha("REG#4", "gestaofinanceira", "contraparte", "p1", []string{"nome"}, `{"nome":["A","B"]}`),
			novo:   trilha("REG#4", "financeiro", "fornecedor_ou_cliente", "p1", []string{"nome"}, `{"nome":["A","B"]}`)},
		{tabela: "auditoria",
			antigo: trilha("REG#5", "gestaofinanceira", "anexo", "a1", []string{"lancamentoId"}, `{"lancamentoId":[null,"c1"]}`),
			novo:   trilha("REG#5", "financeiro", "anexo", "a1", []string{"contaId"}, `{"contaId":[null,"c1"]}`)},
		{tabela: "auditoria",
			antigo: trilha("REG#6", "leads", "lead", "l1", []string{"etapa"}, `{"etapa":["NOVO","CONTATO"]}`),
			novo:   trilha("REG#6", "comercial", "lead", "l1", []string{"etapa"}, `{"etapa":["NOVO","CONTATO"]}`)},
		{tabela: "auditoria",
			antigo: trilha("REG#7", "contratolicenca", "licenca", "GESTAO_FINANCEIRA", []string{"modulo", "status"},
				`{"modulo":[null,"GESTAO_FINANCEIRA"],"status":[null,"ATIVA"]}`),
			novo: trilha("REG#7", "contratolicenca", "licenca", "FINANCEIRO", []string{"modulo", "status"},
				`{"modulo":[null,"FINANCEIRO"],"status":[null,"ATIVA"]}`)},
		{tabela: "auditoria",
			antigo: trilha("REG#8", "identidadeacesso", "usuario", "u1", []string{"acessos"},
				`{"acessos":["CONTRATOS_VISUALIZAR","CONTRATOS_VISUALIZAR,GESTAO_FINANCEIRA_EDITAR,GESTAO_FINANCEIRA_VISUALIZAR,LEADS_VISUALIZAR"]}`),
			novo: trilha("REG#8", "identidadeacesso", "usuario", "u1", []string{"acessos"},
				`{"acessos":["CONTRATOS_VISUALIZAR","COMERCIAL_VISUALIZAR,CONTRATOS_VISUALIZAR,FINANCEIRO_EDITAR,FINANCEIRO_VISUALIZAR"]}`)},
		{tabela: "auditoria",
			antigo: trilha("REG#9", "contratos", "contrato", "ct1", []string{"obraId"}, `{"obraId":["o1",null]}`),
			novo:   trilha("REG#9", "contratos", "contrato", "ct1", []string{"centroDeCustoId"}, `{"centroDeCustoId":["o1",null]}`)},
		igual("auditoria", trilha("REG#10", "empresa", "empresa", e.String(), []string{"situacao"}, `{"situacao":["ATIVA","INATIVA"]}`)),

		// ---- operação ----
		movida("operacao",
			map[string]any{"PK": "REQMIN#2026-12-09T10", "SK": "2026-12-09T10:01#GESTAO_FINANCEIRA", "modulo": "GESTAO_FINANCEIRA", "total": 3},
			map[string]any{"PK": "REQMIN#2026-12-09T10", "SK": "2026-12-09T10:01#FINANCEIRO", "modulo": "FINANCEIRO", "total": 3}),
		movida("operacao",
			map[string]any{"PK": "REQHORA#2026-12-09", "SK": "2026-12-09T10#LEADS", "modulo": "LEADS", "total": 3},
			map[string]any{"PK": "REQHORA#2026-12-09", "SK": "2026-12-09T10#COMERCIAL", "modulo": "COMERCIAL", "total": 3}),
		movida("operacao",
			map[string]any{"PK": "REQDIA#2026-12", "SK": "2026-12-09#COGNITIVO", "modulo": "COGNITIVO", "total": 3},
			map[string]any{"PK": "REQDIA#2026-12", "SK": "2026-12-09#LIA", "modulo": "LIA", "total": 3}),
		movida("operacao",
			map[string]any{"PK": pk, "SK": "ERRODIA#2026-12-09#GESTAO_FINANCEIRA", "dia": "2026-12-09", "modulo": "GESTAO_FINANCEIRA", "quantidade": 2},
			map[string]any{"PK": pk, "SK": "ERRODIA#2026-12-09#FINANCEIRO", "dia": "2026-12-09", "modulo": "FINANCEIRO", "quantidade": 2}),
		{tabela: "operacao",
			antigo: map[string]any{"PK": "REQEND#2026-12-09", "SK": "2026-12-09T10#GET#/gestao-financeira/contas", "modulo": "GESTAO_FINANCEIRA", "rota": "/gestao-financeira/contas"},
			novo:   map[string]any{"PK": "REQEND#2026-12-09", "SK": "2026-12-09T10#GET#/gestao-financeira/contas", "modulo": "FINANCEIRO", "rota": "/gestao-financeira/contas"}},
		{tabela: "operacao",
			antigo: map[string]any{"PK": "ERRO#g1", "SK": "ERRO", "modulo": "LEADS", "GSI1PK": "ERROS", "GSI1SK": "g1"},
			novo:   map[string]any{"PK": "ERRO#g1", "SK": "ERRO", "modulo": "COMERCIAL", "GSI1PK": "ERROS", "GSI1SK": "g1"}},
		igual("operacao", map[string]any{"PK": "REQMIN#2026-12-09T10", "SK": "2026-12-09T10:01#PLATAFORMA", "modulo": "PLATAFORMA"}),

		// ---- fila (comum) ----
		{tabela: "comum", antigo: fila("FINANCEIRO.OBRA_RENOMEADA"), novo: fila("FINANCEIRO.CENTRO_DE_CUSTO_RENOMEADO")},
		{tabela: "comum",
			antigo: map[string]any{"PK": "FILA#f2", "SK": "FILA", "tipo": "FINANCEIRO.CONTRAPARTE_RENOMEADA"},
			novo:   map[string]any{"PK": "FILA#f2", "SK": "FILA", "tipo": "FINANCEIRO.FORNECEDOR_OU_CLIENTE_RENOMEADO"}},
		igual("comum", map[string]any{"PK": "FILA#f3", "SK": "FILA", "tipo": "FINANCEIRO.CATEGORIA_RENOMEADA"}),

		// ---- leads → comercial, cognitivo → lia (a antiga fica) ----
		{tabela: "leads", tabelaDoNovo: "comercial",
			antigo: map[string]any{"PK": pk, "SK": "LEAD#l1", "cnpj": "11444777000161", "etapa": "NOVO"},
			novo:   map[string]any{"PK": pk, "SK": "LEAD#l1", "cnpj": "11444777000161", "etapa": "NOVO"}},
		{tabela: "cognitivo", tabelaDoNovo: "lia",
			antigo: map[string]any{"PK": "COGNITIVO_TETO#2026-12-09", "SK": "COGNITIVO_TETO", "pedidos": 5, "expiraEm": 1765411200},
			novo:   map[string]any{"PK": "LIA_TETO#2026-12-09", "SK": "LIA_TETO", "pedidos": 5, "expiraEm": 1765411200}},
		{tabela: "cognitivo", tabelaDoNovo: "lia",
			antigo: map[string]any{"PK": pk, "SK": "USO#2026-12-09", "pedidos": 2, "GSI1PK": "USO", "GSI1SK": "2026-12-09#" + e.String()},
			novo:   map[string]any{"PK": pk, "SK": "USO#2026-12-09", "pedidos": 2, "GSI1PK": "USO", "GSI1SK": "2026-12-09#" + e.String()}},
	}
}

func TestRenomearCadaTipoDeItem(t *testing.T) {
	c := dynamotest.Cliente(t, tabelasAntigas...)
	ctx := context.Background()
	lista := sementes()
	for _, x := range lista {
		gravar(t, c, x.tabela, x.antigo)
	}
	antes := fotografar(t, c)
	args := []string{"-endpoint", aws.ToString(c.API.Options().BaseEndpoint), "-prefixo", c.Tabela("")}

	// --seco: só conta, nada muda (nem as tabelas novas nascem)
	var saida bytes.Buffer
	if err := rodar(ctx, append([]string{"--seco"}, args...), &saida); err != nil {
		t.Fatalf("--seco: %v\n%s", err, saida.String())
	}
	esperadas := 0
	for _, x := range lista {
		if !x.naoMudaNenhum {
			esperadas++
		}
	}
	if !strings.Contains(saida.String(), "SIMULAÇÃO") ||
		!strings.Contains(saida.String(), fmt.Sprintf("total: %d itens a gravar, 0 conflito(s)", esperadas)) {
		t.Fatalf("resumo do --seco:\n%s", saida.String())
	}
	for _, trecho := range []string{"financeiro: 15 itens a gravar (12 com chave nova)", "SK LANC# → CONTA#", "atributo obraId → centroDeCustoId",
		"leads → comercial: 1 itens a gravar", "cognitivo → lia: 2 itens a gravar", "teto do dia COGNITIVO_TETO → LIA_TETO",
		"operacao: 6 itens a gravar (4 com chave nova)", "mensagem FINANCEIRO.OBRA_RENOMEADA → FINANCEIRO.CENTRO_DE_CUSTO_RENOMEADO"} {
		if !strings.Contains(saida.String(), trecho) {
			t.Errorf("faltou %q no resumo:\n%s", trecho, saida.String())
		}
	}
	if depois := fotografar(t, c); !igualFoto(antes, depois) {
		t.Fatal("o --seco gravou")
	}

	// de verdade
	saida.Reset()
	if err := rodar(ctx, args, &saida); err != nil {
		t.Fatalf("renomear: %v\n%s", err, saida.String())
	}
	if !strings.Contains(saida.String(), fmt.Sprintf("total: %d itens gravados, 0 conflito(s)", esperadas)) {
		t.Fatalf("resumo:\n%s", saida.String())
	}
	esperado := map[string]map[string]map[string]any{}
	por := func(tabela string) map[string]map[string]any {
		if esperado[tabela] == nil {
			esperado[tabela] = map[string]map[string]any{}
		}
		return esperado[tabela]
	}
	for _, x := range lista {
		destino := x.tabela
		if x.tabelaDoNovo != "" {
			destino = x.tabelaDoNovo
			por(x.tabela)[chaveDeTexto(x.antigo)] = normalizar(t, x.antigo) // a antiga fica
		}
		por(destino)[chaveDeTexto(x.novo)] = normalizar(t, x.novo)
	}
	conferirFoto(t, esperado, fotografar(t, c))

	// de novo: nada a fazer
	r, err := Renomear(ctx, c, false)
	if err != nil || r.Mudancas() != 0 || len(r.Conflitos) != 0 {
		t.Fatalf("segunda vez: %v %+v", err, r)
	}
	if r.Tabela("leads → comercial").JaCopiados != 1 || r.Tabela("cognitivo → lia").JaCopiados != 2 {
		t.Errorf("já copiados: %+v %+v", r.Tabela("leads → comercial"), r.Tabela("cognitivo → lia"))
	}
	conferirFoto(t, esperado, fotografar(t, c))
}

// Os dois formatos ao mesmo tempo: nada é sobrescrito, o conflito sai no resumo, o resto migra e o comando termina com
// erro.
func TestRenomearNaoSobrescreveEMostraOConflito(t *testing.T) {
	c := dynamotest.Cliente(t, tabelasAntigas...)
	ctx := context.Background()
	_, pk := empresaDoTeste()
	velho := map[string]any{"PK": pk, "SK": "LANC#2026-12-10#c1", "id": "c1", "descricao": "velho"}
	novo := map[string]any{"PK": pk, "SK": "CONTA#2026-12-10#c1", "id": "c1", "descricao": "novo"}
	dois := map[string]any{"PK": pk, "SK": "ORCAMENTO#o1", "obraId": "o1", "centroDeCustoId": "o2"}
	outro := map[string]any{"PK": pk, "SK": "SEQ#LANC", "ultimo": 3}
	for _, it := range []map[string]any{velho, novo, dois, outro} {
		gravar(t, c, "financeiro", it)
	}
	gravar(t, c, "cognitivo", map[string]any{"PK": "COGNITIVO_TETO#2026-12-09", "SK": "COGNITIVO_TETO", "pedidos": 5})
	if err := c.GarantirTabelas(ctx, tabelaLia); err != nil {
		t.Fatal(err)
	}
	gravar(t, c, "lia", map[string]any{"PK": "LIA_TETO#2026-12-09", "SK": "LIA_TETO", "pedidos": 9})

	var saida bytes.Buffer
	err := rodar(ctx, []string{"-endpoint", aws.ToString(c.API.Options().BaseEndpoint), "-prefixo", c.Tabela("")}, &saida)
	if err == nil || !strings.Contains(err.Error(), "3 conflito(s)") {
		t.Fatalf("erro: %v\n%s", err, saida.String())
	}
	for _, trecho := range []string{"o item novo " + pk + " / CONTA#2026-12-10#c1 já existe", "tem obraId e centroDeCustoId ao mesmo tempo",
		"já existe diferente em lia"} {
		if !strings.Contains(saida.String(), trecho) {
			t.Errorf("faltou %q:\n%s", trecho, saida.String())
		}
	}
	foto := fotografar(t, c)
	financeiro := foto["financeiro"]
	if len(financeiro) != 4 || financeiro[chaveDeTexto(velho)]["descricao"] != "velho" ||
		financeiro[chaveDeTexto(novo)]["descricao"] != "novo" || financeiro[chaveDeTexto(dois)]["obraId"] != "o1" {
		t.Errorf("financeiro mexido: %+v", financeiro)
	}
	if _, ok := financeiro[pk+" / SEQ#CONTA"]; !ok {
		t.Errorf("o resto não migrou: %+v", financeiro)
	}
	if foto["lia"]["LIA_TETO#2026-12-09 / LIA_TETO"]["pedidos"] != 9.0 {
		t.Errorf("lia sobrescrita: %+v", foto["lia"])
	}
}

func TestCodigos(t *testing.T) {
	for de, para := range map[string]string{
		"GESTAO_FINANCEIRA": "FINANCEIRO", "GESTAO_FINANCEIRA_EDITAR": "FINANCEIRO_EDITAR", "LEADS_VISUALIZAR": "COMERCIAL_VISUALIZAR",
		"COGNITIVO": "LIA", "COGNITIVO_TETO": "LIA_TETO", "CONTRATOS_EDITAR": "CONTRATOS_EDITAR", "FINANCEIRO": "FINANCEIRO",
		"LEADSX": "LEADSX",
	} {
		if got, _ := codigoNovo(de); got != para {
			t.Errorf("codigoNovo(%s) = %s, esperado %s", de, got, para)
		}
	}
	for de, para := range map[string]string{"LANC#x": "CONTA#x", "LANCID#x": "CONTAID#x", "CONTABANCARIA#b": "CONTABANCARIA#b",
		"RESUMO#CONTA#b": "RESUMO#CONTABANCARIA#b", "RESUMO#CONTABANCARIA#b": "RESUMO#CONTABANCARIA#b",
		"CENTRONOME#a": "CENTRONOME#a", "OBRANOME#a": "CENTRONOME#a", "CONTA#x": "CONTA#x", "ORCAMENTO#o": "ORCAMENTO#o"} {
		if got, _ := skNova(de); got != para {
			t.Errorf("skNova(%s) = %s, esperado %s", de, got, para)
		}
	}
}

// ---- apoio ----

func gravar(t *testing.T, c *dynamo.Cliente, tabela string, it map[string]any) {
	t.Helper()
	av, err := attributevalue.MarshalMap(it)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.API.PutItem(context.Background(), &dynamodb.PutItemInput{TableName: aws.String(c.Tabela(tabela)), Item: av}); err != nil {
		t.Fatal(err)
	}
}

func chaveDeTexto(it map[string]any) string {
	return fmt.Sprint(it["PK"]) + " / " + fmt.Sprint(it["SK"])
}

// normalizar passa o item pelo DynamoDB JSON e volta (números viram float64, []string vira []any).
func normalizar(t *testing.T, it map[string]any) map[string]any {
	t.Helper()
	av, err := attributevalue.MarshalMap(it)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := attributevalue.UnmarshalMap(av, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

type foto = map[string]map[string]map[string]any

// fotografar lê todas as tabelas do teste (nome curto → chave → item).
func fotografar(t *testing.T, c *dynamo.Cliente) foto {
	t.Helper()
	ctx := context.Background()
	f := foto{}
	nomes, err := c.API.ListTables(ctx, &dynamodb.ListTablesInput{})
	if err != nil {
		t.Fatal(err)
	}
	for _, nome := range nomes.TableNames {
		curto, ok := strings.CutPrefix(nome, c.Tabela(""))
		if !ok {
			continue
		}
		itens := map[string]map[string]any{}
		p := dynamodb.NewScanPaginator(c.API, &dynamodb.ScanInput{TableName: aws.String(nome), ConsistentRead: aws.Bool(true)})
		for p.HasMorePages() {
			pagina, err := p.NextPage(ctx)
			if err != nil {
				t.Fatal(err)
			}
			for _, av := range pagina.Items {
				var m map[string]any
				if err := attributevalue.UnmarshalMap(av, &m); err != nil {
					t.Fatal(err)
				}
				itens[chaveDeTexto(m)] = m
			}
		}
		f[curto] = itens
	}
	return f
}

func igualFoto(a, b foto) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

// conferirFoto exige exatamente os itens esperados em cada tabela (tabela sem item esperado: vazia ou ausente).
func conferirFoto(t *testing.T, esperado, obtido foto) {
	t.Helper()
	nomes := map[string]bool{}
	for n := range esperado {
		nomes[n] = true
	}
	for n := range obtido {
		nomes[n] = true
	}
	for n := range nomes {
		e, o := esperado[n], obtido[n]
		chaves := map[string]bool{}
		for k := range e {
			chaves[k] = true
		}
		for k := range o {
			chaves[k] = true
		}
		lista := make([]string, 0, len(chaves))
		for k := range chaves {
			lista = append(lista, k)
		}
		slices.Sort(lista)
		for _, k := range lista {
			je, _ := json.Marshal(e[k])
			jo, _ := json.Marshal(o[k])
			if !bytes.Equal(je, jo) {
				t.Errorf("%s %s:\n obtido   %s\n esperado %s", n, k, jo, je)
			}
		}
	}
}
