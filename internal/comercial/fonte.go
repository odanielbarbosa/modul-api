package comercial

import (
	"bytes"
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

// MinhaReceita é a BaseDeEmpresas pelo Minha Receita (projeto aberto sobre os dados do CNPJ da Receita): busca em
// GET /?uf=&municipio=&cnae=&limit=&cursor= e CNPJ em GET /{cnpj}. Lê só os campos da pessoa jurídica (o qsa, com os
// sócios, é ignorado: LGPD). Para não martelar a instância pública: teto de chamadas por minuto (somando todas as
// empresas) e cache em memória das páginas e dos CNPJs. 429, 5xx, tempo esgotado ou o nosso teto → *FonteIndisponivel.
//
// 429 da fonte: a instância pública trata busca com 2+ filtros (a nossa sempre tem UF e CNAE) como "custosa" e deixa
// passar ~1 por segundo, somando todos os usuários dela; o Retry-After: 60 que ela manda é fixo. Por isso o 429 é
// repetido aqui depois de 1, 2, 3, 4 e 5 s antes de virar erro, e o Retry-After repassado ao front fica em no máximo
// 15 s (como o Java).
type MinhaReceita struct {
	url     string
	http    *http.Client
	relogio relogio.Relogio
	esperar esperar

	mu        sync.Mutex
	fichas    float64
	porMinuto float64
	ultima    time.Time
	cache     map[string]*list.Element
	ordem     *list.List
}

const (
	segundosSemRetryAfter    = 30
	situacaoAtiva            = 2
	tamanhoDoCache           = 10_000
	tempoDoCache             = 6 * time.Hour
	tempoPorChamada          = 12 * time.Second
	retryAfterMaximoNo429    = 15
	paginasDaFontePorBusca   = 2
	maximoPorPaginaDaFonte   = 1000
	tempoPorBusca            = 20 * time.Second
	urlPadraoDoMinhaReceita  = "https://minhareceita.org"
	chamadasPorMinutoPadrao  = 60
	tamanhoMaximoDaResposta  = 8 << 20
	retryAfterMaximoDaFonte  = 300
	esperaMaximaAoAcasoEmMs  = 500
	respostaForaDoFormato    = "Resposta da base pública fora do formato"
	baseForaDoAlcance        = "Base pública fora do alcance"
	tetoDeChamadasAtingido   = "Teto de chamadas à base pública"
	prefixoDaChaveDeBusca    = "busca|"
	prefixoDaChaveDoCnpj     = "cnpj|"
	cabecalhoDoTempoDeEspera = "Retry-After"
)

// esperasNo429 são as esperas antes de repetir o que a fonte recusou com 429 (~15 s no total).
var esperasNo429 = []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second}

// esperasDoTrabalho são as esperas entre as consultas a uma busca que a fonte pôs na fila (202, ~15 s no total).
var esperasDoTrabalho = []time.Duration{500 * time.Millisecond, time.Second, 1500 * time.Millisecond, 2 * time.Second,
	2 * time.Second, 2 * time.Second, 3 * time.Second, 3 * time.Second}

type guardado struct {
	chave string
	ate   time.Time
	valor any
}

// NovaMinhaReceita cria a fonte; url vazia = a instância pública; chamadasPorMinuto <= 0 = 60.
func NovaMinhaReceita(endereco string, chamadasPorMinuto int, r relogio.Relogio) *MinhaReceita {
	if strings.TrimSpace(endereco) == "" {
		endereco = urlPadraoDoMinhaReceita
	}
	if chamadasPorMinuto <= 0 {
		chamadasPorMinuto = chamadasPorMinutoPadrao
	}
	return &MinhaReceita{
		url: strings.TrimRight(endereco, "/"), http: &http.Client{Timeout: tempoPorChamada}, relogio: r, esperar: dormir,
		fichas: float64(chamadasPorMinuto), porMinuto: float64(chamadasPorMinuto), ultima: r.Agora(),
		cache: map[string]*list.Element{}, ordem: list.New(),
	}
}

