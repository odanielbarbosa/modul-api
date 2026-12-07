package contratos

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

// VariacaoMensal é a variação de um mês (Mes = o dia 1 do mês), em % e como texto decimal ("0.39" = 0,39%).
type VariacaoMensal struct {
	Mes        Data
	Percentual string
}

// SerieDeIndices dá as variações mensais publicadas de um índice entre dois meses (inclusive), em ordem de mês; mês
// ainda não publicado não vem. Falso = sem série para o índice (NENHUM, OUTRO) ou fonte indisponível.
type SerieDeIndices interface {
	VariacoesMensais(ctx context.Context, indice string, de, ate Data) ([]VariacaoMensal, bool)
}

// NovaSerie escolhe a série pela configuração (MODUL_CONTRATOS_INDICES_FONTE): "exemplo" ou o Banco Central.
func NovaSerie(cfg Config, r relogio.Relogio) SerieDeIndices {
	if cfg.FonteDosIndices == "exemplo" {
		return SerieDeExemplo{Relogio: r}
	}
	url := cfg.URLDosIndices
	if url == "" {
		url = "https://api.bcb.gov.br/dados/serie"
	}
	return NovaSerieDoBancoCentral(url, r)
}

// temSerie diz se o índice tem série pública (IPCA, IGP-M, INPC).
func temSerie(indice string) bool { return indice == IPCA || indice == IGPM || indice == INPC }

// ---------------------------------------------------------------------------------------------------------------
// Variação acumulada em 12 meses

const (
	mesesDaVariacao = 12
	// janelaEmMeses: quantos meses antes da data-base a busca olha (acha 12 seguidos mesmo com a data-base longe).
	janelaEmMeses = 24
	// precisao é o MathContext.DECIMAL64 do Java: 16 dígitos significativos.
	precisao = 16
)

// variacaoAcumulada é o acumulado de 12 meses (de e ate = o dia 1 do mês), em centésimos de ponto (4,91% = 491).
type variacaoAcumulada struct {
	indice     string
	centesimos int64
	de, ate    Data
}

// dozeMesesAntes são os 12 meses publicados mais recentes que terminam antes do mês da data-base (data-base em
// março/2026 = de março/2025 a fevereiro/2026). Nil sem série, com a fonte indisponível ou sem 12 seguidos.
func dozeMesesAntes(ctx context.Context, indice string, dataBase Data, serie SerieDeIndices) *variacaoAcumulada {
	if !temSerie(indice) || serie == nil {
		return nil
	}
	ate := dataBase.PrimeiroDoMes().MaisMeses(-1)
	de := ate.MaisMeses(-(janelaEmMeses - 1))
	meses, ok := serie.VariacoesMensais(ctx, indice, de, ate)
	if !ok {
		return nil
	}
	return compor(indice, meses)
}

// numero é um decimal (dígitos × 10^-escala) para a conta do fator.
type numero struct {
	digitos *big.Int
	escala  int
}

// arredondarPrecisao corta em 16 dígitos significativos, meio para o par (o DECIMAL64 do Java).
func (x numero) arredondarPrecisao() numero {
	for {
		texto := new(big.Int).Abs(x.digitos).String()
		sobra := len(texto) - precisao
		if sobra <= 0 {
			return x
		}
		den := potencia10(sobra)
		q, r := new(big.Int).QuoRem(new(big.Int).Abs(x.digitos), den, new(big.Int))
		c := new(big.Int).Mul(r, big.NewInt(2)).Cmp(den)
		if c > 0 || (c == 0 && q.Bit(0) == 1) {
			q.Add(q, big.NewInt(1))
		}
		if x.digitos.Sign() < 0 {
			q.Neg(q)
		}
		x = numero{q, x.escala - sobra}
	}
}

