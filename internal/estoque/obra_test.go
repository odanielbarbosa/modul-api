package estoque

import (
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type movimentoLido struct {
	ID                string   `json:"id"`
	Tipo              string   `json:"tipo"`
	Valor             *float64 `json:"valor"`
	CentroDeCustoID   *string  `json:"centroDeCustoId"`
	CentroDeCustoNome *string  `json:"centroDeCustoNome"`
	Cancelado         bool     `json:"cancelado"`
	InventarioID      *string  `json:"inventarioId"`
	Observacao        *string  `json:"observacao"`
	Quantidade        float64  `json:"quantidade"`
	SaldoContado      *float64 `json:"saldoContado"`
}

type consumoLido struct {
	ValorTotal         float64 `json:"valorTotal"`
	QuantidadeDeSaidas int64   `json:"quantidadeDeSaidas"`
	SaidasSemCusto     int64   `json:"saidasSemCusto"`
	Materiais          []struct {
		MaterialID   string  `json:"materialId"`
		MaterialNome string  `json:"materialNome"`
		Quantidade   float64 `json:"quantidade"`
		Valor        float64 `json:"valor"`
		Saidas       int64   `json:"saidas"`
	} `json:"materiais"`
	Saidas []struct {
		MovimentoID string   `json:"movimentoId"`
		Quantidade  float64  `json:"quantidade"`
		Valor       *float64 `json:"valor"`
		LocalNome   *string  `json:"localNome"`
	} `json:"saidas"`
	MaisSaidas bool `json:"maisSaidas"`
}

func (a *ambiente) consumo(consulta string) consumoLido {
	a.t.Helper()
	var c consumoLido
	a.ok(200, a.a, "GET", "/consumo?"+consulta, "", &c)
	return c
}

func TestSaidaParaAObraComCusto(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	areia := a.material(a.a, `{"nome":"Areia","unidade":"METRO_CUBICO"}`)
	deposito := a.local(a.a, "Depósito")
	obra := uuid.NewString()
	a.fin.centros[obra] = true
	a.movimento("entrada", `{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":10,"custoUnitario":30}`)
	a.movimento("entrada", `{"materialId":"`+areia+`","localId":"`+deposito+`","quantidade":5}`)

	saida := func(material, q, centro string) movimentoLido {
		corpo := `{"materialId":"` + material + `","localId":"` + deposito + `","quantidade":` + q
		if centro != "" {
			corpo += `,"centroDeCustoId":"` + centro + `"`
		}
		var mv movimentoLido
		a.ok(201, a.a, "POST", "/movimentos/saida", corpo+`}`, &mv)
		return mv
	}
	// a obra precisa existir no Financeiro
	a.erro(404, "ESTOQUE.CENTRO_DE_CUSTO_NAO_ENCONTRADO", a.a, "POST", "/movimentos/saida",
		`{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":1,"centroDeCustoId":"`+uuid.NewString()+`"}`)

	// o valor fica congelado: 2,5 sacos × R$ 30 = R$ 75
	s1 := saida(cimento, "2.5", obra)
	if valor(s1.Valor) != 75 || s1.CentroDeCustoID == nil || *s1.CentroDeCustoID != obra || *s1.CentroDeCustoNome != "Obra" {
		t.Fatalf("saída: %+v", s1)
	}
	// o custo médio muda depois (entrada a R$ 60), a saída já gravada não
	a.movimento("entrada", `{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":7.5,"custoUnitario":60}`)
	s2 := saida(cimento, "1", obra) // médio = (7,5×30 + 7,5×60)/15 = 45
	if valor(s2.Valor) != 45 {
		t.Fatalf("segunda saída: %+v", s2)
	}
	s3 := saida(areia, "2", obra) // sem custo médio: sem valor
	if s3.Valor != nil {
		t.Fatalf("saída sem custo: %+v", s3)
	}
	semObra := saida(cimento, "1", "") // sem obra também congela o valor, mas não entra no consumo
	if valor(semObra.Valor) != 45 || semObra.CentroDeCustoID != nil {
		t.Fatalf("saída sem obra: %+v", semObra)
	}

	c := a.consumo("centroDeCustoId=" + obra)
	if c.ValorTotal != 120 || c.QuantidadeDeSaidas != 3 || c.SaidasSemCusto != 1 || len(c.Materiais) != 2 ||
		c.Materiais[0].MaterialNome != "Cimento" || c.Materiais[0].Quantidade != 3.5 || c.Materiais[0].Valor != 120 ||
		c.Materiais[1].Quantidade != 2 || len(c.Saidas) != 3 || c.Saidas[0].LocalNome == nil {
		t.Fatalf("consumo: %+v", c)
	}
	// o filtro da lista de movimentações
	if n := a.total("/movimentos?centroDeCustoId=" + obra); n != 3 {
		t.Fatalf("movimentos da obra: %d", n)
	}

	// cancelar a saída desfaz o custo na obra
	var cancelado movimentoLido
	a.ok(200, a.a, "POST", "/movimentos/"+s1.ID+"/cancelar", "", &cancelado)
	if !cancelado.Cancelado || valor(cancelado.Valor) != 75 {
		t.Fatalf("cancelado: %+v", cancelado)
	}
	c = a.consumo("centroDeCustoId=" + obra)
	if c.ValorTotal != 45 || c.QuantidadeDeSaidas != 2 || c.Materiais[0].Quantidade != 1 || len(c.Saidas) != 2 {
		t.Fatalf("consumo depois do cancelamento: %+v", c)
	}
	// por período (pela data da saída) e período inválido
	c = a.consumo("centroDeCustoId=" + obra + "&inicio=2026-12-07&fim=2026-12-07")
	if c.ValorTotal != 45 || c.QuantidadeDeSaidas != 2 {
		t.Fatalf("consumo do dia: %+v", c)
	}
	if c = a.consumo("centroDeCustoId=" + obra + "&inicio=2026-12-01&fim=2026-12-06"); c.QuantidadeDeSaidas != 0 ||
		len(c.Materiais) != 0 || len(c.Saidas) != 0 {
		t.Fatalf("consumo de antes: %+v", c)
	}
	a.erro(422, "ESTOQUE.PERIODO_INVALIDO", a.a, "GET", "/consumo?centroDeCustoId="+obra+"&inicio=2026-12-07&fim=2026-12-01", "")
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "GET", "/consumo", "")
	// outra empresa não vê o consumo
	var outra consumoLido
	a.ok(200, a.b, "GET", "/consumo?centroDeCustoId="+obra, "", &outra)
	if outra.QuantidadeDeSaidas != 0 {
		t.Fatalf("isolamento: %+v", outra)
	}

	// sem o Financeiro, a saída não liga à obra
	a.licencas.sem[a.empresaA.String()+"#"+ModuloFinanceiro] = true
	a.erro(422, "ESTOQUE.FINANCEIRO_INDISPONIVEL", a.a, "POST", "/movimentos/saida",
		`{"materialId":"`+cimento+`","localId":"`+deposito+`","quantidade":1,"centroDeCustoId":"`+obra+`"}`)
}

