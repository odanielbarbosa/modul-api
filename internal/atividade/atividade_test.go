package atividade

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

// licencasLigadas: todo módulo ligado (o ATIVIDADE não é licenciável).
type licencasLigadas struct{ licencasapi.Licencas }

func (licencasLigadas) ModuloLigado(context.Context, string) (bool, error) { return true, nil }

type usuariosFalsos map[tenant.EmpresaID][]Usuario

func (u usuariosFalsos) UsuariosComUltimoAcesso(_ context.Context, e tenant.EmpresaID) ([]Usuario, error) {
	return append([]Usuario(nil), u[e]...), nil
}

// UsuariosNoLimite: os ativos da empresa e os das outras da conta (contaFalsa).
func (u usuariosFalsos) UsuariosNoLimite(_ context.Context, e tenant.EmpresaID) (int, error) {
	n := contaFalsa[e]
	for _, x := range u[e] {
		if x.Ativo {
			n++
		}
	}
	return n, nil
}

// contaFalsa é quantas pessoas ativas as outras empresas da conta têm.
var contaFalsa = map[tenant.EmpresaID]int{}

type contratadoFalso map[tenant.EmpresaID]licencasapi.PlanoELicencas

func (c contratadoFalso) PlanoELicencas(_ context.Context, e tenant.EmpresaID) (licencasapi.PlanoELicencas, error) {
	return c[e], nil
}

type operacaoFalsa struct {
	falhos  map[tenant.EmpresaID]LoginsFalhos
	erros   map[tenant.EmpresaID][]ErrosDoDia
	pedidos []string
}

func (o *operacaoFalsa) LoginsFalhos(_ context.Context, e tenant.EmpresaID, inicio, fim time.Time, limite int) (LoginsFalhos, error) {
	o.pedidos = append(o.pedidos, inicio.UTC().Format(time.RFC3339)+" "+fim.UTC().Format(time.RFC3339)+" "+
		string(rune('0'+limite/100)))
	return o.falhos[e], nil
}

func (o *operacaoFalsa) ErrosPorDia(_ context.Context, e tenant.EmpresaID, de, ate string) ([]ErrosDoDia, error) {
	o.pedidos = append(o.pedidos, de+" "+ate)
	return o.erros[e], nil
}

type ambiente struct {
	t          *testing.T
	h          http.Handler
	trilha     *trilhaEmMemoria
	relogio    *relogio.Fixo
	emissor    *auth.Emissor
	a, b       tenant.EmpresaID
	adminA     uuid.UUID
	tokA, tokB string
	operador   string
	operacao   *operacaoFalsa
}

func montar(t *testing.T) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)) // 9h em São Paulo
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	cli := dynamotest.Cliente(t, app.Tabelas()...)
	trilha := &trilhaEmMemoria{registros: map[tenant.EmpresaID][]auditoriaapi.RegistroAuditado{}}
	a := &ambiente{t: t, relogio: r, emissor: emissor, trilha: trilha,
		a: tenant.DaRotina(uuid.New()), b: tenant.DaRotina(uuid.New()), adminA: uuid.New(),
		operacao: &operacaoFalsa{falhos: map[tenant.EmpresaID]LoginsFalhos{}, erros: map[tenant.EmpresaID][]ErrosDoDia{}}}
	ontem := r.Agora().Add(-20 * time.Hour)
	limite := 5
	m := Novo(Deps{
		Relogio: r, Licencas: licencasLigadas{}, Auditoria: trilha, Operacao: a.operacao,
		Usuarios: usuariosFalsos{
			a.a: {
				{ID: uuid.New(), Nome: "Nunca", Email: "nunca@a.com", Ativo: true},
				{ID: a.adminA, Nome: "Ana Admin", Email: "ana@a.com", Ativo: true, UltimoAcessoEm: &ontem},
				{ID: uuid.New(), Nome: "Inativo", Email: "ina@a.com", Ativo: false},
			},
		},
		Contratado: contratadoFalso{a.a: {
			Plano: &licencasapi.PlanoResumo{Codigo: "ESSENCIAL", Nome: "Essencial", LimiteDeUsuarios: &limite,
				Modulos: []string{"FINANCEIRO"}},
			Modulos: []licencasapi.ModuloLiberado{{Codigo: "FINANCEIRO", Nome: "Financeiro", DoPlano: true,
				LicencaVigente: true, ValidadeDaLicenca: "2027-01-31"}},
			Licencas: []licencasapi.LicencaDaEmpresa{{Modulo: "FINANCEIRO", Nome: "Financeiro",
				Status: "ATIVA", Validade: "2027-01-31", Vigente: true}},
		}},
	})
	d := app.NovasDeps(cli, r, emissor)
	a.h = app.Handler(d, app.Opcoes{Conferencia: conferenciaVigente{}}, m)
	a.tokA = a.token(a.adminA, a.a.UUID(), AcessoVisualizar)
	a.tokB = a.token(uuid.New(), a.b.UUID(), AcessoVisualizar)
	a.operador = a.token(uuid.New(), uuid.Nil, AcessoVisualizar)
	return a
}

