package lia

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// Os provedores contra um servidor HTTP falso (httptest), nunca a API real: o pedido que sai, a leitura do envelope,
// as repetições quando o modelo está ocupado e o reserva quando o principal não responde.

var acaoDeTeste = Acao{Codigo: "FIN.REGISTRAR", Modulo: "FIN", Acesso: "FIN_EDITAR", Descricao: "Registrar lançamento",
	Instrucoes: "tipo: DESPESA ou RECEITA", Esquema: json.RawMessage(`{"type":"object","properties":{"valor":{"type":"number"}},"required":["valor"]}`)}

var topicosDeTeste = []Topico{
	{Codigo: "FIN.CONTAS", Titulo: "Lançamentos", Caminho: "/fin/contas", Texto: "Clique em Novo lançamento."},
	{Codigo: "PLAT.USUARIOS", Titulo: "Usuários", Caminho: "/usuarios", Restrito: true},
}

var modoAcaoDeTeste = Repertorio{Licenciado: true, ModoAcao: true, Acoes: []Acao{acaoDeTeste}, AcoesDaLicenca: []Acao{},
	Topicos: topicosDeTeste, Contrataveis: []Contratavel{}}

var modoAjudaDeTeste = Repertorio{Acoes: []Acao{}, AcoesDaLicenca: []Acao{acaoDeTeste}, Topicos: topicosDeTeste,
	Contrataveis: []Contratavel{{"CRM", "CRM", "Funil de vendas."}}}

func dia(texto string) time.Time {
	d, _ := time.Parse(formatoDeDia, texto)
	return d
}

// provedorFalso responde ocupadas vezes 503 e depois status com a resposta; guarda caminhos, cabeçalhos e corpo.
type provedorFalso struct {
	mu        sync.Mutex
	caminhos  []string
	cabecalho http.Header
	corpo     string
	ocupadas  int
	status    int
	resposta  string
	// mudo: caminhos que contêm isto demoram 2 s (o cliente desiste antes).
	mudo string
}

func (p *provedorFalso) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	p.caminhos = append(p.caminhos, r.URL.Path)
	p.cabecalho, p.corpo = r.Header.Clone(), string(b)
	vez := len(p.caminhos)
	p.mu.Unlock()
	if p.mudo != "" && strings.Contains(r.URL.Path, p.mudo) {
		select {
		case <-time.After(2 * time.Second):
		case <-r.Context().Done():
			return
		}
	}
	if vez <= p.ocupadas {
		w.WriteHeader(503)
		_, _ = w.Write([]byte("{}"))
		return
	}
	w.WriteHeader(p.status)
	_, _ = w.Write([]byte(p.resposta))
}

func (p *provedorFalso) vistos() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.caminhos...)
}

func servir(t *testing.T, p *provedorFalso) string {
	t.Helper()
	s := httptest.NewServer(p)
	t.Cleanup(s.Close)
	return s.URL
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func envelopeGemini(escolha string) string {
	return mustJSON(map[string]any{
		"candidates":    []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"text": escolha}}}}},
		"usageMetadata": map[string]any{"promptTokenCount": 300, "totalTokenCount": 321},
	})
}

var escolhaSimples = mustJSON(map[string]any{"tipo": "FORA_DO_ESCOPO", "acao": "NENHUMA", "valoresJson": "{}",
	"faltando": []string{}, "mensagem": "", "tela": "NENHUMA"})

func gemini(url, reserva string, tempo time.Duration, esperas *[]time.Duration) *Gemini {
	g := NovoGemini(ConfigGemini{Chave: "chave-secreta", Modelo: "modelo-x", ModeloReserva: reserva, URL: url + "/v1beta",
		Tempo: tempo})
	g.Espera = func(_ context.Context, d time.Duration) error {
		if esperas != nil {
			*esperas = append(*esperas, d)
		}
		return nil
	}
	return g
}

func indisponivelEsperado(t *testing.T, err error) {
	t.Helper()
	var falha *Indisponivel
	if !errors.As(err, &falha) {
		t.Fatalf("esperava Indisponivel, veio %v", err)
	}
}