// Buscar lê a fonte, que não filtra a situação cadastral nem a data de abertura (nem ordena), então pede mais do que o
// limite e devolve só as que o filtro aceita; se a página veio quase toda de fora, lê mais uma (com o filtro de abertura,
// até o dobro de páginas). No município pede páginas maiores, para caber a cidade inteira em poucas. Depois da primeira
// página, falha ou demora da fonte não perde o que já veio: o cursor continua dali.
func (f *MinhaReceita) Buscar(ctx context.Context, filtro FiltroDaBusca) (ResultadoDaBusca, error) {
	pedidas := filtro.Limite * 2
	if filtro.MunicipioIBGE != 0 {
		pedidas *= 2
	}
	pedidas = min(maximoPorPaginaDaFonte, pedidas)
	paginas := paginasDaFontePorBusca
	if filtro.filtraAbertura() {
		paginas *= 2
	}
	inicio := f.relogio.Agora()
	resultado := ResultadoDaBusca{Empresas: []Empresa{}}
	cursor := filtro.Cursor
	for pagina := range paginas {
		if pagina > 0 && f.relogio.Agora().Sub(inicio) > tempoPorBusca {
			break
		}
		lida, err := f.paginaDaFonte(ctx, filtro, cursor, pedidas)
		if err != nil {
			if len(resultado.Empresas) > 0 {
				break
			}
			return ResultadoDaBusca{}, err
		}
		for _, e := range lida.Empresas {
			if filtro.aceita(e) {
				resultado.Empresas = append(resultado.Empresas, e)
			}
		}
		cursor = lida.ProximoCursor
		if cursor == "" || len(resultado.Empresas) >= max(1, filtro.Limite/2) {
			break
		}
	}
	resultado.ProximoCursor = cursor
	return resultado, nil
}

func (f *MinhaReceita) paginaDaFonte(ctx context.Context, filtro FiltroDaBusca, cursor string, limite int) (ResultadoDaBusca, error) {
	chave := fmt.Sprintf("%s%s|%d|%s|%s|%d", prefixoDaChaveDeBusca, filtro.UF, filtro.MunicipioIBGE, filtro.Cnae, cursor, limite)
	if v, ok := f.doCache(chave); ok {
		return v.(ResultadoDaBusca), nil
	}
	q := url.Values{}
	q.Set("uf", filtro.UF)
	q.Set("cnae", filtro.Cnae)
	q.Set("limit", strconv.Itoa(limite))
	if filtro.MunicipioIBGE != 0 {
		q.Set("municipio", strconv.Itoa(filtro.MunicipioIBGE))
	}
	if cursor != "" {
		q.Set("cursor", cursor)
	}
	corpo, achou, err := f.chamar(ctx, f.url+"/?"+q.Encode())
	if err != nil {
		return ResultadoDaBusca{}, err
	}
	if !achou {
		return ResultadoDaBusca{}, &FonteIndisponivel{Motivo: "Base pública respondeu 404", Segundos: segundosSemRetryAfter}
	}
	if corpo, err = f.esperarTrabalho(ctx, corpo); err != nil {
		return ResultadoDaBusca{}, err
	}
	r, err := lerBusca(corpo, limite)
	if err != nil {
		return ResultadoDaBusca{}, err
	}
	// Salvar no funil o que acabou de aparecer na busca não gasta outra chamada: a página já traz a empresa inteira.
	// As inativas não servem a nenhuma busca: ficam fora do cache.
	r.Empresas = slices.DeleteFunc(r.Empresas, func(e Empresa) bool { return !e.Ativa })
	for _, e := range r.Empresas {
		f.guardar(prefixoDaChaveDoCnpj+e.CNPJ, empresaNoCache{e, true})
	}
	f.guardar(chave, r)
	return r, nil
}

