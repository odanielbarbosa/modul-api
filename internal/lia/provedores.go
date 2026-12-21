package lia

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Interpretador é a porta para o modelo de linguagem (Gemini ou DeepSeek). Recebe o texto do usuário como DADO, a
// data de hoje (para "amanhã", "fevereiro de 2027") e o repertório de quem pede; devolve a escolha. Falha do provedor
// (fora do ar, tempo esgotado, limite do provedor) → *Indisponivel.
type Interpretador interface {
	// Ativo: há chave configurada; sem ela o assistente fica desligado (o front esconde o botão).
	Ativo() bool
	// Modelo em uso (ex.: gemini-flash-latest), para o Console mostrar ao lado do custo.
	Modelo() string
	Interpretar(ctx context.Context, texto string, hoje time.Time, r Repertorio) (RespostaDoModelo, error)
}

// Indisponivel diz que o provedor falhou de um jeito temporário → 503 LIA.INDISPONIVEL com Retry-After, nunca 500.
type Indisponivel struct {
	Motivo string
	Causa  error
}

func (e *Indisponivel) Error() string {
	if e.Causa != nil {
		return e.Motivo + ": " + e.Causa.Error()
	}
	return e.Motivo
}

func (e *Indisponivel) Unwrap() error { return e.Causa }

func indisponivel(motivo string, causa error) error {
	return &Indisponivel{Motivo: motivo, Causa: causa}
}

// Espera antes de repetir (os testes trocam para não dormir).
type Espera func(ctx context.Context, d time.Duration) error

func dormir(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ocupado: respostas que querem dizer "ocupado agora, tente de novo".
func ocupado(status int) bool {
	switch status {
	case 429, 500, 502, 503, 504:
		return true
	}
	return false
}

const esperaAntesDeRepetir = time.Second

// ConfigDoProvedor escolhe e configura o provedor do modelo, como o modul.cognitivo do Java.
type ConfigDoProvedor struct {
	// Provedor: gemini ou deepseek (MODUL_LIA_PROVEDOR), sem padrão; vazio = assistente desligado.
	Provedor string
	Gemini   ConfigGemini
	DeepSeek ConfigDeepSeek
}

// ConfigGemini (modul.cognitivo.gemini).
type ConfigGemini struct {
	// Chave (GEMINI_API_KEY); vazia = assistente desligado.
	Chave string
	// Modelo (MODUL_LIA_MODELO, padrão gemini-flash-latest).
	Modelo string
	// ModeloReserva (MODUL_LIA_MODELO_RESERVA, padrão gemini-flash-lite-latest; vazio = sem reserva).
	ModeloReserva string
	// URL base (MODUL_LIA_GEMINI_URL).
	URL string
	// Tempo de cada tentativa (12 s: principal + reserva cabem nos 30 s do front).
	Tempo time.Duration
}

// ConfigDeepSeek (modul.cognitivo.deepseek).
type ConfigDeepSeek struct {
	// Chave (DEEPSEEK_API_KEY); vazia = assistente desligado.
	Chave string
	// Modelo (MODUL_LIA_DEEPSEEK_MODELO, padrão deepseek-chat).
	Modelo string
	// URL base (MODUL_LIA_DEEPSEEK_URL), compatível com a da OpenAI.
	URL string
	// Tempo da chamada (25 s, uma tentativa só).
	Tempo time.Duration
}

// NovoInterpretador monta o provedor escolhido; nenhum = nil (desligado); desconhecido é erro de configuração (a API não sobe).
func NovoInterpretador(c ConfigDoProvedor) (Interpretador, error) {
	switch strings.ToLower(strings.TrimSpace(c.Provedor)) {
	case "":
		return nil, nil
	case "gemini":
		return NovoGemini(c.Gemini), nil
	case "deepseek":
		return NovoDeepSeek(c.DeepSeek), nil
	}
	return nil, fmt.Errorf("MODUL_LIA_PROVEDOR deve ser gemini ou deepseek, não %q", c.Provedor)
}

// falhaHTTP: o provedor respondeu com status de erro.
type falhaHTTP struct{ status int }

func (f *falhaHTTP) Error() string { return fmt.Sprintf("provedor respondeu %d", f.status) }

// postar manda o JSON e devolve o corpo da resposta (status fora de 2xx = *falhaHTTP; rede ou tempo = outro erro).
func postar(ctx context.Context, cliente *http.Client, tempo time.Duration, endereco string, cabecalhos map[string]string,
	corpo []byte) ([]byte, error) {
	ctx, cancelar := context.WithTimeout(ctx, tempo)
	defer cancelar()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endereco, bytes.NewReader(corpo))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range cabecalhos {
		req.Header.Set(k, v)
	}
	resp, err := cliente.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &falhaHTTP{resp.StatusCode}
	}
	return b, nil
}