func TestGeminiMandaOTextoComoDadoComAChaveNoHeaderELeAEscolha(t *testing.T) {
	escolha := mustJSON(map[string]any{"tipo": "ACAO", "acao": "FIN.REGISTRAR", "tela": "NENHUMA",
		"valoresJson": `{"valor": 130.50, "tipo": "DESPESA"}`, "faltando": []string{"dataVencimento"},
		"mensagem": "Despesa de R$ 130,50; falta a data."})
	p := &provedorFalso{status: 200, resposta: envelopeGemini(escolha)}
	g := gemini(servir(t, p), "", 5*time.Second, nil)
	if !g.Ativo() || g.Modelo() != "modelo-x" {
		t.Fatal("ativo e modelo")
	}
	r, err := g.Interpretar(context.Background(), "despesa de 130,50", dia("2026-11-23"), modoAcaoDeTeste)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.vistos(); len(got) != 1 || got[0] != "/v1beta/models/modelo-x:generateContent" {
		t.Fatalf("caminhos: %v", got)
	}
	if p.cabecalho.Get("x-goog-api-key") != "chave-secreta" || strings.Contains(p.corpo, "chave-secreta") {
		t.Fatal("a chave vai só no header")
	}
	var corpo struct {
		SystemInstruction conteudoGemini   `json:"systemInstruction"`
		Contents          []conteudoGemini `json:"contents"`
		GenerationConfig  struct {
			Temperature        *int   `json:"temperature"`
			ResponseMimeType   string `json:"responseMimeType"`
			ResponseJSONSchema struct {
				Properties map[string]struct {
					Enum []string `json:"enum"`
				} `json:"properties"`
				Required []string `json:"required"`
			} `json:"responseJsonSchema"`
		} `json:"generationConfig"`
	}
	if err := json.Unmarshal([]byte(p.corpo), &corpo); err != nil {
		t.Fatal(err)
	}
	if corpo.Contents[0].Role != "user" || corpo.Contents[0].Parts[0].Text != "despesa de 130,50" {
		t.Fatalf("conteúdo: %+v", corpo.Contents)
	}
	instr := corpo.SystemInstruction.Parts[0].Text
	for _, trecho := range []string{"Hoje é 2026-11-23, segunda-feira", "FIN.REGISTRAR", "Tópicos de ajuda",
		"Clique em Novo lançamento.", "Ações disponíveis", `"campos":{"type":"object"`, `"instrucoes":"tipo: DESPESA ou RECEITA"`} {
		if !strings.Contains(instr, trecho) {
			t.Errorf("instrução sem %q", trecho)
		}
	}
	if strings.Contains(instr, "Ações da licença") {
		t.Error("modo ação não manda as ações da licença")
	}
	gc := corpo.GenerationConfig
	if gc.Temperature == nil || *gc.Temperature != 0 || gc.ResponseMimeType != "application/json" {
		t.Fatalf("config: %+v", gc)
	}
	props := gc.ResponseJSONSchema.Properties
	if strings.Join(props["tipo"].Enum, ",") != "ACAO,AJUDA,FORA_DO_ESCOPO" ||
		strings.Join(props["tela"].Enum, ",") != "FIN.CONTAS,NENHUMA" ||
		strings.Join(props["acao"].Enum, ",") != "FIN.REGISTRAR,NENHUMA" ||
		strings.Join(gc.ResponseJSONSchema.Required, ",") != "tipo,acao,valoresJson,faltando,mensagem,tela" {
		t.Fatalf("esquema: %+v", gc.ResponseJSONSchema)
	}
	if r.Tipo != "ACAO" || r.Tela != "" || r.Acao != "FIN.REGISTRAR" || strings.Join(r.Faltando, ",") != "dataVencimento" ||
		r.TokensEntrada != 300 || r.TokensSaida != 21 {
		t.Fatalf("resposta: %+v", r)
	}
	if v, _ := r.Valores.MarshalJSON(); string(v) != `{"valor":130.5,"tipo":"DESPESA"}` {
		t.Fatalf("valores: %s", v)
	}
}