// compor compõe os 12 últimos meses seguidos da lista; nil se não houver 12 seguidos no fim.
func compor(indice string, meses []VariacaoMensal) *variacaoAcumulada {
	if len(meses) < mesesDaVariacao {
		return nil
	}
	ultimos := meses[len(meses)-mesesDaVariacao:]
	fator := numero{big.NewInt(1), 0}
	esperado := ultimos[0].Mes
	for _, mes := range ultimos {
		p, ok := lerDecimal(strings.TrimSpace(mes.Percentual))
		if !mes.Mes.Igual(esperado) || !ok {
			return nil
		}
		// 1 + p/100
		escala := p.escala + 2
		var termo numero
		if escala >= 0 {
			termo = numero{new(big.Int).Add(potencia10(escala), p.digitos), escala}
		} else {
			termo = numero{new(big.Int).Add(big.NewInt(1), new(big.Int).Mul(p.digitos, potencia10(-escala))), 0}
		}
		fator = numero{new(big.Int).Mul(fator.digitos, termo.digitos), fator.escala + termo.escala}.arredondarPrecisao()
		esperado = esperado.MaisMeses(1)
	}
	// (fator - 1) × 100 com 2 casas, meio para cima: centésimos = (d - 10^e) × 10^4 / 10^e
	var num, den *big.Int
	if fator.escala >= 0 {
		num = new(big.Int).Mul(new(big.Int).Sub(fator.digitos, potencia10(fator.escala)), big.NewInt(10_000))
		den = potencia10(fator.escala)
	} else {
		v := new(big.Int).Mul(fator.digitos, potencia10(-fator.escala))
		num, den = new(big.Int).Mul(new(big.Int).Sub(v, big.NewInt(1)), big.NewInt(10_000)), big.NewInt(1)
	}
	return &variacaoAcumulada{indice: indice, centesimos: arredondarMeioParaCima(num, den).Int64(),
		de: ultimos[0].Mes, ate: ultimos[len(ultimos)-1].Mes}
}

// ---------------------------------------------------------------------------------------------------------------
// Série de exemplo

// SerieDeExemplo é a série fixa da demonstração (o SerieDeIndicesDeExemplo do Java): IPCA 0,40%, IGP-M 0,50% e
// INPC 0,30% ao mês, publicados até o mês passado.
type SerieDeExemplo struct{ Relogio relogio.Relogio }

var mensalDeExemplo = map[string]string{IPCA: "0.40", IGPM: "0.50", INPC: "0.30"}

// VariacoesMensais da série fixa.
func (s SerieDeExemplo) VariacoesMensais(_ context.Context, indice string, de, ate Data) ([]VariacaoMensal, bool) {
	mensal, ok := mensalDeExemplo[indice]
	if !ok {
		return nil, false
	}
	ultimoPublicado := hojeEm(s.Relogio.Agora()).PrimeiroDoMes().MaisMeses(-1)
	meses := []VariacaoMensal{}
	for mes := de.PrimeiroDoMes(); !mes.Depois(ate) && !mes.Depois(ultimoPublicado); mes = mes.MaisMeses(1) {
		meses = append(meses, VariacaoMensal{Mes: mes, Percentual: mensal})
	}
	return meses, true
}

// ---------------------------------------------------------------------------------------------------------------
// Banco Central (SGS)

var codigosDoSGS = map[string]int{IPCA: 433, IGPM: 189, INPC: 188}

const (
	tamanhoDoCache   = 200
	validadeDoAcerto = 12 * time.Hour
	validadeDaFalha  = 10 * time.Minute
)

// SerieDoBancoCentral lê as séries do SGS do Banco Central
// ({url}/bcdata.sgs.{codigo}/dados?formato=json&dataInicial=dd/MM/yyyy&dataFinal=dd/MM/yyyy), com cache: 12 h
// quando acha, 10 min quando falha (até 200 consultas guardadas). Qualquer falha (rede, status, tempo, formato)
// vira "indisponível": a série é só sugestão.
type SerieDoBancoCentral struct {
	url     string
	http    *http.Client
	relogio relogio.Relogio

	mu    sync.Mutex
	cache map[string]guardado
	ordem []string
}

