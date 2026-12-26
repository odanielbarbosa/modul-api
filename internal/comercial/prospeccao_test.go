package comercial

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAderencia(t *testing.T) {
	hoje := novaData(2026, 12, 7)
	ideal := Empresa{CNPJ: cnpj1, CnaeCodigo: "4120400", Porte: "EMPRESA DE PEQUENO PORTE", Telefone: "(47) 99999-8888",
		DataAbertura: "2020-03-10", CapitalSocial: 100_000}
	casos := []struct {
		nome   string
		mudar  func(*Empresa)
		pontos int
		nivel  string
		motivo string
	}{
		{"construtora ideal", func(*Empresa) {}, 100, NivelQuente, "Tem celular"},
		{"celular no formato antigo", func(e *Empresa) { e.Telefone = "(47) 9984-0438" }, 100, NivelQuente, "Tem celular"},
		{"só fixo", func(e *Empresa) { e.Telefone = "(47) 3300-0438" }, 88, NivelQuente, "Só telefone fixo"},
		{"sem telefone nunca é quente", func(e *Empresa) { e.Telefone = "" }, 80, NivelMorna, "Sem telefone na Receita"},
		{"MEI é fria", func(e *Empresa) { e.MEI = true }, 75, NivelFria, "MEI: trabalha sozinho"},
		{"fora do ramo é fria", func(e *Empresa) { e.CnaeCodigo = "1091102" }, 65, NivelFria, "Fora do ramo de obras"},
		{"outra da construção", func(e *Empresa) { e.CnaeCodigo = "4330404"; e.Porte = "MICRO EMPRESA" }, 75, NivelQuente, "Ramo próximo de obra"},
		{"recém-aberta", func(e *Empresa) { e.DataAbertura = "2026-06-01"; e.CapitalSocial = 0 }, 88, NivelQuente, "Aberta há menos de 1 ano"},
		{"grande e antiga", func(e *Empresa) { e.Porte = "DEMAIS"; e.DataAbertura = "1990-01-01"; e.CapitalSocial = 50_000_000 }, 75, NivelQuente, "Mais de 10 anos de mercado"},
	}
	for _, c := range casos {
		e := ideal
		c.mudar(&e)
		a := calcularAderencia(e, hoje)
		if a.Pontos != c.pontos || a.Nivel != c.nivel || !slices.Contains(a.Motivos, c.motivo) {
			t.Errorf("%s: %+v", c.nome, a)
		}
	}
	for telefone, esperado := range map[string]string{"(47) 99999-8888": "5547999998888", "(47) 9984-0438": "5547999840438",
		"(47) 3300-0438": "", "": "", "99999-8888": ""} {
		if c := celularDe(telefone); c != esperado {
			t.Errorf("celular de %q: %q", telefone, c)
		}
	}
}

type leadDaProspeccao struct {
	leadJSON
	Origem  string `json:"origem"`
	Empresa struct {
		CNPJ      string     `json:"cnpj"`
		UF        *string    `json:"uf"`
		Celular   *string    `json:"celular"`
		Aderencia *aderencia `json:"aderencia"`
	} `json:"empresa"`
}

func TestLeadDaReceitaJaVemComWhatsappEAderencia(t *testing.T) {
	a := montarComEmpresa(t)
	const construtora = "19131243000197"
	a.base.com(Empresa{CNPJ: construtora, RazaoSocial: "CONSTRUTORA BOA OBRA LTDA", CnaeCodigo: "4120400", UF: "SC",
		Porte: "EMPRESA DE PEQUENO PORTE", Telefone: "(47) 99999-8888", DataAbertura: "2020-01-01", Ativa: true})
	op := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar, AcessoDoOperadorEditar})
	var l leadDaProspeccao
	a.ok(201, op, "POST", raizDoOperador+"/empresas", `{"cnpj":"`+construtora+`"}`, &l)
	if l.Origem != "RECEITA" || l.Whatsapp == nil || *l.Whatsapp != "5547999998888" || *l.Empresa.Celular != *l.Whatsapp ||
		l.Empresa.Aderencia == nil || l.Empresa.Aderencia.Nivel != NivelQuente {
		t.Fatalf("lead: %+v", l)
	}
}