func TestLocalDaObra(t *testing.T) {
	a := montar(t)
	obra := uuid.NewString()
	a.fin.centros[obra] = true
	type localLido struct {
		ID                string  `json:"id"`
		Versao            int64   `json:"versao"`
		CentroDeCustoID   *string `json:"centroDeCustoId"`
		CentroDeCustoNome *string `json:"centroDeCustoNome"`
	}
	var l localLido
	a.ok(201, a.a, "POST", "/locais", `{"nome":"Canteiro Centro","centroDeCustoId":"`+obra+`"}`, &l)
	if l.CentroDeCustoID == nil || *l.CentroDeCustoID != obra || *l.CentroDeCustoNome != "Obra" {
		t.Fatalf("local criado: %+v", l)
	}
	a.erro(404, "ESTOQUE.CENTRO_DE_CUSTO_NAO_ENCONTRADO", a.a, "POST", "/locais",
		`{"nome":"Outro","centroDeCustoId":"`+uuid.NewString()+`"}`)
	// sem o Financeiro, editar sem mudar a obra continua valendo; trocar não
	a.licencas.sem[a.empresaA.String()+"#"+ModuloFinanceiro] = true
	a.ok(200, a.a, "PUT", "/locais/"+l.ID, `{"nome":"Canteiro do Centro","centroDeCustoId":"`+obra+`","versao":0}`, &l)
	if l.CentroDeCustoID == nil || l.Versao != 1 {
		t.Fatalf("local editado: %+v", l)
	}
	a.erro(422, "ESTOQUE.FINANCEIRO_INDISPONIVEL", a.a, "PUT", "/locais/"+l.ID,
		`{"nome":"Canteiro do Centro","centroDeCustoId":"`+uuid.NewString()+`","versao":1}`)
	// sem a obra no PUT = o local deixa de ser a obra
	a.ok(200, a.a, "PUT", "/locais/"+l.ID, `{"nome":"Canteiro do Centro","versao":1}`, &l)
	if l.CentroDeCustoID != nil || l.CentroDeCustoNome != nil {
		t.Fatalf("local sem obra: %+v", l)
	}
}