func nomeDoErro(err error) string { return fmt.Sprintf("%T", errors.Unwrap(err)) }

// ---------------------------------------------------------------------------------------------------------------
// Gemini

// Gemini é o Interpretador pelo Google Gemini (models/<modelo>:generateContent), com saída JSON por esquema e
// temperatura 0. A chave vai no header x-goog-api-key (nunca na URL). O texto do pedido não é logado.
//
// Modelo ocupado (429/500/502/503/504): o mesmo modelo de novo depois de ~1 s e, se continuar, o modelo reserva.
// Tempo esgotado (sem resposta) não repete o principal: vai direto ao reserva.
type Gemini struct {
	cfg     ConfigGemini
	cliente *http.Client
	// Espera antes de repetir (os testes trocam).
	Espera Espera
}

// NovoGemini cria o provedor Gemini.
func NovoGemini(c ConfigGemini) *Gemini {
	if c.Tempo <= 0 {
		c.Tempo = 12 * time.Second
	}
	return &Gemini{cfg: c, cliente: &http.Client{}, Espera: dormir}
}

// Ativo diz se há chave.
func (g *Gemini) Ativo() bool { return strings.TrimSpace(g.cfg.Chave) != "" }

// Modelo em uso.
func (g *Gemini) Modelo() string { return g.cfg.Modelo }

// reserva: o modelo reserva, se configurado e diferente do principal.
func (g *Gemini) reserva() string {
	r := strings.TrimSpace(g.cfg.ModeloReserva)
	if r == "" || g.cfg.ModeloReserva == g.cfg.Modelo {
		return ""
	}
	return r
}

type parteGemini struct {
	Text string `json:"text"`
}

type conteudoGemini struct {
	Role  string        `json:"role,omitempty"`
	Parts []parteGemini `json:"parts"`
}

type configDeGeracao struct {
	Temperature        int               `json:"temperature"`
	ResponseMimeType   string            `json:"responseMimeType"`
	ResponseJSONSchema esquemaDaResposta `json:"responseJsonSchema"`
}

type pedidoGemini struct {
	SystemInstruction conteudoGemini   `json:"systemInstruction"`
	Contents          []conteudoGemini `json:"contents"`
	GenerationConfig  configDeGeracao  `json:"generationConfig"`
}

// Interpretar manda o pedido ao Gemini.
func (g *Gemini) Interpretar(ctx context.Context, texto string, hoje time.Time, r Repertorio) (RespostaDoModelo, error) {
	mensagem, err := mensagemDoUsuario(texto, r.Contexto)
	if err != nil {
		return RespostaDoModelo{}, err
	}
	pedido, err := jsonSemEscaparHTML(pedidoGemini{
		SystemInstruction: conteudoGemini{Parts: []parteGemini{{instrucao(hoje, r)}}},
		Contents:          []conteudoGemini{{Role: "user", Parts: []parteGemini{{mensagem}}}},
		GenerationConfig: configDeGeracao{ResponseMimeType: "application/json",
			ResponseJSONSchema: esquemaDe(r)},
	})
	if err != nil {
		return RespostaDoModelo{}, err
	}
	tentativas := []string{g.cfg.Modelo, g.cfg.Modelo}
	reserva := g.reserva()
	if reserva != "" {
		tentativas = append(tentativas, reserva)
	}
	for i := 0; i < len(tentativas); i++ {
		modelo := tentativas[i]
		endereco := strings.TrimRight(g.cfg.URL, "/") + "/models/" + url.PathEscape(modelo) + ":generateContent"
		corpo, err := postar(ctx, g.cliente, g.cfg.Tempo, endereco, map[string]string{"x-goog-api-key": g.cfg.Chave}, pedido)
		if err == nil {
			if i > 0 {
				slog.InfoContext(ctx, "Gemini respondeu", "tentativa", i+1, "modelo", modelo)
			}
			return lerGemini(corpo)
		}
		var falha *falhaHTTP
		if errors.As(err, &falha) {
			if !ocupado(falha.status) || i == len(tentativas)-1 {
				slog.WarnContext(ctx, "Gemini recusou: pedido da LIA sem resposta", "status", falha.status, "modelo", modelo)
				return RespostaDoModelo{}, indisponivel(fmt.Sprintf("Gemini respondeu %d", falha.status), err)
			}
			slog.InfoContext(ctx, "Gemini ocupado: tentando de novo", "status", falha.status, "modelo", modelo)
			if g.Espera(ctx, esperaAntesDeRepetir) != nil {
				return RespostaDoModelo{}, indisponivel(fmt.Sprintf("Gemini respondeu %d", falha.status), err)
			}
			continue
		}
		if reserva == "" || i == len(tentativas)-1 {
			slog.WarnContext(ctx, "Gemini fora do alcance", "modelo", modelo, "erro", nomeDoErro(err))
			return RespostaDoModelo{}, indisponivel("Gemini fora do alcance", err)
		}
		slog.InfoContext(ctx, "Gemini fora do alcance: indo para o reserva", "modelo", modelo, "erro", nomeDoErro(err))
		i = len(tentativas) - 2 // o for avança para a última tentativa: o reserva
	}
	return RespostaDoModelo{}, indisponivel("Gemini sem tentativas", nil)
}

