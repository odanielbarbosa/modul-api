package estoque

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// financeiroFalso é a porta do Financeiro em memória.
type financeiroFalso struct {
	mu         sync.Mutex
	centros    map[string]bool
	contas     map[string][]string // entrada → ids
	pedidos    []financeiroapi.ContasDaEntrada
	canceladas []string
	// pagas e gravacoes: ver entradas_cancelar_test.go.
	pagas     int
	gravacoes []types.TransactWriteItem
	// aoLancar roda depois de lançar (para simular uma mudança no meio).
	aoLancar func()
}

func (f *financeiroFalso) NomeDoCentroDeCusto(_ context.Context, _ tenant.EmpresaID, id string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return "Obra", f.centros[id], nil
}

func (f *financeiroFalso) LancarContasDaEntrada(_ context.Context, _ tenant.EmpresaID, p financeiroapi.ContasDaEntrada) ([]string, error) {
	f.mu.Lock()
	ids := f.contas[p.EntradaID]
	if ids == nil {
		for range p.Parcelas {
			ids = append(ids, uuid.NewString())
		}
		f.contas[p.EntradaID] = ids
		f.pedidos = append(f.pedidos, p)
	}
	depois := f.aoLancar
	f.mu.Unlock()
	if depois != nil {
		depois()
	}
	return ids, nil
}

func (f *financeiroFalso) CancelarContasDaEntrada(_ context.Context, _ tenant.EmpresaID, entrada string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canceladas = append(f.canceladas, entrada)
	return len(f.contas[entrada]), nil
}

type usuariosFalsos struct{}

func (usuariosFalsos) Nome(_ context.Context, id string) (string, bool, error) {
	return "Usuário " + id[:4], true, nil
}

type materialLido struct {
	ID             string   `json:"id"`
	Versao         int64    `json:"versao"`
	SaldoTotal     float64  `json:"saldoTotal"`
	CustoMedio     *float64 `json:"custoMedio"`
	UltimoCusto    *float64 `json:"ultimoCusto"`
	ValorEmEstoque *float64 `json:"valorEmEstoque"`
}

func (a *ambiente) lerMaterial(id string) materialLido {
	a.t.Helper()
	var m materialLido
	a.ok(200, a.a, "GET", "/materiais/"+id, "", &m)
	return m
}

func valor(p *float64) float64 {
	if p == nil {
		return -1
	}
	return *p
}

func TestCustoMedioEUltimoCusto(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	deposito := a.local(a.a, "Depósito")
	obra := a.local(a.a, "Obra")
	entrada := func(local string, q, custo string) {
		corpo := `{"materialId":"` + cimento + `","localId":"` + local + `","quantidade":` + q
		if custo != "" {
			corpo += `,"custoUnitario":` + custo
		}
		a.movimento("entrada", corpo+`}`)
	}
	entrada(deposito, "10", "10")
	if m := a.lerMaterial(cimento); valor(m.CustoMedio) != 10 || valor(m.UltimoCusto) != 10 || valor(m.ValorEmEstoque) != 100 {
		t.Fatalf("primeira entrada: %+v", m)
	}
	// o médio pondera o saldo de todos os locais
	entrada(obra, "10", "20")
	if m := a.lerMaterial(cimento); valor(m.CustoMedio) != 15 || valor(m.UltimoCusto) != 20 || valor(m.ValorEmEstoque) != 300 {
		t.Fatalf("segunda entrada: %+v", m)
	}
	// saída e entrada sem custo não mudam o médio
	a.movimento("saida", `{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":5}`)
	entrada(deposito, "5", "")
	if m := a.lerMaterial(cimento); valor(m.CustoMedio) != 15 || valor(m.UltimoCusto) != 20 || valor(m.ValorEmEstoque) != 300 {
		t.Fatalf("depois da saída: %+v", m)
	}
	// 20 a 15 + 10 a 18 = 480 / 30 = 16
	entrada(deposito, "10", "18")
	m := a.lerMaterial(cimento)
	if valor(m.CustoMedio) != 16 || valor(m.UltimoCusto) != 18 {
		t.Fatalf("terceira entrada: %+v", m)
	}
	// editar o material não apaga o custo
	var editado materialLido
	a.ok(200, a.a, "PUT", "/materiais/"+cimento, `{"nome":"Cimento CP II","unidade":"SACO","versao":`+
		jsonNumero(m.Versao)+`}`, &editado)
	if valor(editado.CustoMedio) != 16 || valor(editado.UltimoCusto) != 18 {
		t.Fatalf("edição: %+v", editado)
	}
	// saldos mostram o valor do estoque por local
	var p struct {
		Itens []struct {
			LocalNome      string   `json:"localNome"`
			CustoMedio     *float64 `json:"custoMedio"`
			ValorEmEstoque *float64 `json:"valorEmEstoque"`
		} `json:"itens"`
	}
	a.ok(200, a.a, "GET", "/saldos?localId="+obra, "", &p)
	if len(p.Itens) != 1 || valor(p.Itens[0].CustoMedio) != 16 || valor(p.Itens[0].ValorEmEstoque) != 160 {
		t.Fatalf("saldos: %+v", p)
	}
}