// esperarTrabalho devolve o corpo da busca. As mais pesadas (toda busca com município) a fonte põe numa fila e responde
// 202 {"job": "..."}; o resultado sai em GET /?job=, que repete o {"job"} enquanto não termina. Sem isto a resposta
// parecia uma busca sem empresas.
func (f *MinhaReceita) esperarTrabalho(ctx context.Context, corpo []byte) ([]byte, error) {
	for tentativa := 0; ; tentativa++ {
		var na struct {
			Job  string          `json:"job"`
			Data json.RawMessage `json:"data"`
		}
		if err := decodificar(corpo, &na); err != nil {
			return nil, err
		}
		if na.Data != nil {
			return corpo, nil
		}
		if na.Job == "" {
			return nil, &FonteIndisponivel{Motivo: respostaForaDoFormato, Segundos: segundosSemRetryAfter}
		}
		if tentativa >= len(esperasDoTrabalho) {
			slog.WarnContext(ctx, "base pública (Minha Receita) não terminou a busca a tempo")
			return nil, &FonteIndisponivel{Motivo: "Busca ainda na fila da base pública", Segundos: retryAfterMaximoNo429}
		}
		if err := f.esperar(ctx, esperasDoTrabalho[tentativa]); err != nil {
			return nil, &FonteIndisponivel{Motivo: baseForaDoAlcance, Segundos: segundosSemRetryAfter}
		}
		novo, achou, err := f.chamarComRepeticao(ctx, f.url+"/?"+url.Values{"job": {na.Job}}.Encode(), false)
		if err != nil {
			return nil, err
		}
		if !achou {
			return nil, &FonteIndisponivel{Motivo: "Base pública perdeu a busca da fila", Segundos: retryAfterMaximoNo429}
		}
		corpo = novo
	}
}

type empresaNoCache struct {
	empresa Empresa
	achou   bool
}

// PorCnpj lê a empresa na fonte (404 = não conhece).
func (f *MinhaReceita) PorCnpj(ctx context.Context, cnpj string) (Empresa, bool, error) {
	chave := prefixoDaChaveDoCnpj + cnpj
	if v, ok := f.doCache(chave); ok {
		e := v.(empresaNoCache)
		return e.empresa, e.achou, nil
	}
	corpo, achou, err := f.chamar(ctx, f.url+"/"+cnpj)
	if err != nil {
		return Empresa{}, false, err
	}
	var e Empresa
	if achou {
		var bruto map[string]any
		if err := decodificar(corpo, &bruto); err != nil {
			return Empresa{}, false, err
		}
		e, achou = empresaDoJSON(bruto)
	}
	f.guardar(chave, empresaNoCache{e, achou})
	return e, achou, nil
}

// chamar faz o GET repetindo o 429 depois das esperasNo429. Falso = 404.
func (f *MinhaReceita) chamar(ctx context.Context, endereco string) ([]byte, bool, error) {
	return f.chamarComRepeticao(ctx, endereco, true)
}

// chamarComRepeticao: conta diz se a chamada entra no nosso teto (perguntar por uma busca que está na fila não entra).
func (f *MinhaReceita) chamarComRepeticao(ctx context.Context, endereco string, conta bool) ([]byte, bool, error) {
	for tentativa := 0; ; tentativa++ {
		corpo, achou, err := f.chamarUmaVez(ctx, endereco, conta)
		var limite *limiteDaFonte
		ehLimite := errors.As(err, &limite)
		if !ehLimite {
			return corpo, achou, err
		}
		if tentativa >= len(esperasNo429) {
			slog.WarnContext(ctx, "base pública (Minha Receita) respondeu 429", "tentativas", tentativa+1)
			return nil, false, &limite.FonteIndisponivel
		}
		// Ao acaso só para não cair no mesmo instante que os outros clientes da fonte (não é segredo).
		espera := esperasNo429[tentativa] + time.Duration(rand.IntN(esperaMaximaAoAcasoEmMs))*time.Millisecond //nolint:gosec
		slog.InfoContext(ctx, "base pública (Minha Receita) respondeu 429; tentando de novo", "segundos", espera.Seconds())
		if err := f.esperar(ctx, espera); err != nil {
			return nil, false, &limite.FonteIndisponivel
		}
	}
}

