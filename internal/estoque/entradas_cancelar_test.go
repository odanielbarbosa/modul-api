package estoque

import (
	"context"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// PrepararCancelamentoDaEntrada do falso: as gravações são itens quaisquer na tabela do estoque (gravacoes).
func (f *financeiroFalso) PrepararCancelamentoDaEntrada(_ context.Context, _ tenant.EmpresaID, entrada string) (financeiroapi.CancelamentoDaEntrada, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := financeiroapi.CancelamentoDaEntrada{Pagas: f.pagas}
	if f.gravacoes != nil && len(f.canceladas) == 0 {
		c.Pendentes = len(f.contas[entrada]) - f.pagas
		c.Itens = f.gravacoes
	}
	return c, nil
}

func (f *financeiroFalso) SituacoesDasContas(_ context.Context, _ tenant.EmpresaID, ids []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := map[string]string{}
	for i, id := range ids {
		r[id] = financeiroapi.ContaPendente
		if i < f.pagas {
			r[id] = financeiroapi.ContaPaga
		}
	}
	return r, nil
}

func codigoDe(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestOQueFaltaCancelarDaEntrada(t *testing.T) {
	vivo := []Movimento{{ID: "1"}}
	conta := func(pendentes, pagas int) financeiroapi.CancelamentoDaEntrada {
		return financeiroapi.CancelamentoDaEntrada{Pendentes: pendentes, Pagas: pagas}
	}
	casos := map[string]struct {
		c    cancelamentoDaEntrada
		quer string
	}{
		"tudo vivo":                   {cancelamentoDaEntrada{vivos: vivo, contas: conta(2, 0)}, ""},
		"nota sem conta":              {cancelamentoDaEntrada{vivos: vivo}, ""},
		"só faltaram as contas":       {cancelamentoDaEntrada{contas: conta(1, 0)}, ""},
		"conta já paga":               {cancelamentoDaEntrada{vivos: vivo, contas: conta(1, 1)}, "já paga"},
		"nada mais vale":              {cancelamentoDaEntrada{}, "já foi cancelada"},
		"paga, com tudo já cancelado": {cancelamentoDaEntrada{contas: conta(0, 1)}, "já paga"},
	}
	for nome, caso := range casos {
		if veio := codigoDe(caso.c.conferir()); (caso.quer == "") != (veio == "") || !strings.Contains(veio, caso.quer) {
			t.Errorf("%s: %q", nome, veio)
		}
	}
	// no limite da transação
	cheio := cancelamentoDaEntrada{contas: financeiroapi.CancelamentoDaEntrada{Itens: make([]types.TransactWriteItem, 51)}}
	if !cheio.numaTransacao(49) || cheio.numaTransacao(50) {
		t.Error("as contas só vão juntas até 100 itens")
	}
}

func TestContarContasDaEntrada(t *testing.T) {
	c := contarContas(map[string]string{"1": financeiroapi.ContaPaga, "2": financeiroapi.ContaPendente,
		"3": financeiroapi.ContaPendente, "4": financeiroapi.ContaCancelada})
	if c.Pagas != 1 || c.Pendentes != 2 {
		t.Fatalf("%+v", c)
	}
}

type cancelamentoLido struct {
	Entrada struct {
		CanceladoEm *string `json:"canceladoEm"`
		Contas      *struct {
			Pendentes int `json:"pendentes"`
			Pagas     int `json:"pagas"`
		} `json:"contas"`
	} `json:"entrada"`
	MovimentosCancelados int `json:"movimentosCancelados"`
	ContasCanceladas     int `json:"contasCanceladas"`
}

func TestCancelarAEntradaInteira(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	areia := a.material(a.a, `{"nome":"Areia","unidade":"METRO_CUBICO"}`)
	deposito := a.local(a.a, "Depósito")
	marca := gravacoesFalsas(a, 1)
	entrar := func(conta string) (id string, movimentos []string) {
		var en struct {
			ID    string `json:"id"`
			Itens []struct {
				MovimentoID string `json:"movimentoId"`
			} `json:"itens"`
		}
		a.ok(201, a.a, "POST", "/entradas", `{"localId":"`+deposito+`","numeroNota":"7","itens":[`+
			`{"materialId":"`+cimento+`","quantidade":10,"custoUnitario":30},`+
			`{"materialId":"`+areia+`","quantidade":2,"custoUnitario":50}]`+conta+`}`, &en)
		for _, it := range en.Itens {
			movimentos = append(movimentos, it.MovimentoID)
		}
		return en.ID, movimentos
	}
	const comConta = `,"conta":{"parcelas":[{"vencimento":"2027-01-10","valor":200},{"vencimento":"2027-02-10","valor":200}]}`
	id, _ := entrar(comConta)
	cancelar := "/entradas/" + id + "/cancelar"
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", cancelar, "")
	a.erro(404, "ESTOQUE.ENTRADA_NAO_ENCONTRADA", a.b, "POST", cancelar, "")

	// conta já paga: nada muda
	a.fin.gravacoes, a.fin.pagas = marca, 1
	a.erro(422, "ESTOQUE.ENTRADA_COM_CONTA_PAGA", a.a, "POST", cancelar, "")
	a.fin.pagas = 0

	// parte do cimento já saiu: recusa tudo, inclusive a areia e as contas
	saida := a.movimento("saida", `{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":1}`)
	if p := a.erro(422, "ESTOQUE.SALDO_INSUFICIENTE", a.a, "POST", cancelar, ""); !strings.Contains(p.Detail, "Cimento em Depósito") {
		t.Fatalf("detalhe: %s", p.Detail)
	}
	if a.lerMaterial(areia).SaldoTotal != 2 || a.temMarca() {
		t.Fatal("a recusa mexeu em alguma coisa")
	}
	a.ok(200, a.a, "POST", "/movimentos/"+saida+"/cancelar", "", nil)

	var r cancelamentoLido
	a.ok(200, a.a, "POST", cancelar, "", &r)
	if r.MovimentosCancelados != 2 || r.ContasCanceladas != 2 || r.Entrada.CanceladoEm == nil || r.Entrada.Contas == nil ||
		len(a.fin.canceladas) != 0 || !a.temMarca() {
		t.Fatalf("cancelada: %+v %v", r, a.fin.canceladas)
	}
	if a.lerMaterial(cimento).SaldoTotal != 0 || a.lerMaterial(areia).SaldoTotal != 0 {
		t.Fatal("o saldo não saiu")
	}
	a.fin.gravacoes = nil
	a.erro(409, "ESTOQUE.ENTRADA_JA_CANCELADA", a.a, "POST", cancelar, "")

	// um material já cancelado à mão: o resto da entrada sai, uma vez só
	id, movs := entrar("")
	a.ok(200, a.a, "POST", "/movimentos/"+movs[0]+"/cancelar", "", nil)
	r = cancelamentoLido{}
	a.ok(200, a.a, "POST", "/entradas/"+id+"/cancelar", "", &r)
	if r.MovimentosCancelados != 1 || r.ContasCanceladas != 0 || r.Entrada.Contas != nil || a.lerMaterial(areia).SaldoTotal != 0 {
		t.Fatalf("o que restava: %+v", r)
	}

	// contas demais para uma transação só: o estoque primeiro, as contas em seguida
	id, _ = entrar(comConta)
	a.fin.gravacoes = gravacoesFalsas(a, itensPorTransacao)
	a.ok(200, a.a, "POST", "/entradas/"+id+"/cancelar", "", nil)
	if len(a.fin.canceladas) != 1 || a.fin.canceladas[0] != id || a.lerMaterial(cimento).SaldoTotal != 0 {
		t.Fatalf("contas depois: %v", a.fin.canceladas)
	}
}

// gravacoesFalsas são n gravações de mentira (as das contas do Financeiro) na tabela do estoque.
func gravacoesFalsas(a *ambiente, quantas int) []types.TransactWriteItem {
	var itens []types.TransactWriteItem
	for i := range quantas {
		itens = append(itens, types.TransactWriteItem{Put: &types.Put{TableName: aws.String(a.m.tabela),
			Item: a.m.chave(tenant.DaRotina(a.empresaA), "MARCA#"+string(rune('A'+i)))}})
	}
	return itens
}

func (a *ambiente) temMarca() bool {
	a.t.Helper()
	var v struct {
		SK string `dynamodbav:"SK"`
	}
	ok, err := a.m.obter(context.Background(), tenant.DaRotina(a.empresaA), "MARCA#A", &v)
	if err != nil {
		a.t.Fatal(err)
	}
	return ok
}
