package operacao

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

const (
	iphoneNoInstagram = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 Mobile/22B83 Instagram 360.0"
	linkDoReel        = `{"fonte":"Instagram","midia":"pago","campanha":"reel1_lucro","conteudo":"video_a"}`
)

func (a *ambiente) evento(evento, sessao, extras string, cabecalhos map[string]string) (string, []*http.Cookie) {
	a.t.Helper()
	id := uuid.NewString()
	todos := map[string]string{"User-Agent": iphoneNoInstagram}
	for k, v := range cabecalhos {
		todos[k] = v
	}
	corpo := fmt.Sprintf(`{"eventoId":%q,"evento":%q,"sessaoId":%q,"caminho":"/","largura":390,"altura":844%s}`, id, evento, sessao, extras)
	rec := a.chamarCom("", "POST", "/site/eventos", corpo, todos)
	if rec.Code != 204 {
		a.t.Fatalf("%s: %d %s", evento, rec.Code, rec.Body.String())
	}
	return corpo, rec.Result().Cookies()
}

func TestVisitasDoSitePorLink(t *testing.T) {
	a := montar(t, Config{})
	ctx := context.Background()
	s1, s2 := uuid.NewString(), uuid.NewString()
	corpo, cookies := a.evento(eventoVisita, s1, `,"origem":`+linkDoReel, nil)
	if len(cookies) != 0 {
		t.Fatalf("sem o aceite não há cookie: %v", cookies)
	}
	a.chamarCom("", "POST", "/site/eventos", corpo, map[string]string{"User-Agent": iphoneNoInstagram}) // repetido
	a.evento(eventoCliqueNoCTA, s1, `,"detalhe":"hero","origem":`+linkDoReel, nil)
	a.evento(eventoCliqueNoCTA, s1, `,"detalhe":"planos","origem":`+linkDoReel, nil)
	a.evento(eventoRolagem, s1, `,"detalhe":"90","origem":`+linkDoReel, nil)
	a.evento(eventoRolagem, s2, `,"detalhe":"50","aceitou":true,"origem":`+linkDoReel, nil) // aceitou no meio da visita
	a.evento(eventoAbriu, s2, `,"origem":`+linkDoReel, nil)
	a.evento(eventoVisita, uuid.NewString(), "", map[string]string{"User-Agent": "facebookexternalhit/1.1"})

	// com o aceite: a volta dias depois, sem link, ainda é do reel, e é a mesma pessoa
	_, cookies = a.evento(eventoVisita, uuid.NewString(), `,"aceitou":true,"origem":`+linkDoReel, nil)
	if len(cookies) != 3 {
		t.Fatalf("cookies: %v", cookies)
	}
	var partes []string
	for _, c := range cookies {
		partes = append(partes, c.Name+"="+c.Value)
	}
	a.relogio.Avancar(48 * time.Hour)
	a.evento(eventoPlanos, uuid.NewString(), `,"aceitou":true`, map[string]string{"Cookie": strings.Join(partes, "; ")})
	a.m.gravar(ctx)

	rec := a.ok(200, a.operador, "GET", "/operacao/campanhas?dias=7", "", nil)
	contem(t, rec.Body.String(), `"visitas":[{"fonte":"instagram","midia":"pago","campanha":"reel1_lucro","anuncio":"video_a",`+
		`"visitantes":3,"rolaramMetade":1,"viramPlanos":1,"clicaram":1,"abriramCadastro":1,"comErroAoEnviar":0}]`)
	itens, err := a.m.particao(ctx, pkDasVisitas("2026-12"), "", "")
	if err != nil || len(itens) != 8 {
		t.Fatalf("itens: %d %v", len(itens), err)
	}
	if texto(itens[0], "navegador") != "instagram" || texto(itens[0], "sistema") != "ios" || texto(itens[0], "dispositivo") != "celular" {
		t.Fatalf("aparelho: %v", itens[0])
	}

	for _, ruim := range []string{`"evento":"qualquer","detalhe":""`, `"evento":"cta_click","detalhe":"ana@x.com"`} {
		a.erro(422, "OPERACAO.DADOS_INVALIDOS", "", "POST", "/site/eventos",
			`{"eventoId":"`+uuid.NewString()+`","sessaoId":"`+s1+`",`+ruim+`}`)
	}
	a.erro(400, "COMUM.DADOS_INVALIDOS", "", "POST", "/site/eventos", `{"eventoId":"x","evento":"landing_view","sessaoId":"y"}`)
}

