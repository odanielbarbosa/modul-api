package auditoria

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

type ambiente struct {
	t       *testing.T
	m       *Modulo
	relogio *relogio.Fixo
}

func montar(t *testing.T) *ambiente {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	c := dynamotest.Cliente(t, Tabela)
	return &ambiente{t: t, m: Novo(c, r), relogio: r}
}

// gravar grava os registros como um módulo faz: os itens numa transação.
func (a *ambiente) gravar(regs ...api.Registro) {
	a.t.Helper()
	itens, err := a.m.Itens(regs...)
	if err != nil {
		a.t.Fatal(err)
	}
	if len(itens) == 0 {
		return
	}
	if _, err := a.m.c.Transacao(context.Background(), &dynamodb.TransactWriteItemsInput{TransactItems: itens}); err != nil {
		a.t.Fatal(err)
	}
}

func (a *ambiente) listar(e tenant.EmpresaID, f api.Filtro, pagina, tamanho int, decrescente bool) api.Pagina {
	a.t.Helper()
	p, err := a.m.Listar(context.Background(), e, f, pagina, tamanho, decrescente)
	if err != nil {
		a.t.Fatal(err)
	}
	return p
}

func registro(e tenant.EmpresaID, quando time.Time, entidade, id string, acao api.Acao, alt map[string]api.Alteracao) api.Registro {
	return api.DoRequest(context.Background(), e, quando, "gestaofinanceira", entidade, id, acao, alt)
}

func TestGravaLeEOrdenaPeloTempo(t *testing.T) {
	a := montar(t)
	e := tenant.DaRotina(uuid.New())
	base := a.relogio.Agora()
	a.gravar(
		registro(e, base, "lancamento", "L1", api.Criou, api.Criacao(map[string]any{"descricao": "Venda", "valor": 10.5})),
		registro(e, base.Add(time.Minute), "lancamento", "L1", api.Alterou,
			api.Diferenca(map[string]any{"descricao": "Venda", "valor": 10.5, "versao": 0},
				map[string]any{"descricao": "Venda grande", "valor": 10.5, "versao": 1})),
		registro(e, base.Add(2*time.Minute), "categoria", "C1", api.Excluiu, api.Exclusao(map[string]any{"nome": "Vendas"})),
		// alteração sem mudança: não grava
		registro(e, base.Add(3*time.Minute), "lancamento", "L1", api.Alterou, api.Diferenca(
			map[string]any{"descricao": "x", "versao": 1}, map[string]any{"descricao": "x", "versao": 2})),
	)
	p := a.listar(e, api.Filtro{}, 0, 20, true)
	if p.TotalItens != 3 || len(p.Itens) != 3 {
		t.Fatalf("esperava 3 registros, veio %+v", p)
	}
	if p.Itens[0].Entidade != "categoria" || p.Itens[2].Acao != api.Criou {
		t.Fatalf("ordem errada: %+v", p.Itens)
	}
	alterou := p.Itens[1]
	if strings.Join(alterou.Campos, ",") != "descricao" || alterou.Alteracoes != nil {
		t.Fatalf("lista deve trazer só os campos: %+v", alterou)
	}
	r, ok, err := a.m.Buscar(context.Background(), e, alterou.ID)
	if err != nil || !ok {
		t.Fatalf("buscar: %v %v", ok, err)
	}
	if r.Alteracoes["descricao"].Antes != "Venda" || r.Alteracoes["descricao"].Depois != "Venda grande" {
		t.Fatalf("alterações: %+v", r.Alteracoes)
	}
	criou := p.Itens[2]
	r, _, _ = a.m.Buscar(context.Background(), e, criou.ID)
	if b, _ := json.Marshal(r.Alteracoes["valor"].Depois); string(b) != "10.5" {
		t.Fatalf("número deve continuar número: %s", b)
	}
	if !r.Quando.Equal(base) {
		t.Fatalf("quando %v, esperava %v", r.Quando, base)
	}
	// crescente e paginado
	p = a.listar(e, api.Filtro{}, 1, 2, false)
	if p.TotalItens != 3 || len(p.Itens) != 1 || p.Itens[0].Entidade != "categoria" {
		t.Fatalf("página 1 crescente: %+v", p)
	}
}

func TestFiltros(t *testing.T) {
	a := montar(t)
	e := tenant.DaRotina(uuid.New())
	ana, bia := uuid.New(), uuid.New()
	ctxAna := contextoDe(t, ana, e.UUID())
	dia := func(d int) time.Time { return time.Date(2026, 12, d, 15, 0, 0, 0, time.UTC) }
	alt := map[string]api.Alteracao{"nome": {Depois: "x"}}
	reg := func(ctx context.Context, quando time.Time, entidade string, acao api.Acao) api.Registro {
		return api.DoRequest(ctx, e, quando, "m", entidade, "1", acao, alt)
	}
	ctxBia := contextoDe(t, bia, e.UUID())
	a.gravar(reg(ctxAna, dia(1), "lancamento", api.Criou), reg(ctxAna, dia(3), "lancamento", api.Alterou),
		reg(ctxBia, dia(5), "categoria", api.Criou), reg(ctxBia, dia(7), "lancamento", api.Excluiu))

	casos := []struct {
		nome  string
		f     api.Filtro
		total int64
	}{
		{"usuário", api.Filtro{UsuarioID: ana}, 2},
		{"entidade", api.Filtro{Entidade: "lancamento"}, 3},
		{"ação", api.Filtro{Acao: api.Criou}, 2},
		{"de", api.Filtro{De: dia(3)}, 3},
		{"até exclusivo", api.Filtro{Ate: dia(5)}, 2},
		{"período e entidade", api.Filtro{De: dia(2), Ate: dia(8), Entidade: "lancamento"}, 2},
		{"período invertido", api.Filtro{De: dia(8), Ate: dia(2)}, 0},
	}
	for _, c := range casos {
		if p := a.listar(e, c.f, 0, 20, true); p.TotalItens != c.total {
			t.Errorf("%s: total %d, esperava %d", c.nome, p.TotalItens, c.total)
		}
	}
}