// lerGemini: o envelope do Gemini → a escolha (o JSON do esquema vem como texto nas partes do primeiro candidato).
// Entrada = instruções + pedido; saída = o resto do total (resposta e "pensamento", cobrados como saída).
func lerGemini(corpo []byte) (RespostaDoModelo, error) {
	var env struct {
		UsageMetadata struct {
			PromptTokenCount json.RawMessage `json:"promptTokenCount"`
			TotalTokenCount  json.RawMessage `json:"totalTokenCount"`
		} `json:"usageMetadata"`
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text json.RawMessage `json:"text"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason json.RawMessage `json:"finishReason"`
		} `json:"candidates"`
	}
	if err := decodificarUm(corpo, &env); err != nil {
		return RespostaDoModelo{}, indisponivel("Resposta do Gemini fora do formato", err)
	}
	entrada := inteiroLongo(env.UsageMetadata.PromptTokenCount)
	saida := max(0, inteiroLongo(env.UsageMetadata.TotalTokenCount)-entrada)
	var texto strings.Builder
	motivo := "?"
	if len(env.Candidates) > 0 {
		for _, p := range env.Candidates[0].Content.Parts {
			texto.WriteString(comoTexto(p.Text, ""))
		}
		motivo = comoTexto(env.Candidates[0].FinishReason, "?")
	}
	if texto.Len() == 0 {
		return RespostaDoModelo{}, indisponivel("Gemini sem conteúdo ("+motivo+")", nil)
	}
	resposta, err := lerEscolha(texto.String(), entrada, saida)
	if err != nil {
		return RespostaDoModelo{}, indisponivel("Resposta do Gemini fora do formato", err)
	}
	return resposta, nil
}

// inteiroLongo é o asLong(0) do Jackson.
func inteiroLongo(v json.RawMessage) int64 {
	var n json.Number
	if json.Unmarshal(v, &n) != nil {
		return 0
	}
	if i, err := n.Int64(); err == nil {
		return i
	}
	if f, err := n.Float64(); err == nil {
		return int64(f)
	}
	return 0
}

// ---------------------------------------------------------------------------------------------------------------
// DeepSeek

// DeepSeek é o Interpretador pela DeepSeek (POST /chat/completions, compatível com a API da OpenAI). Mesmas regras
// do Gemini; a DeepSeek não aceita esquema JSON, então ele vai no fim da instrução e a saída é
// response_format json_object. Chave em Authorization: Bearer. Ocupado repete uma vez depois de ~1 s; tempo
// esgotado não repete.
type DeepSeek struct {
	cfg     ConfigDeepSeek
	cliente *http.Client
	// Espera antes de repetir (os testes trocam).
	Espera Espera
}

// NovoDeepSeek cria o provedor DeepSeek.
func NovoDeepSeek(c ConfigDeepSeek) *DeepSeek {
	if c.Tempo <= 0 {
		c.Tempo = 25 * time.Second
	}
	return &DeepSeek{cfg: c, cliente: &http.Client{}, Espera: dormir}
}

// Ativo diz se há chave.
func (d *DeepSeek) Ativo() bool { return strings.TrimSpace(d.cfg.Chave) != "" }

// Modelo em uso.
func (d *DeepSeek) Modelo() string { return d.cfg.Modelo }

type mensagemDeepSeek struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type pedidoDeepSeek struct {
	Model          string             `json:"model"`
	Messages       []mensagemDeepSeek `json:"messages"`
	Temperature    int                `json:"temperature"`
	MaxTokens      int                `json:"max_tokens"`
	ResponseFormat struct {
		Type string `json:"type"`
	} `json:"response_format"`
	Stream bool `json:"stream"`
}

// Interpretar manda o pedido à DeepSeek.
func (d *DeepSeek) Interpretar(ctx context.Context, texto string, hoje time.Time, r Repertorio) (RespostaDoModelo, error) {
	esquema, err := jsonSemEscaparHTML(esquemaDe(r))
	if err != nil {
		return RespostaDoModelo{}, err
	}
	mensagem, err := mensagemDoUsuario(texto, r.Contexto)
	if err != nil {
		return RespostaDoModelo{}, err
	}
	sistema := instrucao(hoje, r) + "\nResponda SÓ com um objeto JSON (sem texto fora dele) que siga este esquema JSON:\n" +
		string(esquema) + "\n"
	p := pedidoDeepSeek{Model: d.cfg.Modelo, Messages: []mensagemDeepSeek{{"system", sistema}, {"user", mensagem}},
		MaxTokens: 2000}
	p.ResponseFormat.Type = "json_object"
	pedido, err := jsonSemEscaparHTML(p)
	if err != nil {
		return RespostaDoModelo{}, err
	}
	endereco := strings.TrimRight(d.cfg.URL, "/") + "/chat/completions"
	for tentativa := 1; ; tentativa++ {
		corpo, err := postar(ctx, d.cliente, d.cfg.Tempo, endereco,
			map[string]string{"Authorization": "Bearer " + d.cfg.Chave}, pedido)
		if err == nil {
			if tentativa > 1 {
				slog.InfoContext(ctx, "DeepSeek respondeu", "tentativa", tentativa)
			}
			return lerDeepSeek(corpo)
		}
		var falha *falhaHTTP
		if !errors.As(err, &falha) {
			slog.WarnContext(ctx, "DeepSeek fora do alcance", "modelo", d.cfg.Modelo, "erro", nomeDoErro(err))
			return RespostaDoModelo{}, indisponivel("DeepSeek fora do alcance", err)
		}
		motivo := fmt.Sprintf("DeepSeek respondeu %d", falha.status)
		if !ocupado(falha.status) || tentativa > 1 {
			slog.WarnContext(ctx, "DeepSeek recusou: pedido da LIA sem resposta", "status", falha.status, "modelo", d.cfg.Modelo)
			return RespostaDoModelo{}, indisponivel(motivo, err)
		}
		slog.InfoContext(ctx, "DeepSeek ocupado: tentando de novo", "status", falha.status, "modelo", d.cfg.Modelo)
		if d.Espera(ctx, esperaAntesDeRepetir) != nil {
			return RespostaDoModelo{}, indisponivel(motivo, err)
		}
	}
}

// lerDeepSeek: o envelope da DeepSeek → a escolha (o JSON vem como texto em choices[0].message.content).
func lerDeepSeek(corpo []byte) (RespostaDoModelo, error) {
	var env struct {
		Usage struct {
			PromptTokens     json.RawMessage `json:"prompt_tokens"`
			CompletionTokens json.RawMessage `json:"completion_tokens"`
		} `json:"usage"`
		Choices []struct {
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			FinishReason json.RawMessage `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := decodificarUm(corpo, &env); err != nil {
		return RespostaDoModelo{}, indisponivel("Resposta da DeepSeek fora do formato", err)
	}
	texto, motivo := "", "?"
	if len(env.Choices) > 0 {
		texto = comoTexto(env.Choices[0].Message.Content, "")
		motivo = comoTexto(env.Choices[0].FinishReason, "?")
	}
	if strings.TrimSpace(texto) == "" {
		return RespostaDoModelo{}, indisponivel("DeepSeek sem conteúdo ("+motivo+")", nil)
	}
	resposta, err := lerEscolha(texto, inteiroLongo(env.Usage.PromptTokens), inteiroLongo(env.Usage.CompletionTokens))
	if err != nil {
		return RespostaDoModelo{}, indisponivel("Resposta da DeepSeek fora do formato", err)
	}
	return resposta, nil
}