func TestReferenciaGuardaSoODominio(t *testing.T) {
	if s := siteDeOrigem("https://L.Instagram.com/?u=ana%40x.com"); s != "l.instagram.com" {
		t.Fatal(s)
	}
}

func TestMarcosEAtivacao(t *testing.T) {
	a := montar(t, Config{})
	ctx := context.Background()
	e := a.empresa.String()
	inicio := a.relogio.Agora()
	a.plataforma.empresas = []Empresa{{ID: e, RazaoSocial: "Obra Boa", Situacao: "ATIVA", Telefone: "48999990000", CriadaEm: inicio,
		Origem: Origem{Fonte: "whatsapp"}, Primeira: Origem{Fonte: "instagram", Campanha: "reel1_lucro"}}}
	medir := func(metodo, rota string, status int, anotacoes map[string]string) {
		a.m.Medir(web.Medida{Metodo: metodo, Rota: metodo + " " + rota, Caminho: rota, Status: status, EmpresaID: e, Anotacoes: anotacoes})
	}
	obra := map[string]string{web.AnotacaoObraCriada: "x"}
	medir("POST", "/auth/refresh", 200, nil)                  // entrar não é usar
	medir("GET", "/financeiro/contas", 200, nil)              // olhar também não
	medir("POST", "/financeiro/centros-de-custo", 409, obra)  // não gravou
	medir("POST", rotaDaMensagem, 200, nil)                   // dia 1: mensagem
	a.ok(204, a.membro, "POST", rotaLancamentoDaLia, "", nil) // dia 1: lançamento
	a.erro(403, "COMUM.OPERADOR_SEM_EMPRESA", a.operador, "POST", rotaLancamentoDaLia, "")
	a.m.gravar(ctx)
	rec := a.ok(200, a.operador, "GET", "/operacao/campanhas?dias=7", "", nil)
	contem(t, rec.Body.String(), `"telefone":"48999990000"`, `"fonte":"instagram"`, `"ultimaFonte":"whatsapp"`, `"obraEm":null`,
		`"mensagemEm":"2026-12-07T12:00:00Z","lancamentoEm":"2026-12-07T12:00:00Z","ativadaEm":null,"diasDeUso":1`)

	a.relogio.Avancar(24 * time.Hour)
	medir("POST", "/financeiro/centros-de-custo", 201, obra)
	a.m.gravar(ctx)
	a.relogio.Avancar(24 * time.Hour)
	medir("POST", "/financeiro/centros-de-custo", 201, obra) // a 2ª obra não muda a 1ª
	a.m.marcos.esquecer(e)                                   // nem depois de a API reiniciar
	medir("POST", "/financeiro/centros-de-custo", 201, obra)
	a.m.gravar(ctx)
	rec = a.ok(200, a.operador, "GET", "/operacao/campanhas?dias=7", "", nil)
	contem(t, rec.Body.String(), `"obraEm":"2026-12-08T12:00:00Z"`, `"ativadaEm":"2026-12-08T12:00:00Z","diasDeUso":3`,
		`"papel":null,"obras":null,"controle":null,"teste":false`)
}

