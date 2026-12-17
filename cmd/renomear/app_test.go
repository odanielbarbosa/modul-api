package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/atividade"
	"github.com/odanielbarbosa/modul-api/internal/auditoria"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/financeiro"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"

	"github.com/odanielbarbosa/modul-api/internal/licencas"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

// De ponta a ponta: a API de hoje grava os dados (cadastro, centro de custo, fornecedor, conta bancária, contas pagas e
// pendentes, regra recorrente, orçamento, renomeações na fila, trilha de auditoria), o teste os volta para o formato
// antigo (rebaixar, o inverso de cada troca), o renomear os traz de volta e o resultado tem de ser EXATAMENTE o que a
// API gravou; depois as telas leem os dados migrados.
func TestRenomearDevolveOQueAAPIGrava(t *testing.T) {
	r := relogio.NovoFixo(time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC))
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	cliente := dynamotest.Cliente(t, app.Tabelas(&plataforma.Modulo{}, &licencas.Modulo{}, &financeiro.Modulo{},
		&auditoria.Modulo{}, &atividade.Modulo{})...)
	ctx := context.Background()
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

	chamar := func(metodo, caminho, token, corpo string, esperado int) map[string]any {
		t.Helper()
		req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
		req.RemoteAddr = "203.0.113.7:5000"
		if corpo != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if metodo != http.MethodGet {
			req.Header.Set("Idempotency-Key", uuid.NewString())
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != esperado {
			t.Fatalf("%s %s: %d, esperado %d: %s", metodo, caminho, rec.Code, esperado, rec.Body.String())
		}
		var m map[string]any
		if strings.HasPrefix(strings.TrimSpace(rec.Body.String()), "[") {
			var lista []any
			_ = json.Unmarshal(rec.Body.Bytes(), &lista)
			return map[string]any{"lista": lista}
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return m
	}

	// ---- a API de hoje grava ----
	cad := chamar(http.MethodPost, "/cadastro", "", `{"empresa":{"razaoSocial":"Construtora Alfa","cnpj":"11444777000161"},`+
		`"email":"ana@alfa.com.br","nome":"Ana Gestora","senha":"senha-forte-123","versaoDosTermos":"2026-12-01"}`, http.StatusCreated)
	token := cad["token"].(string)
	id := func(m map[string]any) string { return m["id"].(string) }
	centro := id(chamar(http.MethodPost, "/financeiro/centros-de-custo", token, `{"nome":"Obra Norte"}`, http.StatusCreated))
	fornecedor := id(chamar(http.MethodPost, "/financeiro/fornecedores-e-clientes", token,
		`{"nome":"Fornecedor X","tipo":"FORNECEDOR"}`, http.StatusCreated))
	banco := id(chamar(http.MethodPost, "/financeiro/contas-bancarias", token, `{"nome":"Banco"}`, http.StatusCreated))
	ligada := `"centroDeCustoId":"` + centro + `","fornecedorOuClienteId":"` + fornecedor + `"`
	paga := id(chamar(http.MethodPost, "/financeiro/contas", token, `{"tipo":"DESPESA","valor":100,"descricao":"Cimento",`+
		`"categoria":"Material","dataVencimento":"2026-12-05",`+ligada+`}`, http.StatusCreated))
	chamar(http.MethodPost, "/financeiro/contas/"+paga+"/pagar", token, `{"contaBancariaId":"`+banco+`"}`, http.StatusOK)
	chamar(http.MethodPost, "/financeiro/contas", token, `{"tipo":"RECEITA","valor":300,"descricao":"Medição",`+
		`"categoria":"Vendas","dataVencimento":"2026-12-20",`+ligada+`}`, http.StatusCreated)
	chamar(http.MethodPost, "/financeiro/contas-recorrentes", token, `{"tipo":"DESPESA","valor":50,"descricao":"Aluguel",`+
		`"categoria":"Material","periodicidade":"MENSAL","dataBase":"2026-01-10","vigenciaInicio":"2026-01-01",`+ligada+`}`,
		http.StatusCreated)
	chamar(http.MethodPut, "/financeiro/centros-de-custo/"+centro+"/orcamento", token,
		`{"itens":[{"categoria":"Material","valor":500}]}`, http.StatusOK)
	chamar(http.MethodPut, "/financeiro/centros-de-custo/"+centro, token, `{"nome":"Obra Sul","versao":0}`, http.StatusOK)
	chamar(http.MethodPut, "/financeiro/fornecedores-e-clientes/"+fornecedor, token,
		`{"nome":"Fornecedor Y","tipo":"FORNECEDOR","versao":0}`, http.StatusOK)

	gravado := fotografar(t, cliente)
	if n := len(gravado["financeiro"]); n < 20 {
		t.Fatalf("poucos itens no financeiro: %d", n)
	}

	// ---- volta ao formato antigo e migra ----
	rebaixar(t, cliente)
	antigo := fotografar(t, cliente)
	if igualFoto(gravado, antigo) {
		t.Fatal("o rebaixar não mudou nada")
	}
	for _, tabela := range []string{"financeiro", "licencas", "plataforma", "auditoria", "comum"} {
		if igualFoto(foto{"x": gravado[tabela]}, foto{"x": antigo[tabela]}) {
			t.Errorf("o rebaixar não mexeu na tabela %s", tabela)
		}
	}
	res, err := Renomear(ctx, cliente, false)
	if err != nil || len(res.Conflitos) != 0 {
		t.Fatalf("renomear: %v %+v", err, res.Conflitos)
	}
	conferirFoto(t, gravado, fotografar(t, cliente))
	if res, err := Renomear(ctx, cliente, false); err != nil || res.Mudancas() != 0 {
		t.Fatalf("segunda vez: %v %d", err, res.Mudancas())
	}

	// ---- a API de hoje lê o que foi migrado ----
	// (o rebaixar desceu a versão do cadastro e o renomear a subiu: o token de antes vale; um login novo também)
	login := chamar(http.MethodPost, "/auth/login", "", `{"email":"ana@alfa.com.br","senha":"senha-forte-123"}`, http.StatusOK)
	token = login["token"].(string)

	contas := chamar(http.MethodGet, "/financeiro/contas?centroDeCustoId="+centro, token, "", http.StatusOK)
	gravadas := 0
	for _, x := range contas["itens"].([]any) {
		c := x.(map[string]any)
		if c["centroDeCustoNome"] != "Obra Norte" || c["fornecedorOuClienteId"] != fornecedor {
			t.Errorf("conta migrada: %+v", c)
		}
		if c["recorrente"] == false {
			gravadas++
		}
	}
	if gravadas != 2 {
		t.Fatalf("contas do centro de custo: %s", jsonDe(contas))
	}
	resumo := chamar(http.MethodGet, "/financeiro/centros-de-custo/"+centro+"/resumo", token, "", http.StatusOK)
	if resumo["despesasPagas"] != 100.0 || resumo["receitasPendentes"] != 300.0 || resumo["quantidadeDeContas"] != 2.0 {
		t.Errorf("resumo do centro de custo: %+v", resumo)
	}
	orcamento := chamar(http.MethodGet, "/financeiro/centros-de-custo/"+centro+"/orcamento", token, "", http.StatusOK)
	if orcamento["totalOrcado"] != 500.0 || orcamento["totalPago"] != 100.0 {
		t.Errorf("orçamento: %+v", orcamento)
	}
	doFornecedor := chamar(http.MethodGet, "/financeiro/fornecedores-e-clientes/"+fornecedor, token, "", http.StatusOK)
	if doFornecedor["despesasPagas"] != 100.0 || doFornecedor["quantidadeDeContas"] != 2.0 {
		t.Errorf("fornecedor ou cliente: %+v", doFornecedor)
	}
	conta := chamar(http.MethodGet, "/financeiro/contas-bancarias/"+banco, token, "", http.StatusOK)
	if conta["saldoAtual"] != -100.0 && conta["saldo"] != -100.0 {
		t.Errorf("conta bancária: %+v", conta)
	}
	// a próxima conta continua a numeração (SEQ#CONTA) e o nome único segue valendo (CENTRONOME#)
	nova := chamar(http.MethodPost, "/financeiro/contas", token, `{"tipo":"DESPESA","valor":1,"descricao":"x",`+
		`"categoria":"Material","dataVencimento":"2026-12-21"}`, http.StatusCreated)
	if nova["numero"] != 3.0 {
		t.Errorf("número da conta nova: %+v", nova)
	}
	chamar(http.MethodPost, "/financeiro/centros-de-custo", token, `{"nome":"obra sul"}`, http.StatusConflict)

	modulos := chamar(http.MethodGet, "/modulos", token, "", http.StatusOK)
	if !strings.Contains(jsonDe(modulos), `"FINANCEIRO"`) || strings.Contains(jsonDe(modulos), "GESTAO_FINANCEIRA") {
		t.Errorf("módulos da empresa: %s", jsonDe(modulos))
	}
	trilha := chamar(http.MethodGet, "/atividade/auditoria?entidade=centro_de_custo&de=2026-12-09&ate=2026-12-09", token, "",
		http.StatusOK)
	if trilha["totalItens"] != 2.0 || !strings.Contains(jsonDe(trilha), `"modulo":"financeiro"`) {
		t.Errorf("trilha do centro de custo: %s", jsonDe(trilha))
	}

	// a fila trata as renomeações migradas (o tipo novo tem tratador)
	if _, err := deps.Fila.ProcessarVencidas(ctx); err != nil {
		t.Fatal(err)
	}
	tratadas := 0
	for _, m := range fotografar(t, cliente)["comum"] {
		tipo, _ := m["tipo"].(string)
		if !strings.HasPrefix(tipo, "FINANCEIRO.") {
			continue // o e-mail de boas-vindas do cadastro não tem tratador aqui
		}
		if m["GSI1PK"] != fila.Concluida {
			t.Errorf("mensagem %s não tratada: %v %v", tipo, m["GSI1PK"], m["ultimoErro"])
		}
		tratadas++
	}
	if tratadas != 2 {
		t.Errorf("mensagens de renomear tratadas: %d", tratadas)
	}
	// e as cópias do nome acompanharam
	contas = chamar(http.MethodGet, "/financeiro/contas?centroDeCustoId="+centro, token, "", http.StatusOK)
	for _, x := range contas["itens"].([]any) {
		if c := x.(map[string]any); c["recorrente"] == false &&
			(c["centroDeCustoNome"] != "Obra Sul" || c["fornecedorOuClienteNome"] != "Fornecedor Y") {
			t.Errorf("nome copiado depois da fila: %+v", c)
		}
	}
}

func jsonDe(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// ---- rebaixar: o inverso de cada troca (o formato de antes de 09/12/2026) ----

func inverter(pares [][2]string) [][2]string {
	inv := make([][2]string, len(pares))
	for i, p := range pares {
		inv[i] = [2]string{p[1], p[0]}
	}
	return inv
}

func trocarPrefixo(v string, pares [][2]string) string {
	for _, p := range pares {
		if resto, ok := strings.CutPrefix(v, p[0]); ok {
			return p[1] + resto
		}
	}
	return v
}

func codigoAntigo(c string) string {
	for _, p := range modulosRenomeados {
		if c == p[1] {
			return p[0]
		}
		if resto, ok := strings.CutPrefix(c, p[1]+"_"); ok {
			return p[0] + "_" + resto
		}
	}
	return c
}

func rebaixar(t *testing.T, c *dynamo.Cliente) {
	t.Helper()
	skAntiga := func(sk string) string {
		if sk == "SEQ#CONTA" {
			return "SEQ#LANC"
		}
		return trocarPrefixo(sk, inverter(prefixosDoFinanceiro))
	}
	attrs := inverter(atributosRenomeados)
	renomear := func(it Item) {
		for _, p := range attrs {
			if v, ok := it[p[0]]; ok {
				delete(it, p[0])
				it[p[1]] = v
			}
		}
	}
	trocarTexto := func(it Item, nome string, f func(string) string) {
		if v, ok := it[nome].(*types.AttributeValueMemberS); ok {
			it[nome] = s(f(v.Value))
		}
	}
	rebaixarTabela(t, c, "financeiro", func(it Item) {
		for _, n := range []string{"SK", "GSI1SK", "GSI2SK", "GSI4SK", "onde"} {
			trocarTexto(it, n, skAntiga)
		}
		trocarTexto(it, "GSI1PK", func(v string) string { return strings.Replace(v, "#CENTRO#", "#OBRA#", 1) })
		trocarTexto(it, "GSI2PK", func(v string) string { return strings.Replace(v, "#FORNECEDORCLIENTE#", "#CONTRAPARTE#", 1) })
		trocarTexto(it, "GSI5SK", func(v string) string {
			e, sk, _ := strings.Cut(v, "#")
			return e + "#" + skAntiga(sk)
		})
		renomear(it)
	})
	rebaixarTabela(t, c, "licencas", func(it Item) {
		if m, ok := it["licencas"].(*types.AttributeValueMemberM); ok {
			novo := Item{}
			for k, v := range m.Value {
				l := copiar(v.(*types.AttributeValueMemberM).Value)
				trocarTexto(l, "modulo", codigoAntigo)
				novo[codigoAntigo(k)] = &types.AttributeValueMemberM{Value: l}
			}
			it["licencas"] = &types.AttributeValueMemberM{Value: novo}
		}
		if l, ok := it["modulos"].(*types.AttributeValueMemberL); ok {
			var novos []types.AttributeValue
			for _, v := range l.Value {
				novos = append(novos, s(codigoAntigo(v.(*types.AttributeValueMemberS).Value)))
			}
			it["modulos"] = &types.AttributeValueMemberL{Value: novos}
		}
	})
	rebaixarTabela(t, c, "plataforma", func(it Item) {
		l, ok := it["acessos"].(*types.AttributeValueMemberL)
		if !ok {
			return
		}
		var acessos []string
		mudou := false
		for _, v := range l.Value {
			a := v.(*types.AttributeValueMemberS).Value
			acessos = append(acessos, codigoAntigo(a))
			mudou = mudou || codigoAntigo(a) != a
		}
		if !mudou {
			return
		}
		slices.Sort(acessos)
		var novos []types.AttributeValue
		for _, a := range acessos {
			novos = append(novos, s(a))
		}
		it["acessos"] = &types.AttributeValueMemberL{Value: novos}
		v, _ := strconv.Atoi(it["versao"].(*types.AttributeValueMemberN).Value)
		it["versao"] = &types.AttributeValueMemberN{Value: strconv.Itoa(v - 1)}
	})
	entidades := map[string]string{}
	for de, para := range entidadesRenomeadas {
		entidades[para] = de
	}
	rebaixarTabela(t, c, "auditoria", func(it Item) {
		if texto(it, "modulo") == "financeiro" {
			it["modulo"] = s("gestaofinanceira")
			if e, ok := entidades[texto(it, "entidade")]; ok {
				it["entidade"] = s(e)
			}
		}
		if texto(it, "entidade") == "licenca" {
			trocarTexto(it, "entidadeId", codigoAntigo)
		}
		if l, ok := it["campos"].(*types.AttributeValueMemberL); ok {
			var campos []string
			for _, v := range l.Value {
				campos = append(campos, trocarPrefixoExato(v.(*types.AttributeValueMemberS).Value, attrs))
			}
			slices.Sort(campos)
			var novos []types.AttributeValue
			for _, x := range campos {
				novos = append(novos, s(x))
			}
			it["campos"] = &types.AttributeValueMemberL{Value: novos}
		}
		trocarTexto(it, "alteracoes", func(bruto string) string {
			var pares map[string]json.RawMessage
			if err := json.Unmarshal([]byte(bruto), &pares); err != nil {
				t.Fatal(err)
			}
			novos := map[string]json.RawMessage{}
			for campo, valor := range pares {
				if campo == "modulo" || campo == "acessos" {
					var par []*string
					if err := json.Unmarshal(valor, &par); err != nil {
						t.Fatal(err)
					}
					for _, v := range par {
						if v == nil || *v == "" {
							continue
						}
						lista := strings.Split(*v, ",")
						for j := range lista {
							lista[j] = codigoAntigo(lista[j])
						}
						slices.Sort(lista)
						*v = strings.Join(lista, ",")
					}
					valor, _ = json.Marshal(par)
				}
				novos[trocarPrefixoExato(campo, attrs)] = valor
			}
			b, err := json.Marshal(novos)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		})
	})
	rebaixarTabela(t, c, "comum", func(it Item) {
		for de, para := range tiposDaFila {
			if texto(it, "tipo") == para {
				it["tipo"] = s(de)
			}
		}
	})
}

func trocarPrefixoExato(v string, pares [][2]string) string {
	for _, p := range pares {
		if v == p[0] {
			return p[1]
		}
	}
	return v
}

// rebaixarTabela regrava cada item pela função (chave nova = apaga o item de antes).
func rebaixarTabela(t *testing.T, c *dynamo.Cliente, nome string, f func(Item)) {
	t.Helper()
	ctx := context.Background()
	tabela := c.Tabela(nome)
	var itens []Item
	p := dynamodb.NewScanPaginator(c.API, &dynamodb.ScanInput{TableName: aws.String(tabela), ConsistentRead: aws.Bool(true)})
	for p.HasMorePages() {
		pagina, err := p.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		itens = append(itens, pagina.Items...)
	}
	for _, antes := range itens {
		depois := copiar(antes)
		f(depois)
		if descreverChave(antes) != descreverChave(depois) {
			if _, err := c.API.DeleteItem(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(tabela), Key: chaveDo(antes)}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.API.PutItem(ctx, &dynamodb.PutItemInput{TableName: aws.String(tabela), Item: depois}); err != nil {
			t.Fatal(err)
		}
	}
}

// ---- os adaptadores do cmd/api ----

type empresasDaPlataforma struct{ p *plataforma.Modulo }

func (e *empresasDaPlataforma) EmpresaAtiva(ctx context.Context, empresa tenant.EmpresaID) (bool, error) {
	return e.p.EmpresaAtiva(ctx, empresa)
}

func (e *empresasDaPlataforma) Titular(ctx context.Context, empresa tenant.EmpresaID) (tenant.EmpresaID, error) {
	return e.p.Titular(ctx, empresa)
}

type licencaDoFinanceiro struct{ l licencasapi.Licencas }

func (a licencaDoFinanceiro) Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error) {
	if ligado, err := a.l.ModuloLigado(ctx, modulo); err != nil || !ligado {
		return false, err
	}
	return a.l.EmpresaTemAcessoAoModulo(ctx, empresa, modulo)
}

type usuariosDaPlataforma struct{ p *plataforma.Modulo }

func (a usuariosDaPlataforma) Buscar(ctx context.Context, e tenant.EmpresaID, id string) (financeiro.Destinatario, bool, error) {
	u, ok, err := a.p.UsuarioNaEmpresa(ctx, e, id)
	if err != nil || !ok {
		return financeiro.Destinatario{}, ok, err
	}
	return financeiro.Destinatario{Email: u.Email, Ativo: u.Situacao == plataforma.UsuarioAtivo, EmpresaID: u.EmpresaID,
		Acessos: u.Acessos}, true, nil
}

type correioPelaFila struct{ f *fila.Fila }

func (c correioPelaFila) Enviar(ctx context.Context, para, assunto, _ string) error {
	return c.f.Publicar(ctx, "EMAIL", map[string]string{"para": para, "assunto": assunto})
}

type usuariosDaAtividade struct{ p *plataforma.Modulo }

func (a usuariosDaAtividade) UsuariosNoLimite(ctx context.Context, empresa tenant.EmpresaID) (int, error) {
	return a.p.UsuariosNoLimite(ctx, empresa)
}

func (a usuariosDaAtividade) UsuariosComUltimoAcesso(ctx context.Context, empresa tenant.EmpresaID) ([]atividade.Usuario, error) {
	usuarios, err := a.p.UsuariosDaEmpresa(ctx, empresa)
	if err != nil {
		return nil, err
	}
	lista := make([]atividade.Usuario, 0, len(usuarios))
	for _, u := range usuarios {
		if id, err := uuid.Parse(u.ID); err == nil {
			lista = append(lista, atividade.Usuario{ID: id, Nome: u.Nome, Email: u.Email, Ativo: u.Situacao == plataforma.UsuarioAtivo})
		}
	}
	return lista, nil
}