type fichaLida struct {
	Material struct {
		SaldoTotal float64 `json:"saldoTotal"`
	} `json:"material"`
	LocalNome            *string `json:"localNome"`
	SaldoAnterior        float64 `json:"saldoAnterior"`
	SaldoInicialDaPagina float64 `json:"saldoInicialDaPagina"`
	SaldoFinal           float64 `json:"saldoFinal"`
	EntradasNoPeriodo    float64 `json:"entradasNoPeriodo"`
	SaidasNoPeriodo      float64 `json:"saidasNoPeriodo"`
	Itens                []struct {
		Tipo      string   `json:"tipo"`
		Entrada   *float64 `json:"entrada"`
		Saida     *float64 `json:"saida"`
		SaldoApos float64  `json:"saldoApos"`
		Cancelado bool     `json:"cancelado"`
	} `json:"itens"`
	TotalItens   int64 `json:"totalItens"`
	TotalPaginas int   `json:"totalPaginas"`
}

func TestFichaDoMaterial(t *testing.T) {
	a := montar(t)
	cimento := a.material(a.a, `{"nome":"Cimento","unidade":"SACO"}`)
	outro := a.material(a.a, `{"nome":"Areia","unidade":"SACO"}`)
	deposito := a.local(a.a, "Depósito")
	canteiro := a.local(a.a, "Canteiro")
	mov := func(tipo, corpo, data string) string {
		return a.movimento(tipo, `{"materialId":"`+cimento+`",`+corpo+`,"data":"`+data+`"}`)
	}
	mov("entrada", `"localId":"`+deposito+`","quantidade":10`, "2026-11-01")
	a.movimento("entrada", `{"materialId":"`+outro+`","localId":"`+deposito+`","quantidade":99}`)
	mov("transferencia", `"localOrigemId":"`+deposito+`","localDestinoId":"`+canteiro+`","quantidade":4`, "2026-11-10")
	cancelada := mov("saida", `"localId":"`+canteiro+`","quantidade":1`, "2026-12-01")
	mov("saida", `"localId":"`+canteiro+`","quantidade":3`, "2026-12-02")
	mov("ajuste", `"localId":"`+deposito+`","saldoContado":5`, "2026-12-03")
	a.ok(200, a.a, "POST", "/movimentos/"+cancelada+"/cancelar", "", nil)

	var f fichaLida
	a.ok(200, a.a, "GET", "/materiais/"+cimento+"/ficha", "", &f)
	// total: +10, transferência (0), saída cancelada (não conta), −3, ajuste −1 = 6
	if f.TotalItens != 5 || f.SaldoFinal != 6 || f.Material.SaldoTotal != 6 || f.SaldoAnterior != 0 {
		t.Fatalf("ficha: %+v", f)
	}
	saldos := []float64{10, 10, 10, 7, 6}
	for i, it := range f.Itens {
		if it.SaldoApos != saldos[i] {
			t.Fatalf("linha %d: %+v", i, it)
		}
	}
	if f.Itens[1].Entrada != nil || f.Itens[1].Saida != nil || !f.Itens[2].Cancelado || valor(f.Itens[2].Saida) != 1 ||
		valor(f.Itens[4].Saida) != 1 {
		t.Fatalf("linhas: %+v", f.Itens)
	}
	// por local: o canteiro recebeu 4 pela transferência e saiu 3
	a.ok(200, a.a, "GET", "/materiais/"+cimento+"/ficha?localId="+canteiro, "", &f)
	if f.TotalItens != 3 || f.SaldoFinal != 1 || valor(f.Itens[0].Entrada) != 4 || f.LocalNome == nil || *f.LocalNome != "Canteiro" {
		t.Fatalf("ficha do canteiro: %+v", f)
	}
	// período: o saldo anterior soma o que veio antes
	a.ok(200, a.a, "GET", "/materiais/"+cimento+"/ficha?localId="+deposito+"&inicio=2026-12-01", "", &f)
	if f.TotalItens != 1 || f.SaldoAnterior != 6 || f.SaldoFinal != 5 || f.SaidasNoPeriodo != 1 {
		t.Fatalf("ficha do período: %+v", f)
	}
	// página: o saldo de abertura é o de antes da 1ª linha dela
	a.ok(200, a.a, "GET", "/materiais/"+cimento+"/ficha?tamanho=2&pagina=1", "", &f)
	if f.TotalPaginas != 3 || len(f.Itens) != 2 || f.SaldoInicialDaPagina != 10 || f.Itens[1].SaldoApos != 7 {
		t.Fatalf("página: %+v", f)
	}
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", "/materiais/"+cimento+"/ficha?ordenar=data,desc", "")
	a.erro(404, "ESTOQUE.MATERIAL_NAO_ENCONTRADO", a.b, "GET", "/materiais/"+cimento+"/ficha", "")
}

