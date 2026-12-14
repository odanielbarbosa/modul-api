package orcamentos

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestGanhouAbreAObraJuntoComOContrato(t *testing.T) {
	a := montar(t)
	o := a.criar(a.a, corpoBasico)
	a.ok(200, a.a, "POST", "/"+o.ID+"/etapa", etapa(Ganho, 0, ""), nil)

	// quem só vê o Financeiro não abre a obra (abrir grava um centro de custo; nada é criado)
	semFinanceiro := a.token(a.ana, a.empresaA,
		[]string{AcessoVisualizar, AcessoEditar, AcessoEditarContratos, AcessoVisualizarFinanceiro})
	a.erro(403, "ORCAMENTOS.SEM_ACESSO_AO_FINANCEIRO", semFinanceiro, "POST", "/"+o.ID+"/contrato",
		`{"versao":1,"abrirObra":true}`)
	if len(a.contratos.criados) != 0 || len(a.obras.abertas) != 0 {
		t.Fatal("criou algo sem acesso ao Financeiro")
	}

	var e orcamentoJSON
	a.ok(200, a.a, "POST", "/"+o.ID+"/contrato", `{"versao":1,"abrirObra":true}`, &e)
	if e.CentroDeCustoID == nil || *e.CentroDeCustoID != idDaObra(o.ID) || e.ContratoID == nil {
		t.Fatalf("contrato e obra: %+v", e)
	}
	obra := a.obras.abertas[*e.CentroDeCustoID]
	if obra.Nome != "Reforma da cozinha" || obra.Referencia != "orçamento nº 1" || obra.Cliente != "Maria Lima" ||
		obra.Centavos != 252325 || obra.DataInicio != "2026-12-07" {
		t.Fatalf("obra pedida: %+v", obra)
	}
	if n := a.contratos.criados[*e.ContratoID]; n.CentroDeCustoID != *e.CentroDeCustoID {
		t.Fatalf("o contrato devia nascer ligado à obra: %+v", n)
	}
	if e.Historico[0].Descricao != "Criou o contrato nº 7" || e.Historico[1].Descricao != "Abriu a obra no Financeiro" {
		t.Fatalf("histórico: %+v", e.Historico)
	}
	// a obra já existe: abrir de novo é 409, e nada se repete
	a.erro(409, "ORCAMENTOS.OBRA_JA_ABERTA", a.a, "POST", "/"+o.ID+"/obra", `{"versao":2}`)
	if len(a.obras.abertas) != 1 {
		t.Fatalf("obras: %d", len(a.obras.abertas))
	}
}