func jsonNumero(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestEntradaComNota(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	areia := a.material(a.a, `{"nome":"Areia","unidade":"METRO_CUBICO"}`)
	deposito := a.local(a.a, "Depósito")

	// 10 sacos a 30,00 (300) + 2 m³ a 50,00 (100); frete 20, desconto 10: +10 rateado 7,50 / 2,50
	corpo := `{"localId":"` + deposito + `","numeroNota":" 123 ","fornecedorNome":"Casa do Construtor",` +
		`"fornecedorDocumento":"11222333000181","frete":20,"desconto":10,"itens":[` +
		`{"materialId":"` + cimento + `","quantidade":10,"custoUnitario":30},` +
		`{"materialId":"` + areia + `","quantidade":2,"custoUnitario":50}]}`
	var en struct {
		ID         string  `json:"id"`
		NumeroNota string  `json:"numeroNota"`
		ValorTotal float64 `json:"valorTotal"`
		Itens      []struct {
			MovimentoID  string  `json:"movimentoId"`
			MaterialNome string  `json:"materialNome"`
			CustoEfetivo float64 `json:"custoEfetivo"`
		} `json:"itens"`
		ContaIDs []string `json:"contaIds"`
	}
	a.ok(201, a.a, "POST", "/entradas", corpo, &en)
	if en.NumeroNota != "123" || en.ValorTotal != 410 || len(en.Itens) != 2 || en.Itens[0].CustoEfetivo != 30.75 ||
		en.Itens[1].CustoEfetivo != 51.25 || len(en.ContaIDs) != 0 {
		t.Fatalf("entrada: %+v", en)
	}
	if m := a.lerMaterial(cimento); m.SaldoTotal != 10 || valor(m.CustoMedio) != 30.75 {
		t.Fatalf("cimento: %+v", m)
	}
	var movs struct {
		Itens []struct {
			EntradaID      *string `json:"entradaId"`
			NumeroNota     *string `json:"numeroNota"`
			FornecedorNome *string `json:"fornecedorNome"`
		} `json:"itens"`
	}
	a.ok(200, a.a, "GET", "/movimentos?materialId="+areia, "", &movs)
	if len(movs.Itens) != 1 || *movs.Itens[0].EntradaID != en.ID || *movs.Itens[0].NumeroNota != "123" ||
		*movs.Itens[0].FornecedorNome != "Casa do Construtor" {
		t.Fatalf("movimentos: %+v", movs)
	}
	a.ok(200, a.a, "GET", "/entradas/"+en.ID, "", nil)

	// o movimento da entrada se cancela como os outros
	a.ok(200, a.a, "POST", "/movimentos/"+en.Itens[1].MovimentoID+"/cancelar", "", nil)
	if m := a.lerMaterial(areia); m.SaldoTotal != 0 {
		t.Fatalf("areia depois de cancelar: %+v", m)
	}

	item := func(id string) string { return `{"materialId":"` + id + `","quantidade":1,"custoUnitario":10}` }
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/entradas",
		`{"localId":"`+deposito+`","itens":[`+item(cimento)+`,`+item(cimento)+`]}`)
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/entradas", `{"localId":"`+deposito+`","itens":[]}`)
	a.erro(422, "ESTOQUE.DESCONTO_MAIOR_QUE_O_TOTAL", a.a, "POST", "/entradas",
		`{"localId":"`+deposito+`","desconto":11,"itens":[`+item(cimento)+`]}`)
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/entradas",
		`{"localId":"`+deposito+`","frete":5,"itens":[{"materialId":"`+cimento+`","quantidade":1}]}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/entradas", `{"localId":"`+deposito+`","itens":[`+item(cimento)+`]}`)
	a.erro(404, "ESTOQUE.ENTRADA_NAO_ENCONTRADA", a.b, "GET", "/entradas/"+en.ID, "")
	a.erro(404, "ESTOQUE.LOCAL_NAO_ENCONTRADO", a.b, "POST", "/entradas", `{"localId":"`+deposito+`","itens":[`+item(cimento)+`]}`)
}

func TestEntradaGeraContaAPagar(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	deposito := a.local(a.a, "Depósito")
	centro := uuid.NewString()
	a.fin.centros[centro] = true
	corpo := func(conta string) string {
		return `{"localId":"` + deposito + `","numeroNota":"55","fornecedorNome":"Casa do Construtor","frete":10,` +
			`"itens":[{"materialId":"` + cimento + `","quantidade":10,"custoUnitario":30}],"conta":` + conta + `}`
	}
	a.erro(422, "ESTOQUE.PARCELAS_NAO_FECHAM", a.a, "POST", "/entradas",
		corpo(`{"parcelas":[{"vencimento":"2027-01-10","valor":300}]}`))
	a.erro(404, "ESTOQUE.CENTRO_DE_CUSTO_NAO_ENCONTRADO", a.a, "POST", "/entradas",
		corpo(`{"centroDeCustoId":"`+uuid.NewString()+`","parcelas":[{"vencimento":"2027-01-10","valor":310}]}`))
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/entradas", corpo(`{"parcelas":[]}`))
	if len(a.fin.pedidos) != 0 {
		t.Fatalf("lançou com erro: %+v", a.fin.pedidos)
	}

	var en struct {
		ID       string   `json:"id"`
		ContaIDs []string `json:"contaIds"`
	}
	a.ok(201, a.a, "POST", "/entradas", corpo(`{"centroDeCustoId":"`+centro+`","parcelas":[`+
		`{"vencimento":"2027-01-10","valor":155},{"vencimento":"2027-02-10","valor":155}]}`), &en)
	if len(en.ContaIDs) != 2 || len(a.fin.pedidos) != 1 {
		t.Fatalf("contas: %+v %+v", en, a.fin.pedidos)
	}
	p := a.fin.pedidos[0]
	if p.EntradaID != en.ID || p.Descricao != "Nota 55 — Casa do Construtor" || p.Categoria != "Material" ||
		p.CentroDeCustoID != centro || p.FornecedorNome != "Casa do Construtor" || len(p.Parcelas) != 2 ||
		p.Parcelas[0].Centavos != 15_500 || p.Parcelas[1].Vencimento != "2027-02-10" {
		t.Fatalf("pedido: %+v", p)
	}
	var lida struct {
		ContaIDs []string `json:"contaIds"`
	}
	a.ok(200, a.a, "GET", "/entradas/"+en.ID, "", &lida)
	if len(lida.ContaIDs) != 2 || lida.ContaIDs[0] != en.ContaIDs[0] {
		t.Fatalf("entrada lida: %+v", lida)
	}

	// o material foi desativado enquanto a conta era lançada: o estoque não grava e as contas são canceladas
	var mat materialLido
	a.ok(200, a.a, "GET", "/materiais/"+cimento, "", &mat)
	a.fin.aoLancar = func() {
		a.ok(200, a.a, "PUT", "/materiais/"+cimento, `{"nome":"Cimento","unidade":"SACO","ativo":false}`, nil)
	}
	a.erro(422, "ESTOQUE.MATERIAL_INATIVO", a.a, "POST", "/entradas",
		corpo(`{"parcelas":[{"vencimento":"2027-01-10","valor":310}]}`))
	if len(a.fin.canceladas) != 1 {
		t.Fatalf("canceladas: %+v", a.fin.canceladas)
	}
	a.fin.aoLancar = nil
	a.ok(200, a.a, "PUT", "/materiais/"+cimento, `{"nome":"Cimento","unidade":"SACO","ativo":true}`, nil)
	if m := a.lerMaterial(cimento); m.SaldoTotal != 10 {
		t.Fatalf("saldo depois da falha: %+v", m)
	}

	// sem a licença do Financeiro
	a.licencas.sem[a.empresaA.String()+"#"+ModuloFinanceiro] = true
	a.erro(422, "ESTOQUE.FINANCEIRO_INDISPONIVEL", a.a, "POST", "/entradas",
		corpo(`{"parcelas":[{"vencimento":"2027-01-10","valor":310}]}`))
	// sem conta continua funcionando
	a.ok(201, a.a, "POST", "/entradas", corpo(`null`), nil)
}

type requisicaoLida struct {
	ID              string  `json:"id"`
	Numero          int64   `json:"numero"`
	Situacao        string  `json:"situacao"`
	Minha           bool    `json:"minha"`
	SolicitanteNome *string `json:"solicitanteNome"`
	LocalOrigemNome *string `json:"localOrigemNome"`
	MotivoRecusa    *string `json:"motivoRecusa"`
	Itens           []struct {
		MaterialNome string  `json:"materialNome"`
		MovimentoID  *string `json:"movimentoId"`
	} `json:"itens"`
}

func TestRequisicaoDaObra(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	areia := a.material(a.a, `{"nome":"Areia","unidade":"METRO_CUBICO"}`)
	deposito := a.local(a.a, "Depósito")
	obra := a.local(a.a, "Obra Jardim")
	a.movimento("entrada", `{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":50}`)
	mestre := a.token(uuid.New(), a.empresaA, []string{AcessoVisualizar})
	outro := a.token(uuid.New(), a.empresaA, []string{AcessoVisualizar})

	pedido := `{"localDestinoId":"` + obra + `","observacao":"Para a laje","itens":[` +
		`{"materialId":"` + cimento + `","quantidade":20},{"materialId":"` + areia + `","quantidade":3}]}`
	var rq requisicaoLida
	a.ok(201, mestre, "POST", "/requisicoes", pedido, &rq)
	if rq.Numero != 1 || rq.Situacao != RequisicaoPendente || !rq.Minha || rq.SolicitanteNome == nil || len(rq.Itens) != 2 {
		t.Fatalf("pedido: %+v", rq)
	}
	// quem só visualiza não aprova; sem saldo de areia no depósito não aprova
	aprovar := `{"localOrigemId":"` + deposito + `"}`
	a.erro(403, "COMUM.ACESSO_NEGADO", mestre, "POST", "/requisicoes/"+rq.ID+"/aprovar", aprovar)
	p := a.erro(422, "ESTOQUE.SALDO_INSUFICIENTE", a.a, "POST", "/requisicoes/"+rq.ID+"/aprovar", aprovar)
	if !strings.Contains(p.Detail, "Areia em Depósito") {
		t.Fatalf("detalhe: %s", p.Detail)
	}
	if m := a.lerMaterial(cimento); m.SaldoTotal != 50 {
		t.Fatalf("a recusa da transação mexeu no saldo: %+v", m)
	}
	a.erro(422, "ESTOQUE.LOCAIS_IGUAIS", a.a, "POST", "/requisicoes/"+rq.ID+"/aprovar", `{"localOrigemId":"`+obra+`"}`)
	a.movimento("entrada", `{"materialId":"`+areia+`","localId":"`+deposito+`","quantidade":10}`)
	var atendida requisicaoLida
	a.ok(200, a.a, "POST", "/requisicoes/"+rq.ID+"/aprovar", aprovar, &atendida)
	if atendida.Situacao != RequisicaoAtendida || *atendida.LocalOrigemNome != "Depósito" || atendida.Itens[0].MovimentoID == nil {
		t.Fatalf("atendida: %+v", atendida)
	}
	if a.total("/saldos?localId="+obra+"&comSaldo=true") != 2 {
		t.Fatal("saldo da obra")
	}
	var movs struct {
		Itens []struct {
			Tipo         string  `json:"tipo"`
			RequisicaoID *string `json:"requisicaoId"`
			Observacao   *string `json:"observacao"`
		} `json:"itens"`
	}
	a.ok(200, a.a, "GET", "/movimentos?tipo=TRANSFERENCIA", "", &movs)
	if len(movs.Itens) != 2 || *movs.Itens[0].RequisicaoID != rq.ID || *movs.Itens[0].Observacao != "Requisição nº 1" {
		t.Fatalf("transferências: %+v", movs)
	}
	a.erro(409, "ESTOQUE.REQUISICAO_NAO_PENDENTE", a.a, "POST", "/requisicoes/"+rq.ID+"/aprovar", aprovar)
	a.erro(409, "ESTOQUE.REQUISICAO_NAO_PENDENTE", mestre, "POST", "/requisicoes/"+rq.ID+"/cancelar", `{}`)

	// recusar exige motivo
	var segunda requisicaoLida
	a.ok(201, mestre, "POST", "/requisicoes", pedido, &segunda)
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/requisicoes/"+segunda.ID+"/recusar", `{"motivo":"  "}`)
	var recusada requisicaoLida
	a.ok(200, a.a, "POST", "/requisicoes/"+segunda.ID+"/recusar", `{"motivo":"Já tem na obra"}`, &recusada)
	if recusada.Situacao != RequisicaoRecusada || *recusada.MotivoRecusa != "Já tem na obra" || recusada.Numero != 2 {
		t.Fatalf("recusada: %+v", recusada)
	}

	// só quem pediu cancela
	var terceira requisicaoLida
	a.ok(201, mestre, "POST", "/requisicoes", pedido, &terceira)
	a.erro(403, "ESTOQUE.REQUISICAO_DE_OUTRO", outro, "POST", "/requisicoes/"+terceira.ID+"/cancelar", `{}`)
	var cancelada requisicaoLida
	a.ok(200, mestre, "POST", "/requisicoes/"+terceira.ID+"/cancelar", `{}`, &cancelada)
	if cancelada.Situacao != RequisicaoCancelada {
		t.Fatalf("cancelada: %+v", cancelada)
	}

	// validações do pedido
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", mestre, "POST", "/requisicoes", `{"localDestinoId":"`+obra+`","itens":[]}`)
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", mestre, "POST", "/requisicoes", `{"localDestinoId":"`+obra+`","itens":[`+
		`{"materialId":"`+cimento+`","quantidade":1},{"materialId":"`+cimento+`","quantidade":2}]}`)

	// lista e filtros
	if a.total("/requisicoes") != 3 || a.total("/requisicoes?situacao=pendente") != 0 || a.total("/requisicoes?situacao=RECUSADA") != 1 {
		t.Fatal("filtro por situação")
	}
	var lista struct {
		Itens      []requisicaoLida `json:"itens"`
		TotalItens int              `json:"totalItens"`
	}
	a.ok(200, outro, "GET", "/requisicoes?minhas=true", "", &lista)
	if lista.TotalItens != 0 {
		t.Fatalf("minhas de outro: %+v", lista)
	}
	a.ok(200, mestre, "GET", "/requisicoes?minhas=true", "", &lista)
	if lista.TotalItens != 3 || lista.Itens[0].Numero != 3 {
		t.Fatalf("minhas: %+v", lista)
	}
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "GET", "/requisicoes?situacao=X", "")

	// isolamento entre empresas
	a.erro(404, "ESTOQUE.REQUISICAO_NAO_ENCONTRADA", a.b, "GET", "/requisicoes/"+rq.ID, "")
	a.erro(404, "ESTOQUE.REQUISICAO_NAO_ENCONTRADA", a.b, "POST", "/requisicoes/"+terceira.ID+"/recusar", `{"motivo":"x"}`)
	a.erro(404, "ESTOQUE.LOCAL_NAO_ENCONTRADO", a.b, "POST", "/requisicoes", pedido)
	var deB struct {
		TotalItens int `json:"totalItens"`
	}
	a.ok(200, a.b, "GET", "/requisicoes", "", &deB)
	if deB.TotalItens != 0 {
		t.Fatalf("empresa B vê requisições: %d", deB.TotalItens)
	}
}