// chamarComChave chama com a Idempotency-Key dada.
func (a *ambiente) chamarComChave(chave, metodo, caminho, corpo string) *httptest.ResponseRecorder {
	a.t.Helper()
	req := httptest.NewRequest(metodo, raiz+caminho, strings.NewReader(corpo))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", chave)
	req.Header.Set("Authorization", "Bearer "+a.a)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

type inventarioLido struct {
	ID          string  `json:"id"`
	LocalNome   string  `json:"localNome"`
	Data        string  `json:"data"`
	UsuarioNome *string `json:"usuarioNome"`
	Contados    int     `json:"contados"`
	Ajustes     int     `json:"ajustes"`
	Itens       []struct {
		MaterialID     string  `json:"materialId"`
		SaldoNoSistema float64 `json:"saldoNoSistema"`
		Contado        float64 `json:"contado"`
		Diferenca      float64 `json:"diferenca"`
		MovimentoID    *string `json:"movimentoId"`
	} `json:"itens"`
}

func TestInventario(t *testing.T) {
	a := montar(t)
	deposito := a.local(a.a, "Depósito")
	canteiro := a.local(a.a, "Canteiro")
	// 45 materiais: três transações; os pares sobram, os ímpares faltam e o 0 bate
	var materiais []string
	var itens []string
	for i := range 45 {
		id := a.material(a.a, `{"nome":"Material `+strconv.Itoa(i)+`","unidade":"UNIDADE"}`)
		materiais = append(materiais, id)
		if i > 0 {
			a.movimento("entrada", `{"materialId":"`+id+`","localId":"`+deposito+`","quantidade":10}`)
		}
		var contado string
		switch {
		case i == 0:
			contado = "0"
		case i%2 == 0:
			contado = "12.5"
		default:
			contado = "7"
		}
		itens = append(itens, `{"materialId":"`+id+`","contado":`+contado+`}`)
	}
	a.movimento("entrada", `{"materialId":"`+materiais[1]+`","localId":"`+canteiro+`","quantidade":3}`)
	corpo := `{"localId":"` + deposito + `","data":"2026-12-05","itens":[` + strings.Join(itens, ",") + `]}`

	chave := uuid.NewString()
	rec := a.chamarComChave(chave, "POST", "/inventarios", corpo)
	if rec.Code != 201 {
		t.Fatalf("inventário: %d %s", rec.Code, rec.Body.String())
	}
	var iv inventarioLido
	if err := json.Unmarshal(rec.Body.Bytes(), &iv); err != nil {
		t.Fatal(err)
	}
	if iv.Contados != 45 || iv.Ajustes != 44 || iv.LocalNome != "Depósito" || iv.Data != "2026-12-05" ||
		iv.UsuarioNome == nil || len(iv.Itens) != 45 || iv.Itens[0].MovimentoID != nil || iv.Itens[1].Diferenca != -3 ||
		iv.Itens[2].Diferenca != 2.5 || iv.Itens[2].SaldoNoSistema != 10 {
		t.Fatalf("inventário: %+v", iv)
	}
	// os ajustes: um por diferença, com a observação e o inventário
	if n := a.total("/movimentos?tipo=AJUSTE"); n != 44 {
		t.Fatalf("ajustes: %d", n)
	}
	var mv movimentoLido
	a.ok(200, a.a, "GET", "/movimentos?tipo=AJUSTE&materialId="+materiais[1], "", &struct {
		Itens []*movimentoLido `json:"itens"`
	}{Itens: []*movimentoLido{&mv}})
	if mv.InventarioID == nil || *mv.InventarioID != iv.ID || mv.Observacao == nil ||
		*mv.Observacao != "Inventário de 05/12/2026" || mv.Quantidade != 3 || valor(mv.SaldoContado) != 7 {
		t.Fatalf("ajuste: %+v", mv)
	}
	var saldos pagina
	a.ok(200, a.a, "GET", "/saldos?localId="+deposito+"&materialId="+materiais[2], "", &saldos)
	if saldos.Itens[0]["quantidade"].(float64) != 12.5 {
		t.Fatalf("saldo: %+v", saldos)
	}

	// a mesma chave devolve a mesma resposta, sem gravar de novo
	rec = a.chamarComChave(chave, "POST", "/inventarios", corpo)
	if rec.Code != 201 || rec.Header().Get("Idempotent-Replayed") != "true" {
		t.Fatalf("repetido: %d %s", rec.Code, rec.Body.String())
	}
	if n := a.total("/movimentos?tipo=AJUSTE"); n != 44 {
		t.Fatalf("ajustes depois de repetir: %d", n)
	}
	// o mesmo pedido de novo (outra chave) já não tem diferença
	a.relogio.Avancar(time.Minute)
	var outro inventarioLido
	a.ok(201, a.a, "POST", "/inventarios", corpo, &outro)
	if outro.ID == iv.ID || outro.Ajustes != 0 || outro.Contados != 45 {
		t.Fatalf("segundo inventário: %+v", outro)
	}

	// a lista: os mais recentes, sem as contagens, e por local
	var lista []inventarioLido
	a.ok(200, a.a, "GET", "/inventarios", "", &lista)
	if len(lista) != 2 || lista[0].ID != outro.ID || len(lista[0].Itens) != 0 || lista[1].Ajustes != 44 {
		t.Fatalf("lista: %+v", lista)
	}
	a.ok(200, a.a, "GET", "/inventarios?localId="+canteiro, "", &lista)
	if len(lista) != 0 {
		t.Fatalf("lista do canteiro: %+v", lista)
	}
	a.ok(200, a.b, "GET", "/inventarios", "", &lista)
	if len(lista) != 0 {
		t.Fatalf("isolamento: %+v", lista)
	}

	// validações
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/inventarios", `{"localId":"`+deposito+`","itens":[]}`)
	a.erro(422, "ESTOQUE.DADOS_INVALIDOS", a.a, "POST", "/inventarios", `{"localId":"`+deposito+`","itens":[`+
		itens[1]+`,`+itens[1]+`]}`)
	a.erro(422, "ESTOQUE.QUANTIDADE_INVALIDA", a.a, "POST", "/inventarios", `{"localId":"`+deposito+`","itens":[`+
		`{"materialId":"`+materiais[1]+`","contado":-1}]}`)
	a.erro(422, "ESTOQUE.DATA_FUTURA", a.a, "POST", "/inventarios", `{"localId":"`+deposito+`","data":"2026-12-08","itens":[`+
		itens[1]+`]}`)
	a.erro(404, "ESTOQUE.LOCAL_NAO_ENCONTRADO", a.b, "POST", "/inventarios", `{"localId":"`+deposito+`","itens":[`+
		itens[1]+`]}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/inventarios", corpo)
}