func TestIsolamentoEntreEmpresas(t *testing.T) {
	a := montar(t)
	ea, eb := tenant.DaRotina(uuid.New()), tenant.DaRotina(uuid.New())
	a.gravar(registro(eb, a.relogio.Agora(), "lancamento", "B1", api.Criou, map[string]api.Alteracao{"x": {Depois: 1}}))
	pb := a.listar(eb, api.Filtro{}, 0, 20, true)
	if pb.TotalItens != 1 {
		t.Fatalf("B deve ver o seu: %+v", pb)
	}
	if pa := a.listar(ea, api.Filtro{}, 0, 20, true); pa.TotalItens != 0 {
		t.Fatalf("A não pode ver o de B: %+v", pa)
	}
	if _, ok, err := a.m.Buscar(context.Background(), ea, pb.Itens[0].ID); ok || err != nil {
		t.Fatalf("A buscando o registro de B: ok=%v err=%v", ok, err)
	}
}

func TestRetencaoELimpeza(t *testing.T) {
	a := montar(t)
	e := tenant.DaRotina(uuid.New())
	a.gravar(registro(e, a.relogio.Agora(), "lancamento", "L1", api.Criou, map[string]api.Alteracao{"x": {Depois: 1}}),
		registro(e, a.relogio.Agora().Add(time.Hour), "lancamento", "L2", api.Criou, map[string]api.Alteracao{"x": {Depois: 2}}))
	a.relogio.Avancar(Retencao + 30*time.Minute)
	if p := a.listar(e, api.Filtro{}, 0, 20, true); p.TotalItens != 1 {
		t.Fatalf("o vencido pelo TTL não aparece: %+v", p)
	}
	for {
		n, err := a.m.LimparEmpresa(context.Background(), e, 1)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}
	a.relogio.Avancar(-Retencao)
	if p := a.listar(e, api.Filtro{}, 0, 20, true); p.TotalItens != 0 {
		t.Fatalf("a limpeza apaga tudo: %+v", p)
	}
}

func TestIdDoInstanteOrdenaPeloTempo(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	a, _ := idDoInstante(t0)
	b, _ := idDoInstante(t0.Add(time.Millisecond))
	if a.String() >= b.String() || a.Version() != 7 {
		t.Fatalf("ids fora de ordem: %s %s", a, b)
	}
	if limite(t0, false) > prefixo+a.String() || limite(t0, true) < prefixo+a.String() {
		t.Fatalf("o id do milissegundo tem de estar entre os limites")
	}
}

func TestDoRequestProtegeSensiveisEPegaQuemFez(t *testing.T) {
	op := uuid.New()
	ctx := contextoDe(t, op, uuid.Nil)
	r := api.DoRequest(ctx, tenant.DaRotina(uuid.New()), time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC), "identidadeacesso", "usuario", "1", api.Criou,
		api.Criacao(map[string]any{"senhaHash": "$2a$abc", "email": "daniel@acme.com", "cpf": "123.456.789-09",
			"ativo": true, "nome": "Daniel", "id": "x", "empresaId": "y"}))
	if !r.Operador || r.UsuarioID != op {
		t.Fatalf("quem fez: %+v", r)
	}
	esperado := map[string]any{"senhaHash": api.Omitido, "email": "d***@acme.com", "cpf": "123******09", "ativo": true,
		"nome": "Daniel"}
	if len(r.Alteracoes) != len(esperado) {
		t.Fatalf("campos: %+v", r.Alteracoes)
	}
	for campo, v := range esperado {
		if r.Alteracoes[campo].Depois != v || r.Alteracoes[campo].Antes != nil {
			t.Errorf("%s: %+v, esperava %v", campo, r.Alteracoes[campo], v)
		}
	}
}

type conferenciaVigente struct{}

func (conferenciaVigente) Conferir(context.Context, auth.Usuario) (auth.Situacao, error) {
	return auth.Vigente, nil
}

// contextoDe é o contexto de uma requisição autenticada (empresa uuid.Nil = operador).
func contextoDe(t *testing.T, usuario, empresa uuid.UUID) context.Context {
	t.Helper()
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	emissor, err := auth.NovoEmissor(strings.Repeat("s", 64), time.Hour, r)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := emissor.Emitir(auth.DadosDoToken{UsuarioID: usuario, EmpresaID: empresa})
	if err != nil {
		t.Fatal(err)
	}
	var ctx context.Context
	h := auth.Autenticar(emissor, conferenciaVigente{}, nil)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ctx = r.Context()
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Authorization", "Bearer "+tok.Token)
	h.ServeHTTP(httptest.NewRecorder(), req)
	return ctx
}