func TestGeminiNenhumaAcaoViraVazia(t *testing.T) {
	p := &provedorFalso{status: 200, resposta: envelopeGemini(escolhaSimples)}
	r, err := gemini(servir(t, p), "", 5*time.Second, nil).Interpretar(context.Background(), "faça um bolo", dia("2026-12-07"), modoAcaoDeTeste)
	if err != nil || r.Acao != "" || r.Tela != "" || r.Tipo != "FORA_DO_ESCOPO" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestGeminiModoAjudaMandaAsAcoesDaLicencaSemOsCamposELeATela(t *testing.T) {
	escolha := mustJSON(map[string]any{"tipo": "ACAO_DA_LICENCA", "acao": "FIN.REGISTRAR", "valoresJson": "{}",
		"faltando": []string{}, "mensagem": "", "tela": "FIN.CONTAS"})
	p := &provedorFalso{status: 200, resposta: envelopeGemini(escolha)}
	r, err := gemini(servir(t, p), "", 5*time.Second, nil).Interpretar(context.Background(), "lança uma despesa",
		dia("2026-11-23"), modoAjudaDeTeste)
	if err != nil {
		t.Fatal(err)
	}
	var corpo pedidoGemini
	_ = json.Unmarshal([]byte(p.corpo), &corpo)
	instr := corpo.SystemInstruction.Parts[0].Text
	for _, trecho := range []string{"Ações da licença", "ACAO_DA_LICENCA", "Funil de vendas.", `"restrito":true`,
		`{"codigo":"FIN.REGISTRAR","descricao":"Registrar lançamento"}`} {
		if !strings.Contains(instr, trecho) {
			t.Errorf("instrução sem %q", trecho)
		}
	}
	for _, trecho := range []string{"Ações disponíveis", `"campos"`} {
		if strings.Contains(instr, trecho) {
			t.Errorf("instrução com %q", trecho)
		}
	}
	if !strings.Contains(p.corpo, `"tipo":{"type":"string","enum":["AJUDA","ACAO_DA_LICENCA","FORA_DO_ESCOPO"]}`) ||
		!strings.Contains(p.corpo, `"acao":{"type":"string","enum":["FIN.REGISTRAR","NENHUMA"]}`) {
		t.Fatalf("esquema: %s", p.corpo)
	}
	if r.Tipo != "ACAO_DA_LICENCA" || r.Acao != "FIN.REGISTRAR" || r.Tela != "FIN.CONTAS" {
		t.Fatalf("resposta: %+v", r)
	}
}

func TestGeminiOcupadoRepeteEPassa(t *testing.T) {
	var esperas []time.Duration
	p := &provedorFalso{ocupadas: 1, status: 200, resposta: envelopeGemini(escolhaSimples)}
	r, err := gemini(servir(t, p), "modelo-leve", 5*time.Second, &esperas).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	if err != nil || r.Tipo != "FORA_DO_ESCOPO" {
		t.Fatalf("%+v %v", r, err)
	}
	if got := p.vistos(); strings.Join(got, ",") != "/v1beta/models/modelo-x:generateContent,/v1beta/models/modelo-x:generateContent" {
		t.Fatalf("caminhos: %v", got)
	}
	if len(esperas) != 1 || esperas[0] != time.Second {
		t.Fatalf("esperas: %v", esperas)
	}
}

func TestGeminiOcupadoDuasVezesVaiParaOReserva(t *testing.T) {
	p := &provedorFalso{ocupadas: 2, status: 200, resposta: envelopeGemini(escolhaSimples)}
	if _, err := gemini(servir(t, p), "modelo-leve", 5*time.Second, nil).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste); err != nil {
		t.Fatal(err)
	}
	got := p.vistos()
	if len(got) != 3 || got[2] != "/v1beta/models/modelo-leve:generateContent" {
		t.Fatalf("caminhos: %v", got)
	}
}

func TestGeminiSemReservaESempreOcupadoDesisteDepoisDeDuas(t *testing.T) {
	p := &provedorFalso{ocupadas: 9, status: 200, resposta: "{}"}
	_, err := gemini(servir(t, p), "", 5*time.Second, nil).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	indisponivelEsperado(t, err)
	if len(p.vistos()) != 2 {
		t.Fatalf("caminhos: %v", p.vistos())
	}
	// reserva igual ao principal = sem reserva
	p = &provedorFalso{ocupadas: 9, status: 200, resposta: "{}"}
	_, err = gemini(servir(t, p), "modelo-x", 5*time.Second, nil).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	indisponivelEsperado(t, err)
	if len(p.vistos()) != 2 {
		t.Fatalf("caminhos: %v", p.vistos())
	}
}