func TestLeadManual(t *testing.T) {
	a := montarComEmpresa(t)
	op := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar, AcessoDoOperadorEditar})
	leitor := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar})
	caminho := raizDoOperador + "/empresas/manual"
	var l leadDaProspeccao
	rec := a.ok(201, op, "POST", caminho, `{"nome":" Construtora do Zé ","municipio":"Joinville","uf":"sc",
		"instagram":"@construtoradoze","whatsapp":"47 99999-8888","origem":"instagram","anotacoes":"Obra na rua X"}`, &l)
	if rec.Header().Get("Location") != raizDoOperador+"/empresas/"+l.ID || l.Origem != "INSTAGRAM" || l.Etapa != EtapaNovo ||
		l.Empresa.CNPJ != "" || l.Empresa.Aderencia != nil || *l.Empresa.UF != "SC" || *l.Whatsapp != "5547999998888" ||
		*l.Instagram != "construtoradoze" || *l.Anotacoes != "Obra na rua X" {
		t.Fatalf("lead: %+v", l)
	}
	a.erro(409, "COMERCIAL.JA_E_LEAD", op, "POST", caminho, `{"nome":"Outra","whatsapp":"(47) 99999-8888"}`)
	a.erro(409, "COMERCIAL.JA_E_LEAD", op, "POST", caminho, `{"nome":"Outra","instagram":"construtoradoze"}`)
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", op, "POST", caminho, `{"nome":"Sem contato"}`)
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", op, "POST", caminho, `{"nome":"X","whatsapp":"47 98888-7777","origem":"RECEITA"}`)
	a.erro(400, "COMUM.DADOS_INVALIDOS", op, "POST", caminho, `{"nome":" ","whatsapp":"47 98888-7777"}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", leitor, "POST", caminho, `{"nome":"X","whatsapp":"47 98888-7777"}`)

	// Aparece na lista e na planilha, e dois sem CNPJ convivem.
	a.ok(201, op, "POST", caminho, `{"nome":"Reforma Já","whatsapp":"47 98888-7777"}`, nil)
	var pagina paginaJSON[leadDaProspeccao]
	a.ok(200, op, "GET", raizDoOperador+"/empresas?busca=reforma", "", &pagina)
	if pagina.TotalItens != 1 || pagina.Itens[0].Origem != "OUTRO" {
		t.Fatalf("lista: %+v", pagina)
	}
	if csv := a.ok(200, op, "GET", raizDoOperador+"/empresas/exportar", "", nil).Body.String(); !strings.Contains(csv, "Construtora do Zé") {
		t.Fatalf("planilha: %s", csv)
	}
	a.ok(204, op, "DELETE", raizDoOperador+"/empresas/"+l.ID, "", nil)
	a.ok(201, op, "POST", caminho, `{"nome":"De novo","whatsapp":"47 99999-8888"}`, nil)
}

func TestMensagensProntas(t *testing.T) {
	a := montarComEmpresa(t)
	op := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar, AcessoDoOperadorEditar})
	leitor := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar})
	caminho := raizDoOperador + "/mensagens"
	var m mensagens
	a.ok(200, leitor, "GET", caminho, "", &m)
	if len(m.Mensagens) != len(mensagensPadrao()) || m.Versao != 0 {
		t.Fatalf("padrão: %+v", m)
	}
	a.ok(200, op, "PUT", caminho, `{"mensagens":[{"nome":" Oi ","texto":"Olá, {empresa}"}],"versao":0}`, &m)
	if len(m.Mensagens) != 1 || m.Mensagens[0].Nome != "Oi" || m.Mensagens[0].ID == "" || m.Versao != 1 {
		t.Fatalf("gravada: %+v", m)
	}
	a.erro(409, "COMUM.CONFLITO_DE_VERSAO", op, "PUT", caminho, `{"mensagens":[],"versao":0}`)
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", op, "PUT", caminho, `{"mensagens":[{"nome":"x","texto":" "}],"versao":1}`)
	a.erro(422, "COMERCIAL.DADOS_INVALIDOS", op, "PUT", caminho, `{"mensagens":[{"nome":"x","texto":"`+strings.Repeat("a", 1001)+`"}],"versao":1}`)
	a.erro(403, "COMUM.ACESSO_NEGADO", leitor, "PUT", caminho, `{"mensagens":[]}`)
	m = mensagens{}
	a.ok(200, op, "PUT", caminho, `{"mensagens":[],"versao":1}`, &m)
	if len(m.Mensagens) != len(mensagensPadrao()) || m.Versao != 2 {
		t.Fatalf("vazia volta às padrão: %+v", m)
	}
}

func TestRitmo(t *testing.T) {
	a := montarComEmpresa(t)
	op := a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar, AcessoDoOperadorEditar})
	l := a.adicionar(a.a, cnpj1)
	caminho := raizDoOperador + "/empresas/" + l.ID + "/interacoes"
	for _, corpo := range []string{`{"tipo":"INSTAGRAM","texto":"Oi"}`, `{"tipo":"NOTA","texto":"interna"}`,
		`{"tipo":"LIGACAO","texto":"x","dataHora":"2026-12-01T12:00:00Z"}`, `{"tipo":"LIGACAO","texto":"x","dataHora":"2026-11-30T12:00:00Z"}`} {
		a.ok(201, op, "POST", caminho, corpo, nil)
	}
	var r struct{ Hoje, SeteDias int }
	a.ok(200, op, "GET", raizDoOperador+"/ritmo", "", &r)
	if r.Hoje != 1 || r.SeteDias != 2 {
		t.Fatalf("ritmo: %+v", r)
	}
	a.relogio.Avancar(24 * time.Hour)
	op = a.token(uuid.New(), uuid.Nil, []string{AcessoDoOperadorVisualizar})
	a.ok(200, op, "GET", raizDoOperador+"/ritmo", "", &r)
	if r.Hoje != 0 || r.SeteDias != 1 {
		t.Fatalf("ritmo de amanhã: %+v", r)
	}
}
