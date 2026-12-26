package comercial

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

const paginaDaFonte = `{"data":[
 {"cnpj":"11444777000161","razao_social":"PADARIA BOM PAO LTDA","nome_fantasia":"","cnae_fiscal":1091102,
  "cnae_fiscal_descricao":"Padaria","municipio":"BLUMENAU","codigo_municipio_ibge":4202404,"uf":"SC",
  "ddd_telefone_1":"4799840438","email":"CONTATO@BOMPAO.COM.BR","porte":"MICRO EMPRESA",
  "data_inicio_atividade":"2015-03-10","situacao_cadastral":2,"qsa":[{"nome_socio":"FULANO"}]},
 {"cnpj":"11222333000181","razao_social":"BAIXADA LTDA","cnae_fiscal":"0111301","situacao_cadastral":8},
 {"cnpj":"00000000000000","razao_social":"INVALIDO"}
],"cursor":"abc"}`

func fonteDeTeste(t *testing.T, h http.HandlerFunc) (*MinhaReceita, *relogio.Fixo, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	r := relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	f := NovaMinhaReceita(srv.URL, 30, r)
	esperas := &[]time.Duration{}
	f.esperar = func(_ context.Context, d time.Duration) error {
		*esperas = append(*esperas, d)
		return nil
	}
	return f, r, esperas
}

func TestMinhaReceitaBuscaEPorCnpj(t *testing.T) {
	var chamadas atomic.Int32
	f, _, _ := fonteDeTeste(t, func(w http.ResponseWriter, r *http.Request) {
		chamadas.Add(1)
		switch r.URL.Path {
		case "/":
			q := r.URL.Query()
			if q.Get("uf") != "SC" || q.Get("cnae") != "1091102" || q.Get("limit") != "8" || q.Get("municipio") != "4202404" {
				t.Errorf("consulta: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(paginaDaFonte))
		case "/45997418000153":
			_, _ = w.Write([]byte(`{"cnpj":"45997418000153","razao_social":"PADARIA","situacao_cadastral":2,"capital_social":50000.5,"opcao_pelo_mei":true}`))
		default:
			http.NotFound(w, r)
		}
	})
	ctx := context.Background()
	filtro := FiltroDaBusca{UF: "SC", Cnae: "1091102", MunicipioIBGE: 4202404, Limite: 2}
	r, err := f.Buscar(ctx, filtro)
	if err != nil {
		t.Fatal(err)
	}
	// 3 itens < 8 pedidos (no município, páginas maiores): a fonte acabou (sem cursor); só a ativa entra.
	if len(r.Empresas) != 1 || r.ProximoCursor != "" {
		t.Fatalf("busca: %+v", r)
	}
	e := r.Empresas[0]
	if e.CnaeCodigo != "1091102" || e.Telefone != "(47) 9984-0438" || e.Email != "contato@bompao.com.br" ||
		e.NomeFantasia != "" || e.MunicipioIBGE != 4202404 || e.DataAbertura != "2015-03-10" || !e.Ativa {
		t.Fatalf("empresa: %+v", e)
	}
	if _, err := f.Buscar(ctx, filtro); err != nil || chamadas.Load() != 1 {
		t.Fatalf("cache: %d chamadas, %v", chamadas.Load(), err)
	}
	// A empresa que veio na busca não gasta outra chamada; a que não veio é consultada.
	if e, ok, err := f.PorCnpj(ctx, "11444777000161"); err != nil || !ok || e.RazaoSocial != "PADARIA BOM PAO LTDA" || chamadas.Load() != 1 {
		t.Fatalf("por CNPJ, da busca: %+v %v %v (%d chamadas)", e, ok, err, chamadas.Load())
	}
	if e, ok, err := f.PorCnpj(ctx, "45997418000153"); err != nil || !ok || e.RazaoSocial != "PADARIA" || e.CapitalSocial != 50000 || !e.MEI {
		t.Fatalf("por CNPJ: %+v %v %v", e, ok, err)
	}
	if _, ok, err := f.PorCnpj(ctx, "11222333000181"); err != nil || ok {
		t.Fatalf("404 = não encontrada: %v %v", ok, err)
	}
}

func TestMinhaReceitaEsperaABuscaDaFila(t *testing.T) {
	var consultas atomic.Int32
	f, _, esperas := fonteDeTeste(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("job") == "J1" && consultas.Add(1) > 2 {
			_, _ = w.Write([]byte(paginaDaFonte))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"job":"J1"}`))
	})
	filtro := FiltroDaBusca{UF: "SC", Cnae: "1091102", MunicipioIBGE: 4202404, Limite: 2}
	r, err := f.Buscar(context.Background(), filtro)
	if err != nil || len(r.Empresas) != 1 || len(*esperas) != 3 || consultas.Load() != 3 {
		t.Fatalf("na fila: %+v %v esperas %v", r, err, *esperas)
	}

	// Nunca termina: 503 com Retry-After, nunca "nenhuma empresa", e nada fica no cache.
	f, _, _ = fonteDeTeste(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"job":"J1"}`))
	})
	var fonte *FonteIndisponivel
	for range 2 {
		if _, err = f.Buscar(context.Background(), filtro); !errors.As(err, &fonte) || fonte.Segundos != 15 {
			t.Fatalf("fila sem fim: %v", err)
		}
	}
}