func TestGeminiTempoEsgotadoNoPrincipalVaiDiretoAoReserva(t *testing.T) {
	p := &provedorFalso{status: 200, resposta: envelopeGemini(escolhaSimples), mudo: "modelo-x"}
	r, err := gemini(servir(t, p), "modelo-leve", 300*time.Millisecond, nil).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	if err != nil || r.Tipo != "FORA_DO_ESCOPO" {
		t.Fatalf("%+v %v", r, err)
	}
	if got := p.vistos(); strings.Join(got, ",") != "/v1beta/models/modelo-x:generateContent,/v1beta/models/modelo-leve:generateContent" {
		t.Fatalf("caminhos: %v", got)
	}
}

func TestGeminiTempoEsgotadoSemReservaDesisteSemRepetir(t *testing.T) {
	p := &provedorFalso{status: 200, resposta: envelopeGemini(escolhaSimples), mudo: "modelo-x"}
	_, err := gemini(servir(t, p), "", 300*time.Millisecond, nil).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	indisponivelEsperado(t, err)
	if len(p.vistos()) != 1 {
		t.Fatalf("caminhos: %v", p.vistos())
	}
}

func TestGeminiErroQueNaoEOcupadoNaoRepete(t *testing.T) {
	p := &provedorFalso{status: 400, resposta: "{}"}
	_, err := gemini(servir(t, p), "modelo-leve", 5*time.Second, nil).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	indisponivelEsperado(t, err)
	if len(p.vistos()) != 1 {
		t.Fatalf("caminhos: %v", p.vistos())
	}
}

func TestGeminiRespostaQuebradaOuVaziaEIndisponivel(t *testing.T) {
	for _, resposta := range []string{envelopeGemini("isto não é json"), "não é json", `{"candidates":[]}`,
		envelopeGemini(""), envelopeGemini(`{"tipo":"AJUDA","valoresJson":"{quebrado"}`)} {
		p := &provedorFalso{status: 200, resposta: resposta}
		_, err := gemini(servir(t, p), "", 5*time.Second, nil).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
		indisponivelEsperado(t, err)
	}
}

// ---------------------------------------------------------------------------------------------------------------
// DeepSeek

func envelopeDeepSeek(conteudo string) string {
	return mustJSON(map[string]any{
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": conteudo},
			"finish_reason": "stop"}},
		"usage": map[string]any{"prompt_tokens": 400, "completion_tokens": 35},
	})
}

func deepseek(url string) *DeepSeek {
	d := NovoDeepSeek(ConfigDeepSeek{Chave: "chave-secreta", Modelo: "deepseek-chat", URL: url, Tempo: 5 * time.Second})
	d.Espera = func(context.Context, time.Duration) error { return nil }
	return d
}