func TestAbrirAObraDepoisDoContratoEIdempotencia(t *testing.T) {
	a := montar(t)
	o := a.criar(a.a, corpoBasico)
	a.erro(422, "ORCAMENTOS.ORCAMENTO_NAO_GANHO", a.a, "POST", "/"+o.ID+"/obra", `{"versao":0}`)
	a.ok(200, a.a, "POST", "/"+o.ID+"/etapa", etapa(Ganho, 0, ""), nil)

	// sem o Financeiro, o contrato sai como antes (o abrirObra é ignorado) e a obra é indisponível
	a.licencas.tirar(a.empresaA, ModuloFinanceiro)
	var e orcamentoJSON
	a.ok(200, a.a, "POST", "/"+o.ID+"/contrato", `{"versao":1,"abrirObra":true}`, &e)
	if e.CentroDeCustoID != nil || len(a.obras.abertas) != 0 {
		t.Fatalf("abriu obra sem o Financeiro: %+v", e)
	}
	a.erro(422, "ORCAMENTOS.FINANCEIRO_INDISPONIVEL", a.a, "POST", "/"+o.ID+"/obra", `{"versao":2}`)
	a.licencas.mu.Lock()
	delete(a.licencas.sem, a.empresaA.String()+"|"+ModuloFinanceiro)
	a.licencas.mu.Unlock()

	leitorDoFinanceiro := a.token(a.beto, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
	a.erro(403, "ORCAMENTOS.SEM_ACESSO_AO_FINANCEIRO", leitorDoFinanceiro, "POST", "/"+o.ID+"/obra", `{"versao":2}`)

	// a mesma Idempotency-Key devolve a mesma resposta, sem abrir de novo
	chave := uuid.NewString()
	var d orcamentoJSON
	a.okComChave(200, chave, "/"+o.ID+"/obra", `{"versao":2}`, &d)
	a.okComChave(200, chave, "/"+o.ID+"/obra", `{"versao":2}`, &d)
	if d.CentroDeCustoID == nil || *d.CentroDeCustoID != idDaObra(o.ID) || a.obras.pedidos != 1 {
		t.Fatalf("obra depois do contrato: %+v (pedidos %d)", d, a.obras.pedidos)
	}
	if a.contratos.centros[*d.ContratoID] != *d.CentroDeCustoID {
		t.Fatalf("o contrato devia ser ligado à obra: %v", a.contratos.centros)
	}
	// outra chave com a versão antiga: 409 da versão; com a nova, OBRA_JA_ABERTA (nunca duas obras)
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", a.a, "POST", "/"+o.ID+"/obra", `{"versao":2}`)
	a.erro(409, "ORCAMENTOS.OBRA_JA_ABERTA", a.a, "POST", "/"+o.ID+"/obra", `{"versao":3}`)
	if len(a.obras.abertas) != 1 {
		t.Fatalf("obras: %d", len(a.obras.abertas))
	}
	// o id da obra sai do orçamento (determinístico) e não colide com o do contrato
	if idDaObra(o.ID) != *d.CentroDeCustoID || idDaObra(o.ID) == idDoContrato(o.ID) {
		t.Fatal("id da obra")
	}
}

func TestProximoContatoFiltroEContador(t *testing.T) {
	a := montar(t) // hoje: 2026-12-07
	contar := func() int {
		t.Helper()
		var c respostaParaRetornar
		a.ok(200, a.a, "GET", "/para-retornar", "", &c)
		return c.Quantidade
	}
	comContato := func(data string) string {
		return strings.Replace(corpoBasico, `"origem":"INDICACAO"`,
			`"origem":"INDICACAO","proximoContato":"`+data+`","proximoContatoNota":"Ligar sobre o piso"`, 1)
	}
	atrasado := a.criar(a.a, comContato("2026-12-05"))
	hoje := a.criar(a.a, comContato("2026-12-07"))
	futuro := a.criar(a.a, comContato("2026-12-20"))
	a.criar(a.a, corpoBasico)
	if atrasado.SituacaoContato == nil || *atrasado.SituacaoContato != ContatoAtrasado ||
		*hoje.SituacaoContato != ContatoHoje || futuro.SituacaoContato != nil ||
		*atrasado.ContatoNota != "Ligar sobre o piso" {
		t.Fatalf("situação: %+v %+v %+v", atrasado, hoje, futuro)
	}
	if n := contar(); n != 2 {
		t.Fatalf("para retornar: %d", n)
	}
	var pagina struct {
		TotalItens int64           `json:"totalItens"`
		Itens      []orcamentoJSON `json:"itens"`
	}
	a.ok(200, a.a, "GET", "?contato=RETORNAR&ordenar=proximoContato,asc", "", &pagina)
	if pagina.TotalItens != 2 || pagina.Itens[0].ID != atrasado.ID || pagina.Itens[1].ID != hoje.ID {
		t.Fatalf("filtro: %+v", pagina)
	}
	a.erro(400, "COMUM.PARAMETRO_INVALIDO", a.a, "GET", "?contato=OUTRO", "")
	var funil struct {
		Etapas []struct {
			Quantidade int `json:"quantidade"`
		} `json:"etapas"`
	}
	a.ok(200, a.a, "GET", "/funil?contato=RETORNAR", "", &funil)
	if funil.Etapas[0].Quantidade != 2 {
		t.Fatalf("funil filtrado: %+v", funil)
	}

	// "Feito" tira o contato e a marca; marcar de novo para o futuro não conta
	var f orcamentoJSON
	a.ok(200, a.a, "POST", "/"+atrasado.ID+"/proximo-contato", `{"proximoContato":null,"versao":0}`, &f)
	if f.ProximoContato != nil || f.ContatoNota != nil || f.Historico[0].Descricao != "Fez o contato combinado" {
		t.Fatalf("feito: %+v", f)
	}
	a.ok(200, a.a, "POST", "/"+f.ID+"/proximo-contato", `{"proximoContato":"2026-12-10","nota":"Mandar a revisão","versao":1}`, &f)
	if *f.ProximoContato != "2026-12-10" || f.Historico[0].Descricao != "Marcou o próximo contato para 10/12/2026" {
		t.Fatalf("marcou: %+v", f)
	}
	a.campo("proximoContato", a.a, "POST", "/"+f.ID+"/proximo-contato", `{"proximoContato":"2026-13-01","versao":2}`)
	if n := contar(); n != 1 {
		t.Fatalf("depois do feito: %d", n)
	}
	// o PUT sem os campos mantém o contato; ganho tira da conta; excluir apaga a marca
	var h orcamentoJSON
	a.ok(200, a.a, "PUT", "/"+hoje.ID, corpoComVersao(corpoBasico, 0), &h)
	if h.ProximoContato == nil || *h.ProximoContato != "2026-12-07" {
		t.Fatalf("PUT sem o campo devia manter: %+v", h)
	}
	a.ok(200, a.a, "POST", "/"+hoje.ID+"/etapa", etapa(Ganho, 1, ""), &h)
	if h.SituacaoContato != nil || contar() != 0 {
		t.Fatalf("ganho ainda conta: %+v", h)
	}
	a.ok(200, a.a, "POST", "/"+hoje.ID+"/etapa", etapa(EmNegociacao, 2, ""), nil)
	if contar() != 1 {
		t.Fatal("reaberto devia contar de novo")
	}
	a.ok(204, a.a, "DELETE", "/"+hoje.ID, "", nil)
	if contar() != 0 {
		t.Fatal("excluído ainda conta")
	}
	// o relógio andou: o futuro vira atrasado
	a.relogio.Avancar(14 * 24 * time.Hour)
	a.a = a.token(a.ana, a.empresaA, []string{AcessoVisualizar, AcessoEditar})
	a.b = a.token(uuid.New(), a.empresaB, []string{AcessoVisualizar})
	if contar() != 2 {
		t.Fatalf("depois de duas semanas: %d", contar())
	}
	// outra empresa não vê os da A
	var c respostaParaRetornar
	a.ok(200, a.b, "GET", "/para-retornar", "", &c)
	if c.Quantidade != 0 {
		t.Fatalf("empresa B: %d", c.Quantidade)
	}
}

func TestDuplicar(t *testing.T) {
	a := montar(t)
	o := a.criar(a.a, strings.Replace(corpoBasico, `"origem":"INDICACAO"`,
		`"origem":"INDICACAO","proximoContato":"2026-12-07"`, 1))
	a.ok(200, a.a, "POST", "/"+o.ID+"/etapa", etapa(Perdido, 0, `,"motivoDaPerda":"PRECO"`), nil)
	var c orcamentoJSON
	a.ok(201, a.semContrato, "POST", "/"+o.ID+"/duplicar", "", &c)
	if c.ID == o.ID || c.Numero != 2 || c.Etapa != Rascunho || c.Titulo != "Reforma da cozinha (cópia)" ||
		string(c.Total) != "2523.25" || len(c.Itens) != 2 || *c.Cliente.Documento != "52998224725" ||
		c.Validade == nil || *c.Validade != "2026-12-22" || c.ProximoContato != nil || c.MotivoDaPerda != nil ||
		c.ContratoID != nil || c.CentroDeCustoID != nil || c.FechadoEm != nil || c.ResponsavelNome != "Beto Lima" ||
		c.Temperatura != Quente || c.Historico[0].Descricao != "Criou o orçamento como cópia do nº 1" {
		t.Fatalf("cópia: %+v", c)
	}
	a.erro(404, "ORCAMENTOS.ORCAMENTO_NAO_ENCONTRADO", a.b, "POST", "/"+o.ID+"/duplicar", "")
	a.erro(403, "COMUM.ACESSO_NEGADO", a.leitor, "POST", "/"+o.ID+"/duplicar", "")
	// título no limite: a cópia continua cabendo
	longo := a.criar(a.a, strings.Replace(corpoBasico, "Reforma da cozinha", strings.Repeat("a", maximoDoTitulo), 1))
	a.ok(201, a.a, "POST", "/"+longo.ID+"/duplicar", "", &c)
	if tamanho(c.Titulo) != maximoDoTitulo || !strings.HasSuffix(c.Titulo, sufixoDaCopia) {
		t.Fatalf("título: %d", tamanho(c.Titulo))
	}
}

// okComChave faz o POST com a Idempotency-Key escolhida (repetir com a mesma chave devolve a mesma resposta).
func (a *ambiente) okComChave(status int, chave, caminho, corpo string, destino any) {
	a.t.Helper()
	req := httptest.NewRequest(http.MethodPost, raiz+caminho, strings.NewReader(corpo))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", chave)
	req.Header.Set("Authorization", "Bearer "+a.a)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	if rec.Code != status {
		a.t.Fatalf("POST %s: esperava %d, veio %d %s", caminho, status, rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), destino); err != nil {
		a.t.Fatal(err)
	}
}

// corpoComVersao põe a versão lida no corpo do orçamento.
func corpoComVersao(corpo string, versao int64) string {
	return strings.TrimSuffix(corpo, "}") + `,"versao":` + itoa(versao) + "}"
}