// limiteDaFonte é o sinal interno do 429 (chamar repete).
type limiteDaFonte struct{ FonteIndisponivel }

func (f *MinhaReceita) chamarUmaVez(ctx context.Context, endereco string, conta bool) ([]byte, bool, error) {
	if conta {
		if espera, ok := f.consumirFicha(); !ok {
			return nil, false, &FonteIndisponivel{Motivo: tetoDeChamadasAtingido, Segundos: int(math.Ceil(espera.Seconds()))}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endereco, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := f.http.Do(req)
	if err != nil {
		slog.WarnContext(ctx, "base pública (Minha Receita) fora do alcance", "erro", err.Error())
		return nil, false, &FonteIndisponivel{Motivo: baseForaDoAlcance, Segundos: segundosSemRetryAfter}
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, false, nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, false, &limiteDaFonte{FonteIndisponivel{Motivo: "Base pública respondeu 429",
			Segundos: min(retryAfterMaximoNo429, retryAfter(resp))}}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		slog.WarnContext(ctx, "base pública (Minha Receita) respondeu erro", "status", resp.StatusCode)
		return nil, false, &FonteIndisponivel{Motivo: "Base pública respondeu " + strconv.Itoa(resp.StatusCode),
			Segundos: retryAfter(resp)}
	}
	corpo, err := io.ReadAll(io.LimitReader(resp.Body, tamanhoMaximoDaResposta))
	if err != nil {
		return nil, false, &FonteIndisponivel{Motivo: baseForaDoAlcance, Segundos: segundosSemRetryAfter}
	}
	return corpo, true, nil
}

func retryAfter(resp *http.Response) int {
	v, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get(cabecalhoDoTempoDeEspera)))
	if err != nil {
		return segundosSemRetryAfter
	}
	return min(retryAfterMaximoDaFonte, v)
}

// consumirFicha é o balde do teto (enche de novo aos poucos, porMinuto fichas por minuto). Sem ficha, devolve quanto
// falta para a próxima.
func (f *MinhaReceita) consumirFicha() (time.Duration, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	agora := f.relogio.Agora()
	if passou := agora.Sub(f.ultima); passou > 0 {
		f.fichas = min(f.porMinuto, f.fichas+passou.Minutes()*f.porMinuto)
	}
	f.ultima = agora
	if f.fichas >= 1 {
		f.fichas--
		return 0, true
	}
	return time.Duration((1 - f.fichas) / f.porMinuto * float64(time.Minute)), false
}

func (f *MinhaReceita) doCache(chave string) (any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	el, ok := f.cache[chave]
	if !ok {
		return nil, false
	}
	g := el.Value.(*guardado)
	if !g.ate.After(f.relogio.Agora()) {
		return nil, false
	}
	f.ordem.MoveToBack(el)
	return g.valor, true
}

func (f *MinhaReceita) guardar(chave string, valor any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g := &guardado{chave: chave, ate: f.relogio.Agora().Add(tempoDoCache), valor: valor}
	if el, ok := f.cache[chave]; ok {
		el.Value = g
		f.ordem.MoveToBack(el)
	} else {
		f.cache[chave] = f.ordem.PushBack(g)
	}
	for f.ordem.Len() > tamanhoDoCache {
		mais := f.ordem.Front()
		f.ordem.Remove(mais)
		delete(f.cache, mais.Value.(*guardado).chave)
	}
}