func (a *ambiente) token(usuario, empresa uuid.UUID, acessos ...string) string {
	a.t.Helper()
	tok, err := a.emissor.Emitir(auth.DadosDoToken{UsuarioID: usuario, EmpresaID: empresa, Acessos: acessos})
	if err != nil {
		a.t.Fatal(err)
	}
	return tok.Token
}

func (a *ambiente) get(token, caminho string) (int, map[string]any, string) {
	a.t.Helper()
	req := httptest.NewRequest(http.MethodGet, caminho, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	var corpo map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &corpo)
	return rec.Code, corpo, rec.Body.String()
}

// gravar grava registros na trilha como um módulo faria (na transação dele), feitos pelo dono do token.
func (a *ambiente) gravar(token string, e tenant.EmpresaID, quando time.Time, entidade, id string, acao auditoriaapi.Acao,
	alteracoes map[string]auditoriaapi.Alteracao) {
	a.t.Helper()
	var ctx context.Context
	h := auth.Autenticar(a.emissor, conferenciaVigente{}, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ctx = r.Context()
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	h.ServeHTTP(httptest.NewRecorder(), req)
	a.trilha.gravar(auditoriaapi.DoRequest(ctx, e, quando, "financeiro", entidade, id, acao, alteracoes))
}

// trilhaEmMemoria é a auditoria.Leitura para os testes da tela (o teste de arquitetura não deixa importar o módulo
// auditoria; os filtros e a paginação de verdade, contra o DynamoDB Local, são testados lá e no teste do cmd/api).
type trilhaEmMemoria struct {
	registros map[tenant.EmpresaID][]auditoriaapi.RegistroAuditado
}

func (m *trilhaEmMemoria) gravar(r auditoriaapi.Registro) {
	reg := auditoriaapi.RegistroAuditado{ID: uuid.New(), Quando: r.Quando, UsuarioID: r.UsuarioID, Operador: r.Operador,
		Modulo: r.Modulo, Entidade: r.Entidade, EntidadeID: r.EntidadeID, Acao: r.Acao, Alteracoes: r.Alteracoes,
		RequestID: r.RequestID, Campos: []string{}}
	for c := range r.Alteracoes {
		reg.Campos = append(reg.Campos, c)
	}
	slices.Sort(reg.Campos)
	m.registros[r.Empresa] = append(m.registros[r.Empresa], reg)
}

func (m *trilhaEmMemoria) Listar(_ context.Context, e tenant.EmpresaID, f auditoriaapi.Filtro, pagina, tamanho int,
	decrescente bool) (auditoriaapi.Pagina, error) {
	var lista []auditoriaapi.RegistroAuditado
	for _, r := range m.registros[e] {
		if (f.UsuarioID != uuid.Nil && r.UsuarioID != f.UsuarioID) || (f.Entidade != "" && r.Entidade != f.Entidade) ||
			(f.Acao != "" && r.Acao != f.Acao) || (!f.De.IsZero() && r.Quando.Before(f.De)) ||
			(!f.Ate.IsZero() && !r.Quando.Before(f.Ate)) {
			continue
		}
		r.Alteracoes = nil
		lista = append(lista, r)
	}
	slices.SortFunc(lista, func(x, y auditoriaapi.RegistroAuditado) int {
		if decrescente {
			return y.Quando.Compare(x.Quando)
		}
		return x.Quando.Compare(y.Quando)
	})
	inicio := min(pagina*tamanho, len(lista))
	fim := min(inicio+tamanho, len(lista))
	return auditoriaapi.Pagina{Itens: lista[inicio:fim], TotalItens: int64(len(lista))}, nil
}

func (m *trilhaEmMemoria) Buscar(_ context.Context, e tenant.EmpresaID, id uuid.UUID) (auditoriaapi.RegistroAuditado, bool, error) {
	for _, r := range m.registros[e] {
		if r.ID == id {
			return r, true, nil
		}
	}
	return auditoriaapi.RegistroAuditado{}, false, nil
}

func campo(m map[string]any, caminho ...any) any {
	var v any = m
	for _, p := range caminho {
		switch k := p.(type) {
		case string:
			v = v.(map[string]any)[k]
		case int:
			v = v.([]any)[k]
		}
	}
	return v
}

func TestTrilhaComFiltrosEDetalhe(t *testing.T) {
	a := montar(t)
	agora := a.relogio.Agora()
	a.gravar(a.tokA, a.a, agora.Add(-time.Hour), "conta", "L1", auditoriaapi.Criou,
		auditoriaapi.Criacao(map[string]any{"descricao": "Venda", "valor": 10}))
	a.gravar(a.tokA, a.a, agora.Add(-time.Minute), "conta", "L1", auditoriaapi.Alterou,
		auditoriaapi.Diferenca(map[string]any{"descricao": "Venda", "valor": 10}, map[string]any{"descricao": "Venda grande", "valor": 12}))
	a.gravar("", a.a, agora.Add(-2*time.Hour), "usuario", "U1", auditoriaapi.Criou,
		auditoriaapi.Criacao(map[string]any{"senhaHash": "senha-forte-123", "nome": "Ana"}))

	st, corpo, _ := a.get(a.tokA, "/atividade/auditoria?entidade=conta&acao=alterou&de=2026-12-07&ate=2026-12-07")
	if st != http.StatusOK || corpo["totalItens"] != 1.0 || corpo["totalPaginas"] != 1.0 || corpo["tamanho"] != 20.0 ||
		corpo["pagina"] != 0.0 {
		t.Fatalf("lista: %d %+v", st, corpo)
	}
	item := campo(corpo, "itens", 0).(map[string]any)
	quem := item["quem"].(map[string]any)
	if item["entidadeId"] != "L1" || item["acao"] != "ALTEROU" || item["modulo"] != "financeiro" ||
		quem["usuarioId"] != a.adminA.String() || quem["nome"] != "Ana Admin" || quem["email"] != "a***@a.com" ||
		quem["operador"] != false {
		t.Fatalf("item: %+v", item)
	}
	if _, tem := item["alteracoes"]; tem {
		t.Fatal("a lista não traz os valores")
	}
	if cs := item["camposAlterados"].([]any); len(cs) != 2 || cs[0] != "descricao" || cs[1] != "valor" {
		t.Fatalf("campos: %+v", cs)
	}
	chaves := []string{"id", "quando", "quem", "modulo", "entidade", "entidadeId", "acao", "camposAlterados", "requestId"}
	if len(item) != len(chaves) {
		t.Fatalf("campos do item: %+v", item)
	}
	for _, k := range chaves {
		if _, ok := item[k]; !ok {
			t.Errorf("falta %s", k)
		}
	}

	st, det, _ := a.get(a.tokA, "/atividade/auditoria/"+item["id"].(string))
	if st != http.StatusOK || campo(det, "alteracoes", "descricao", 0) != "Venda" ||
		campo(det, "alteracoes", "descricao", 1) != "Venda grande" || campo(det, "alteracoes", "valor", 1) != 12.0 {
		t.Fatalf("detalhe: %d %+v", st, det)
	}

	// sem usuário: quem vazio; a senha nunca aparece
	st, corpo, texto := a.get(a.tokA, "/atividade/auditoria?entidade=usuario&tamanho=100")
	if st != http.StatusOK || strings.Contains(texto, "senha-forte-123") {
		t.Fatalf("usuario: %s", texto)
	}
	if q := campo(corpo, "itens", 0, "quem").(map[string]any); q["usuarioId"] != nil || q["nome"] != nil || q["operador"] != false {
		t.Fatalf("sem usuário: %+v", q)
	}
	id := campo(corpo, "itens", 0, "id").(string)
	if _, det, _ = a.get(a.tokA, "/atividade/auditoria/"+id); campo(det, "alteracoes", "senhaHash", 1) != auditoriaapi.Omitido {
		t.Fatalf("senha omitida: %+v", det)
	}

	// tudo, mais recente primeiro; crescente; paginado
	_, corpo, _ = a.get(a.tokA, "/atividade/auditoria")
	if corpo["totalItens"] != 3.0 || campo(corpo, "itens", 0, "acao") != "ALTEROU" {
		t.Fatalf("tudo: %+v", corpo)
	}
	_, corpo, _ = a.get(a.tokA, "/atividade/auditoria?ordenar=quando,asc&tamanho=2&pagina=1")
	if corpo["totalPaginas"] != 2.0 || len(corpo["itens"].([]any)) != 1 || campo(corpo, "itens", 0, "acao") != "ALTEROU" {
		t.Fatalf("crescente: %+v", corpo)
	}

	erros := []struct{ caminho, codigo string }{
		{"/atividade/auditoria?acao=APAGOU", "ATIVIDADE.DADOS_INVALIDOS"},
		{"/atividade/auditoria?de=2026-12-08&ate=2026-12-07", "ATIVIDADE.DADOS_INVALIDOS"},
		{"/atividade/auditoria?de=ontem", "COMUM.REQUISICAO_INVALIDA"},
		{"/atividade/auditoria?usuarioId=x", "COMUM.REQUISICAO_INVALIDA"},
		{"/atividade/auditoria?ordenar=entidade", "COMUM.PARAMETRO_INVALIDO"},
		{"/atividade/auditoria/" + uuid.NewString(), "ATIVIDADE.REGISTRO_NAO_ENCONTRADO"},
		{"/atividade/auditoria/abc", "COMUM.REQUISICAO_INVALIDA"},
	}
	for _, e := range erros {
		if _, corpo, _ := a.get(a.tokA, e.caminho); corpo["codigo"] != e.codigo {
			t.Errorf("%s: %+v", e.caminho, corpo)
		}
	}
}

func TestSoAPropriaEmpresaEOperadorEscolhe(t *testing.T) {
	a := montar(t)
	agora := a.relogio.Agora()
	a.gravar(a.tokB, a.b, agora, "conta", "B1", auditoriaapi.Criou, map[string]auditoriaapi.Alteracao{"x": {Depois: 1}})
	a.gravar(a.operador, a.b, agora.Add(time.Second), "licenca", "FINANCEIRO", auditoriaapi.Criou,
		map[string]auditoriaapi.Alteracao{"status": {Depois: "ATIVA"}})
	_, corpo, _ := a.get(a.tokB, "/atividade/auditoria?entidade=conta")
	deB := campo(corpo, "itens", 0, "id").(string)

	st, corpo, _ := a.get(a.tokA, "/atividade/auditoria?empresaId="+a.b.String())
	if st != http.StatusForbidden || corpo["codigo"] != "ATIVIDADE.OUTRA_EMPRESA" {
		t.Fatalf("outra empresa: %d %+v", st, corpo)
	}
	st, corpo, _ = a.get(a.tokA, "/atividade/auditoria/"+deB)
	if st != http.StatusNotFound || corpo["codigo"] != "ATIVIDADE.REGISTRO_NAO_ENCONTRADO" {
		t.Fatalf("registro de B: %d %+v", st, corpo)
	}
	if st, corpo, _ = a.get(a.tokA, "/atividade/auditoria?empresaId="+a.a.String()); st != http.StatusOK || corpo["totalItens"] != 0.0 {
		t.Fatalf("a própria: %d %+v", st, corpo)
	}

	for _, rota := range []string{"/atividade/uso-e-plano", "/atividade/auditoria", "/atividade/acessos", "/atividade/erros"} {
		st, corpo, _ = a.get(a.operador, rota)
		if st != http.StatusBadRequest || corpo["codigo"] != "ATIVIDADE.EMPRESA_OBRIGATORIA" {
			t.Errorf("%s do operador sem empresa: %d %+v", rota, st, corpo)
		}
	}
	_, corpo, _ = a.get(a.operador, "/atividade/auditoria?entidade=licenca&empresaId="+a.b.String())
	if q := campo(corpo, "itens", 0, "quem").(map[string]any); q["operador"] != true || q["nome"] != nil {
		t.Fatalf("do operador: %+v", q)
	}
	if st, _, _ = a.get(a.operador, "/atividade/auditoria/"+deB+"?empresaId="+a.b.String()); st != http.StatusOK {
		t.Fatalf("operador busca o de B: %d", st)
	}

	semAcesso := a.token(uuid.New(), a.a.UUID(), "FINANCEIRO_VISUALIZAR")
	if st, _, _ = a.get(semAcesso, "/atividade/acessos"); st != http.StatusForbidden {
		t.Fatalf("sem acesso: %d", st)
	}
	if st, _, _ = a.get("", "/atividade/acessos"); st != http.StatusUnauthorized {
		t.Fatalf("sem token: %d", st)
	}
}

func TestAcessos(t *testing.T) {
	a := montar(t)
	hora := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	a.operacao.falhos[a.a] = LoginsFalhos{Total: 3, Linhas: []LoginFalho{{Hora: hora, IP: "10.82.0.7",
		Email: "n***@a.com", Quantidade: 3}}}
	st, corpo, texto := a.get(a.tokA, "/atividade/acessos?dias=7")
	if st != http.StatusOK {
		t.Fatalf("%d %s", st, texto)
	}
	if corpo["de"] != "2026-12-01" || corpo["ate"] != "2026-12-07" || corpo["totalDeLoginsFalhos"] != 3.0 {
		t.Fatalf("período: %+v", corpo)
	}
	us := corpo["usuarios"].([]any)
	if len(us) != 3 || campo(corpo, "usuarios", 0, "email") != "ana@a.com" ||
		campo(corpo, "usuarios", 0, "ultimoAcessoEm") != "2026-12-06T16:00:00Z" ||
		campo(corpo, "usuarios", 1, "nome") != "Inativo" || campo(corpo, "usuarios", 2, "ultimoAcessoEm") != nil ||
		campo(corpo, "usuarios", 1, "ativo") != false {
		t.Fatalf("usuários: %s", texto)
	}
	if campo(corpo, "loginsFalhos", 0, "ip") != "10.82.0.7" || campo(corpo, "loginsFalhos", 0, "quantidade") != 3.0 ||
		campo(corpo, "loginsFalhos", 0, "hora") != "2026-12-06T15:00:00Z" {
		t.Fatalf("logins falhos: %s", texto)
	}
	// do dia 1 à meia-noite de 8, em São Paulo (UTC-3), até 200 linhas
	if a.operacao.pedidos[0] != "2026-12-01T03:00:00Z 2026-12-08T03:00:00Z 2" {
		t.Fatalf("pedido à operação: %v", a.operacao.pedidos)
	}
	for _, d := range []string{"0", "91"} {
		if st, corpo, _ = a.get(a.tokA, "/atividade/acessos?dias="+d); st != http.StatusUnprocessableEntity ||
			corpo["codigo"] != "ATIVIDADE.DADOS_INVALIDOS" {
			t.Errorf("dias=%s: %d %+v", d, st, corpo)
		}
	}
	// empresa B sem nada: listas vazias, não null
	if _, _, texto = a.get(a.tokB, "/atividade/acessos"); !strings.Contains(texto, `"usuarios":[]`) ||
		!strings.Contains(texto, `"loginsFalhos":[]`) || !strings.Contains(texto, `"de":"2026-11-08"`) {
		t.Fatalf("vazia: %s", texto)
	}
}

func TestUsoEPlano(t *testing.T) {
	a := montar(t)
	st, corpo, texto := a.get(a.tokA, "/atividade/uso-e-plano")
	if st != http.StatusOK {
		t.Fatalf("%d %s", st, texto)
	}
	esperado := `{"plano":{"codigo":"ESSENCIAL","nome":"Essencial","limiteDeUsuarios":5,"modulos":["FINANCEIRO"]},` +
		`"usuariosAtivos":2,"limiteDeUsuarios":5,"modulos":[{"codigo":"FINANCEIRO","nome":"Financeiro",` +
		`"doPlano":true,"licencaVigente":true,"validadeDaLicenca":"2027-01-31"}],"licencas":[{"modulo":"FINANCEIRO",` +
		`"nome":"Financeiro","status":"ATIVA","validade":"2027-01-31","vigente":true,"avulsa":false}]}`
	if strings.TrimSpace(texto) != esperado {
		t.Fatalf("uso e plano:\n%s\nesperava\n%s", texto, esperado)
	}
	_ = corpo
	// multiempresa: as pessoas das outras empresas da conta também contam no limite
	contaFalsa[a.a] = 3
	defer delete(contaFalsa, a.a)
	if _, corpo, texto = a.get(a.tokA, "/atividade/uso-e-plano"); corpo["usuariosAtivos"] != 5.0 {
		t.Fatalf("da conta inteira: %s", texto)
	}
	_, _, texto = a.get(a.tokB, "/atividade/uso-e-plano")
	if strings.TrimSpace(texto) != `{"plano":null,"usuariosAtivos":0,"limiteDeUsuarios":null,"modulos":[],"licencas":[]}` {
		t.Fatalf("sem nada: %s", texto)
	}
}

func TestErrosSemNadaTecnico(t *testing.T) {
	a := montar(t)
	a.operacao.erros[a.a] = []ErrosDoDia{
		{Dia: "2026-12-05", Modulo: "", Quantidade: 2},
		{Dia: "2026-12-07", Modulo: "FINANCEIRO", Quantidade: 1},
		{Dia: "2026-12-07", Modulo: "XYZ", Quantidade: 4},
	}
	st, _, texto := a.get(a.tokA, "/atividade/erros?dias=3")
	esperado := `[{"dia":"2026-12-07","modulo":"FINANCEIRO","nomeDoModulo":"Financeiro","quantidade":1,` +
		`"mensagem":"Instabilidade em Financeiro"},{"dia":"2026-12-07","modulo":"XYZ","nomeDoModulo":"XYZ",` +
		`"quantidade":4,"mensagem":"Instabilidade em XYZ"},{"dia":"2026-12-05","modulo":"","nomeDoModulo":null,` +
		`"quantidade":2,"mensagem":"Instabilidade no sistema"}]`
	if st != http.StatusOK || strings.TrimSpace(texto) != esperado {
		t.Fatalf("erros: %d\n%s", st, texto)
	}
	if a.operacao.pedidos[0] != "2026-12-05 2026-12-07" {
		t.Fatalf("período: %v", a.operacao.pedidos)
	}
	if _, _, texto = a.get(a.tokB, "/atividade/erros"); strings.TrimSpace(texto) != "[]" {
		t.Fatalf("vazio: %s", texto)
	}
}