func TestDeepSeekMandaOPedidoComoDadoComOEsquemaNaInstrucaoELeAProposta(t *testing.T) {
	escolha := mustJSON(map[string]any{"tipo": "ACAO", "acao": "FIN.REGISTRAR", "tela": "NENHUMA",
		"valoresJson": `{"tipo":"DESPESA","descricao":"Padaria","valor":125}`, "faltando": []string{},
		"mensagem": "Despesa de R$ 125 na padaria."})
	p := &provedorFalso{status: 200, resposta: envelopeDeepSeek(escolha)}
	d := deepseek(servir(t, p))
	r, err := d.Interpretar(context.Background(), "despesa padaria 125", dia("2026-12-04"), modoAcaoDeTeste)
	if err != nil {
		t.Fatal(err)
	}
	if got := p.vistos(); strings.Join(got, ",") != "/chat/completions" {
		t.Fatalf("caminhos: %v", got)
	}
	if p.cabecalho.Get("Authorization") != "Bearer chave-secreta" {
		t.Fatal("autorização")
	}
	var corpo struct {
		Model          string             `json:"model"`
		Messages       []mensagemDeepSeek `json:"messages"`
		Temperature    *int               `json:"temperature"`
		MaxTokens      int                `json:"max_tokens"`
		ResponseFormat struct {
			Type string `json:"type"`
		} `json:"response_format"`
		Stream *bool `json:"stream"`
	}
	_ = json.Unmarshal([]byte(p.corpo), &corpo)
	if corpo.Model != "deepseek-chat" || corpo.ResponseFormat.Type != "json_object" || corpo.MaxTokens != 2000 ||
		corpo.Temperature == nil || *corpo.Temperature != 0 || corpo.Stream == nil || *corpo.Stream ||
		corpo.Messages[1].Role != "user" || corpo.Messages[1].Content != "despesa padaria 125" {
		t.Fatalf("corpo: %s", p.corpo)
	}
	sistema := corpo.Messages[0].Content
	for _, trecho := range []string{"Hoje é 2026-12-04, sexta-feira", "FIN.REGISTRAR", "esquema JSON", `"enum"`} {
		if !strings.Contains(sistema, trecho) {
			t.Errorf("instrução sem %q", trecho)
		}
	}
	if !strings.HasSuffix(sistema, `"required":["tipo","acao","valoresJson","faltando","mensagem","tela"]}`+"\n") {
		t.Errorf("o esquema vai no fim: %q", sistema[len(sistema)-80:])
	}
	if r.Tipo != "ACAO" || r.Acao != "FIN.REGISTRAR" || r.Tela != "" || r.TokensEntrada != 400 || r.TokensSaida != 35 {
		t.Fatalf("resposta: %+v", r)
	}
	if v, _ := r.Valores.MarshalJSON(); string(v) != `{"tipo":"DESPESA","descricao":"Padaria","valor":125}` {
		t.Fatalf("valores: %s", v)
	}
}

func TestDeepSeekOcupadoRepeteUmaVez(t *testing.T) {
	p := &provedorFalso{ocupadas: 1, status: 200, resposta: envelopeDeepSeek(escolhaSimples)}
	r, err := deepseek(servir(t, p)).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	if err != nil || r.Tipo != "FORA_DO_ESCOPO" || len(p.vistos()) != 2 {
		t.Fatalf("%+v %v %v", r, err, p.vistos())
	}
}

func TestDeepSeekSempreOcupadoErroOuRespostaVaziaEIndisponivel(t *testing.T) {
	p := &provedorFalso{ocupadas: 9, status: 200, resposta: "{}"}
	_, err := deepseek(servir(t, p)).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	indisponivelEsperado(t, err)
	if len(p.vistos()) != 2 {
		t.Fatalf("caminhos: %v", p.vistos())
	}
	for _, c := range []struct {
		status   int
		resposta string
	}{{401, "{}"}, {200, envelopeDeepSeek("")}, {200, envelopeDeepSeek("não é json")}} {
		p := &provedorFalso{status: c.status, resposta: c.resposta}
		_, err := deepseek(servir(t, p)).Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
		indisponivelEsperado(t, err)
		if len(p.vistos()) != 1 {
			t.Fatalf("não repete: %v", p.vistos())
		}
	}
	// fora do alcance (ninguém escutando) não repete
	_, err = deepseek("http://127.0.0.1:1").Interpretar(context.Background(), "x", dia("2026-12-07"), modoAcaoDeTeste)
	indisponivelEsperado(t, err)
}

func TestEscolhaDoProvedor(t *testing.T) {
	if i, err := NovoInterpretador(ConfigDoProvedor{Gemini: ConfigGemini{Chave: "k", Modelo: "g"}}); err != nil || i != nil {
		t.Fatalf("sem provedor escolhido, desligada: %v %v", i, err)
	}
	i, err := NovoInterpretador(ConfigDoProvedor{Provedor: "gemini", Gemini: ConfigGemini{Modelo: "g"}})
	if err != nil || i.Modelo() != "g" || i.Ativo() {
		t.Fatalf("gemini: %v %v", i, err)
	}
	i, err = NovoInterpretador(ConfigDoProvedor{Provedor: "DeepSeek", DeepSeek: ConfigDeepSeek{Chave: "k", Modelo: "d"}})
	if err != nil || i.Modelo() != "d" || !i.Ativo() {
		t.Fatalf("deepseek: %v %v", i, err)
	}
	if _, err := NovoInterpretador(ConfigDoProvedor{Provedor: "openai"}); err == nil {
		t.Fatal("provedor desconhecido devia falhar")
	}
}