func decodificar(corpo []byte, destino any) error {
	d := json.NewDecoder(bytes.NewReader(corpo))
	d.UseNumber()
	if err := d.Decode(destino); err != nil {
		return &FonteIndisponivel{Motivo: respostaForaDoFormato, Segundos: segundosSemRetryAfter}
	}
	return nil
}

// lerBusca lê {"data": [...], "cursor": "..."}; página incompleta ou sem cursor = a última.
func lerBusca(corpo []byte, limite int) (ResultadoDaBusca, error) {
	var raiz struct {
		Data   []map[string]any `json:"data"`
		Cursor any              `json:"cursor"`
	}
	if err := decodificar(corpo, &raiz); err != nil {
		return ResultadoDaBusca{}, err
	}
	r := ResultadoDaBusca{Empresas: []Empresa{}}
	for _, item := range raiz.Data {
		if e, ok := empresaDoJSON(item); ok {
			r.Empresas = append(r.Empresas, e)
		}
	}
	if cursor := textoDoJSON(raiz.Cursor); cursor != "" && len(raiz.Data) >= limite {
		r.ProximoCursor = cursor
	}
	return r, nil
}

// empresaDoJSON é uma empresa da fonte, só com os dados da pessoa jurídica; CNPJ inválido = ignorada.
func empresaDoJSON(e map[string]any) (Empresa, bool) {
	cnpj := somenteDigitos(textoDoJSON(e["cnpj"]))
	if !cnpjValido(cnpj) {
		return Empresa{}, false
	}
	cnae := ""
	if d := somenteDigitos(textoDoJSON(e["cnae_fiscal"])); d != "" {
		if v, err := strconv.ParseInt(d, 10, 64); err == nil {
			cnae = fmt.Sprintf("%07d", v)
		}
	}
	ibge := 0
	if v, ok := e["codigo_municipio_ibge"].(json.Number); ok {
		if i, err := v.Int64(); err == nil {
			ibge = int(i)
		}
	}
	situacao := 0
	if v, ok := e["situacao_cadastral"].(json.Number); ok {
		if i, err := v.Int64(); err == nil {
			situacao = int(i)
		}
	}
	capital := int64(0)
	if v, ok := e["capital_social"].(json.Number); ok {
		if f, err := v.Float64(); err == nil && f > 0 && f < math.MaxInt32*1000 {
			capital = int64(f)
		}
	}
	mei, _ := e["opcao_pelo_mei"].(bool)
	abertura := ""
	if d, ok := lerData(textoDoJSON(e["data_inicio_atividade"])); ok {
		abertura = d.String()
	}
	return Empresa{
		CNPJ: cnpj, RazaoSocial: textoDoJSON(e["razao_social"]), NomeFantasia: textoDoJSON(e["nome_fantasia"]),
		CnaeCodigo: cnae, CnaeDescricao: textoDoJSON(e["cnae_fiscal_descricao"]), Municipio: textoDoJSON(e["municipio"]),
		MunicipioIBGE: ibge, UF: textoDoJSON(e["uf"]), Telefone: telefone(textoDoJSON(e["ddd_telefone_1"])),
		Email: strings.ToLower(textoDoJSON(e["email"])), Porte: textoDoJSON(e["porte"]), DataAbertura: abertura,
		Ativa: situacao == situacaoAtiva, CapitalSocial: capital, MEI: mei,
	}.normalizada(), true
}

func textoDoJSON(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	}
	return ""
}

// telefone: "4799840438" → "(47) 9984-0438"; o que não for número de telefone passa como veio.
func telefone(bruto string) string {
	d := somenteDigitos(bruto)
	switch len(d) {
	case 10:
		return "(" + d[:2] + ") " + d[2:6] + "-" + d[6:]
	case 11:
		return "(" + d[:2] + ") " + d[2:7] + "-" + d[7:]
	}
	return bruto
}

// ---------------------------------------------------------------------------------------------------------------
// Base de exemplo