const notaDeExemplo = `<?xml version="1.0" encoding="UTF-8"?>
<nfeProc xmlns="http://www.portalfiscal.inf.br/nfe" versao="4.00">
 <NFe><infNFe Id="NFe35261211222333000181550010000012341000012345" versao="4.00">
  <ide><mod>55</mod><serie>1</serie><nNF>1234</nNF><dhEmi>2026-12-10T10:30:00-03:00</dhEmi></ide>
  <emit><CNPJ>11222333000181</CNPJ><xNome>Casa do Construtor Ltda</xNome></emit>
  <det nItem="1"><prod><cProd>CIM-50</cProd><cEAN>SEM GTIN</cEAN><xProd>CIMENTO CP II 50KG</xProd><uCom>SC</uCom>
   <qCom>10.0000</qCom><vUnCom>32.9000000000</vUnCom><vProd>329.00</vProd></prod></det>
  <det nItem="2"><prod><cProd>789</cProd><cEAN>7891234567890</cEAN><xProd>Areia média</xProd><uCom>M3</uCom>
   <qCom>2.5000</qCom><vUnCom>120.00</vUnCom><vProd>300.00</vProd></prod></det>
  <total><ICMSTot><vProd>629.00</vProd><vFrete>40.00</vFrete><vSeg>0.00</vSeg><vDesc>9.00</vDesc>
   <vOutro>5.00</vOutro><vIPI>0.00</vIPI><vST>0.00</vST><vNF>665.00</vNF></ICMSTot></total>
 </infNFe></NFe>
</nfeProc>`