func TestQualificacaoEEmpresaDeTeste(t *testing.T) {
	a := montar(t, Config{})
	e := a.empresa.String()
	a.plataforma.empresas = []Empresa{{ID: e, RazaoSocial: "Obra Boa", Situacao: "ATIVA", CriadaEm: a.relogio.Agora()}}
	admin := a.token(a.empresa, []string{acessoDaMinhaEmpresa})
	a.erro(403, "COMUM.ACESSO_NEGADO", a.membro, "GET", rotaDaQualificacao, "")
	contem(t, a.ok(200, admin, "GET", rotaDaQualificacao, "", nil).Body.String(),
		`{"respondida":false,"papel":null,"obras":null,"controle":null}`)
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", admin, "PUT", rotaDaQualificacao, `{"papel":"CHEFE"}`)
	a.ok(200, admin, "PUT", rotaDaQualificacao, `{"papel":"DONO","obras":"DE_2_A_5"}`, nil)
	contem(t, a.ok(200, admin, "GET", rotaDaQualificacao, "", nil).Body.String(),
		`{"respondida":true,"papel":"DONO","obras":"DE_2_A_5","controle":null}`)

	gestor := a.token(uuid.Nil, []string{acessoGestaoVisualizar, acessoGestaoEditar})
	caminho := "/operacao/campanhas/empresas/" + e + "/teste"
	a.erro(403, "COMUM.ACESSO_NEGADO", a.operador, "PUT", caminho, `{"teste":true}`)
	a.erro(404, "OPERACAO.EMPRESA_NAO_ENCONTRADA", gestor, "PUT", "/operacao/campanhas/empresas/"+uuid.NewString()+"/teste", `{"teste":true}`)
	a.ok(204, gestor, "PUT", caminho, `{"teste":true}`, nil)
	contem(t, a.ok(200, gestor, "GET", "/operacao/campanhas", "", nil).Body.String(), `"papel":"DONO","obras":"DE_2_A_5","controle":null,"teste":true`)
	a.ok(204, gestor, "PUT", caminho, `{"teste":false}`, nil)
	contem(t, a.ok(200, gestor, "GET", "/operacao/campanhas", "", nil).Body.String(), `"teste":false`)

	for restam := 1; restam > 0; {
		var err error
		if restam, err = a.m.LimparEmpresa(context.Background(), tenant.DaRotina(a.empresa), 50); err != nil {
			t.Fatal(err)
		}
	}
	contem(t, a.ok(200, admin, "GET", rotaDaQualificacao, "", nil).Body.String(), `"respondida":false`)
}

func TestCustosDasCampanhas(t *testing.T) {
	a := montar(t, Config{})
	gestor := a.token(uuid.Nil, []string{acessoGestaoVisualizar, acessoGestaoEditar})
	const caminho = "/operacao/campanhas/custos"
	custo := func(data, moeda, gasto string) string {
		return `{"data":"` + data + `","fonte":"Instagram","midia":"pago","campanha":"Reel1_lucro","anuncio":"video_a","moeda":"` + moeda +
			`","gasto":` + gasto + `,"impressoes":1200,"cliques":40}`
	}
	a.ok(200, gestor, "POST", caminho, custo("2026-12-06", "USD", "5"), nil)
	a.ok(200, gestor, "POST", caminho, custo("2026-12-06", "USD", "6.01"), nil) // o mesmo dia e link: troca
	rec := a.ok(200, gestor, "GET", "/operacao/campanhas?dias=7", "", nil)
	corpo := rec.Body.String()
	contem(t, corpo, `"fonte":"instagram","midia":"pago","campanha":"reel1_lucro","anuncio":"video_a","moeda":"USD","gasto":6.01,`+
		`"gastoEmReais":33.06,"impressoes":1200,"cliques":40}]`)
	if strings.Count(corpo, `"moeda"`) != 1 {
		t.Fatal(corpo)
	}
	a.ok(200, gestor, "POST", caminho, custo("2026-11-01", "BRL", "30"), nil)
	if corpo = a.ok(200, gestor, "GET", "/operacao/campanhas?dias=7", "", nil).Body.String(); strings.Contains(corpo, "2026-11-01") {
		t.Fatal("gasto fora do período: " + corpo)
	}
	contem(t, a.ok(200, gestor, "GET", "/operacao/campanhas?dias=0", "", nil).Body.String(), `"data":"2026-11-01"`, `"gastoEmReais":30.00`)
	a.erro(422, "OPERACAO.DADOS_INVALIDOS", gestor, "POST", caminho, custo("2026-12-08", "BRL", "30"))
	a.erro(400, "COMUM.DADOS_INVALIDOS", gestor, "POST", caminho, custo("2026-12-06", "EUR", "30"))
	a.erro(403, "COMUM.ACESSO_NEGADO", a.operador, "POST", caminho, custo("2026-12-06", "BRL", "30"))
	_, resto, _ := strings.Cut(corpo, `"id":"`)
	id, _, _ := strings.Cut(resto, `"`)
	a.ok(204, gestor, "DELETE", caminho+"/"+id, "", nil)
	a.erro(404, "OPERACAO.CUSTO_NAO_ENCONTRADO", gestor, "DELETE", caminho+"/"+id, "")
}