// BaseDeExemplo é a base sem rede (MODUL_COMERCIAL_FONTE=exemplo): testes e dev offline. Cada busca devolve empresas
// fictícias e determinísticas do ramo e local pedidos (CNPJs válidos, gerados), em 2 páginas; o CNPJ de qualquer uma
// volta pelo PorCnpj. CNPJ fora do padrão gerado = não encontrado.
type BaseDeExemplo struct{}

const paginasDoExemplo = 2

// Buscar devolve a página do exemplo.
func (BaseDeExemplo) Buscar(_ context.Context, f FiltroDaBusca) (ResultadoDaBusca, error) {
	pagina := 0
	if f.Cursor != "" {
		pagina, _ = strconv.Atoi(strings.Map(func(r rune) rune {
			if r < '0' || r > '9' {
				return '0'
			}
			return r
		}, f.Cursor))
	}
	municipio := "null"
	if f.MunicipioIBGE != 0 {
		municipio = strconv.Itoa(f.MunicipioIBGE)
	}
	semente := hashDoJava(f.Cnae+f.UF+municipio) % 90_000
	if semente < 0 {
		semente += 90_000
	}
	r := ResultadoDaBusca{Empresas: []Empresa{}}
	for i := range f.Limite {
		numero := int(semente)*10 + pagina*f.Limite + i
		e := empresaDeExemplo(cnpjDeExemplo(numero%10_000_000), f.Cnae, f.UF, f.MunicipioIBGE)
		if f.aceita(e) {
			r.Empresas = append(r.Empresas, e)
		}
	}
	if pagina+1 < paginasDoExemplo {
		r.ProximoCursor = strconv.Itoa(pagina + 1)
	}
	return r, nil
}

// PorCnpj devolve a empresa de um CNPJ gerado (9xxxxxxx0001xx).
func (BaseDeExemplo) PorCnpj(_ context.Context, cnpj string) (Empresa, bool, error) {
	if !strings.HasPrefix(cnpj, "9") || cnpj[8:12] != "0001" {
		return Empresa{}, false, nil
	}
	return empresaDeExemplo(cnpj, "6911701", "SC", 4209102), true, nil
}

func empresaDeExemplo(cnpj, cnae, uf string, municipioIBGE int) Empresa {
	numero := cnpj[1:8]
	n, _ := strconv.Atoi(numero)
	e := Empresa{CNPJ: cnpj, RazaoSocial: "EMPRESA DE EXEMPLO " + numero + " LTDA", NomeFantasia: "Exemplo " + numero,
		CnaeCodigo: cnae, CnaeDescricao: catalogo().cnaePorCodigo[cnae].Descricao, MunicipioIBGE: municipioIBGE, UF: uf,
		Telefone: "(47) 3000-" + numero[3:], Email: "contato" + numero + "@exemplo.com.br", Porte: "MICRO EMPRESA",
		DataAbertura: novaData(2000+n%27, time.Month(1+n%12), 1+n%28).String(), Ativa: true}
	if m, ok := catalogo().municipioIBGE[municipioIBGE]; ok {
		e.Municipio = strings.ToUpper(m.Nome)
	}
	return e.normalizada()
}

// cnpjDeExemplo é um CNPJ válido de matriz (0001) a partir do número da empresa (até 7 dígitos).
func cnpjDeExemplo(numero int) string {
	base := fmt.Sprintf("9%07d0001", numero)
	com13 := base + string(digitoDoCnpj(base+"00", 12))
	return com13 + string(digitoDoCnpj(com13+"0", 13))
}

// hashDoJava é o String.hashCode do Java (UTF-16), para o exemplo dar as mesmas empresas que lá.
func hashDoJava(s string) int32 {
	var h int32
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			h = 31*h + 0xD800 + r>>10
			h = 31*h + 0xDC00 + r&0x3FF
			continue
		}
		h = 31*h + r
	}
	return h
}