func TestLeituraDoXMLDaNota(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","codigo":"cim-50","unidade":"SACO"}`)
	corpo, _ := json.Marshal(map[string]string{"xml": notaDeExemplo})
	var nota struct {
		Chave               string  `json:"chave"`
		Numero              string  `json:"numero"`
		DataEmissao         string  `json:"dataEmissao"`
		FornecedorNome      string  `json:"fornecedorNome"`
		FornecedorDocumento string  `json:"fornecedorDocumento"`
		Frete               float64 `json:"frete"`
		OutrasDespesas      float64 `json:"outrasDespesas"`
		Desconto            float64 `json:"desconto"`
		ValorTotal          float64 `json:"valorTotal"`
		Itens               []struct {
			Codigo          *string `json:"codigo"`
			EAN             *string `json:"ean"`
			Descricao       string  `json:"descricao"`
			UnidadeSugerida *string `json:"unidadeSugerida"`
			Quantidade      float64 `json:"quantidade"`
			ValorUnitario   float64 `json:"valorUnitario"`
			MaterialID      *string `json:"materialId"`
		} `json:"itens"`
	}
	a.ok(200, a.a, "POST", "/entradas/xml", string(corpo), &nota)
	if nota.Numero != "1234" || nota.DataEmissao != "2026-12-10" || nota.FornecedorNome != "Casa do Construtor Ltda" ||
		nota.FornecedorDocumento != "11222333000181" || nota.Frete != 40 || nota.Desconto != 9 || nota.OutrasDespesas != 5 ||
		nota.ValorTotal != 665 || len(nota.Chave) != 44 || len(nota.Itens) != 2 {
		t.Fatalf("nota: %+v", nota)
	}
	i0, i1 := nota.Itens[0], nota.Itens[1]
	if i0.MaterialID == nil || *i0.MaterialID != cimento || *i0.UnidadeSugerida != "SACO" || i0.Quantidade != 10 ||
		i0.ValorUnitario != 32.9 || i0.EAN != nil {
		t.Fatalf("item 1: %+v", i0)
	}
	if i1.MaterialID != nil || *i1.UnidadeSugerida != "METRO_CUBICO" || i1.Quantidade != 2.5 || *i1.EAN != "7891234567890" {
		t.Fatalf("item 2: %+v", i1)
	}
	if a.total("/movimentos") != 0 {
		t.Fatal("a leitura gravou movimentos")
	}

	ruim := func(xml string) {
		t.Helper()
		corpo, _ := json.Marshal(map[string]string{"xml": xml})
		a.erro(422, "ESTOQUE.XML_INVALIDO", a.a, "POST", "/entradas/xml", string(corpo))
	}
	ruim("")
	ruim("isto não é xml")
	ruim(`<?xml version="1.0"?><!DOCTYPE x [<!ENTITY e SYSTEM "file:///etc/passwd">]><x>&e;</x>`)
	ruim(strings.Replace(notaDeExemplo, "<mod>55</mod>", "<mod>65</mod>", 1))
	ruim(`<NFe><infNFe><ide><mod>55</mod></ide></infNFe></NFe>`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/entradas/xml", string(corpo))
}