type guardado struct {
	ate   time.Time
	meses []VariacaoMensal
	ok    bool
}

// NovaSerieDoBancoCentral cria a série com tempo máximo de 5 s por consulta.
func NovaSerieDoBancoCentral(url string, r relogio.Relogio) *SerieDoBancoCentral {
	return &SerieDoBancoCentral{url: strings.TrimRight(url, "/"), http: &http.Client{Timeout: 5 * time.Second},
		relogio: r, cache: map[string]guardado{}}
}

// VariacoesMensais consulta (ou acha no cache) a série do índice.
func (s *SerieDoBancoCentral) VariacoesMensais(ctx context.Context, indice string, de, ate Data) ([]VariacaoMensal, bool) {
	codigo, ok := codigosDoSGS[indice]
	if !ok || de.Zero() || ate.Zero() || de.Depois(ate) {
		return nil, false
	}
	chave := fmt.Sprintf("%d|%s|%s", codigo, de.mesBr(), ate.mesBr())
	agora := s.relogio.Agora()
	s.mu.Lock()
	if g, achou := s.cache[chave]; achou && g.ate.After(agora) {
		s.mu.Unlock()
		return g.meses, g.ok
	}
	s.mu.Unlock()
	meses, err := s.buscar(ctx, codigo, de, ate)
	validade := validadeDoAcerto
	if err != nil {
		slog.WarnContext(ctx, "contratos: série do Banco Central indisponível", "serie", codigo, "erro", err.Error())
		validade = validadeDaFalha
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, achou := s.cache[chave]; !achou {
		s.ordem = append(s.ordem, chave)
	}
	s.cache[chave] = guardado{ate: agora.Add(validade), meses: meses, ok: err == nil}
	for len(s.ordem) > tamanhoDoCache {
		delete(s.cache, s.ordem[0])
		s.ordem = s.ordem[1:]
	}
	return meses, err == nil
}

func (s *SerieDoBancoCentral) buscar(ctx context.Context, codigo int, de, ate Data) ([]VariacaoMensal, error) {
	endereco := fmt.Sprintf("%s/bcdata.sgs.%d/dados?formato=json&dataInicial=%s&dataFinal=%s", s.url, codigo,
		de.PrimeiroDoMes().br(), ate.UltimoDoMes().br())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endereco, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	corpo, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	return lerSerie(corpo, de, ate)
}

// lerSerie lê [{"data": "dd/MM/yyyy", "valor": "0.56"}, ...]: variações por mês, ordenadas, só dentro do período.
func lerSerie(corpo []byte, de, ate Data) ([]VariacaoMensal, error) {
	var itens []struct {
		Data  string `json:"data"`
		Valor string `json:"valor"`
	}
	if err := json.Unmarshal(corpo, &itens); err != nil {
		return nil, fmt.Errorf("resposta do SGS fora do formato: %w", err)
	}
	porMes := map[string]VariacaoMensal{}
	for _, item := range itens {
		t, err := time.Parse("02/01/2006", item.Data)
		if err != nil {
			return nil, fmt.Errorf("data do SGS: %w", err)
		}
		valor := strings.TrimSpace(item.Valor)
		if _, ok := lerDecimal(valor); !ok {
			return nil, fmt.Errorf("valor do SGS: %q", item.Valor)
		}
		mes := novaData(t.Year(), t.Month(), 1)
		if !mes.Antes(de.PrimeiroDoMes()) && !mes.Depois(ate.PrimeiroDoMes()) {
			porMes[mes.String()] = VariacaoMensal{Mes: mes, Percentual: valor}
		}
	}
	meses := make([]VariacaoMensal, 0, len(porMes))
	for _, v := range porMes {
		meses = append(meses, v)
	}
	sort.Slice(meses, func(i, j int) bool { return meses[i].Mes.Antes(meses[j].Mes) })
	return meses, nil
}