func TestMinhaReceitaFalhaDepoisDaPrimeiraPagina(t *testing.T) {
	pagina := `{"data":[{"cnpj":"11444777000161","situacao_cadastral":2,"data_inicio_atividade":"2015-03-10"},` +
		strings.TrimSuffix(strings.Repeat(`{"cnpj":"0"},`, 19), ",") + `],"cursor":"abc"}`
	f, _, _ := fonteDeTeste(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") != "" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(pagina))
	})
	r, err := f.Buscar(context.Background(), FiltroDaBusca{UF: "SC", Cnae: "1091102", Limite: 10})
	if err != nil || len(r.Empresas) != 1 || r.ProximoCursor != "abc" {
		t.Fatalf("o que já veio: %+v %v", r, err)
	}
}

func TestMinhaReceitaRepeteO429(t *testing.T) {
	var chamadas atomic.Int32
	f, _, esperas := fonteDeTeste(t, func(w http.ResponseWriter, _ *http.Request) {
		if chamadas.Add(1) <= 2 {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"cnpj":"11444777000161","situacao_cadastral":2}`))
	})
	if _, ok, err := f.PorCnpj(context.Background(), "11444777000161"); err != nil || !ok {
		t.Fatalf("depois de 2 429: %v %v", ok, err)
	}
	if len(*esperas) != 2 || (*esperas)[0] < time.Second || (*esperas)[1] < 2*time.Second {
		t.Fatalf("esperas: %v", *esperas)
	}

	// Sempre 429: depois de 5 esperas, desiste com Retry-After de no máximo 15 s.
	f, _, esperas = fonteDeTeste(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	_, _, err := f.PorCnpj(context.Background(), "11444777000161")
	var fonte *FonteIndisponivel
	if !errors.As(err, &fonte) || fonte.Segundos != 15 || len(*esperas) != 5 {
		t.Fatalf("429 sempre: %v %+v esperas %v", err, fonte, *esperas)
	}
}

func TestMinhaReceitaFalhas(t *testing.T) {
	f, _, _ := fonteDeTeste(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusBadGateway)
	})
	_, err := f.Buscar(context.Background(), FiltroDaBusca{UF: "SC", Cnae: "1091102", Limite: 2})
	var fonte *FonteIndisponivel
	if !errors.As(err, &fonte) || fonte.Segundos != 7 {
		t.Fatalf("502: %v", err)
	}

	f, _, _ = fonteDeTeste(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) })
	if _, err := f.Buscar(context.Background(), FiltroDaBusca{UF: "SC", Cnae: "1091102", Limite: 2}); !errors.As(err, &fonte) {
		t.Fatalf("fora do formato: %v", err)
	}

	// O teto nosso: 30 por minuto, somando todas as empresas.
	f, r, _ := fonteDeTeste(t, func(w http.ResponseWriter, _ *http.Request) { http.NotFound(w, nil) })
	for i := range 30 {
		if _, _, err := f.PorCnpj(context.Background(), cnpjDeExemplo(i)); err != nil {
			t.Fatalf("chamada %d: %v", i, err)
		}
	}
	_, _, err = f.PorCnpj(context.Background(), cnpjDeExemplo(99))
	if !errors.As(err, &fonte) || fonte.Segundos != 2 {
		t.Fatalf("teto: %v %+v", err, fonte)
	}
	r.Avancar(2 * time.Second)
	if _, _, err := f.PorCnpj(context.Background(), cnpjDeExemplo(99)); err != nil {
		t.Fatalf("depois de encher: %v", err)
	}
}

func TestBaseDeExemplo(t *testing.T) {
	b := BaseDeExemplo{}
	ctx := context.Background()
	r, err := b.Buscar(ctx, FiltroDaBusca{UF: "SC", Cnae: "6911701", MunicipioIBGE: 4209102, Limite: 20})
	if err != nil || len(r.Empresas) != 20 || r.ProximoCursor != "1" {
		t.Fatalf("página 1: %d %q %v", len(r.Empresas), r.ProximoCursor, err)
	}
	e := r.Empresas[0]
	if !cnpjValido(e.CNPJ) || e.Municipio != "JOINVILLE" || e.CnaeDescricao == "" {
		t.Fatalf("empresa: %+v", e)
	}
	if de, ok, _ := b.PorCnpj(ctx, e.CNPJ); !ok || de.RazaoSocial != e.RazaoSocial {
		t.Fatalf("por CNPJ: %+v", de)
	}
	if r, _ := b.Buscar(ctx, FiltroDaBusca{UF: "SC", Cnae: "6911701", Cursor: "1", Limite: 20}); r.ProximoCursor != "" {
		t.Fatalf("página 2: %q", r.ProximoCursor)
	}
	if _, ok, _ := b.PorCnpj(ctx, "11444777000161"); ok {
		t.Fatal("CNPJ fora do padrão")
	}
	if hashDoJava("hello") != 99162322 || hashDoJava("") != 0 { // "hello".hashCode() do Java
		t.Fatalf("hash: %d", hashDoJava("hello"))
	}
}
