package comercial

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// BaseDeEmpresas é a base pública de empresas (dados abertos do CNPJ da Receita Federal): o Minha Receita ou a base
// de exemplo. Falha temporária da fonte (fora do ar, lenta, limite de chamadas) → *FonteIndisponivel.
type BaseDeEmpresas interface {
	// Buscar devolve uma página da busca por ramo e local, SÓ com as empresas que o filtro aceita (ativas e, se pedido,
	// na faixa de idade); por isso a página pode vir com mais ou menos que o limite.
	Buscar(ctx context.Context, f FiltroDaBusca) (ResultadoDaBusca, error)
	// PorCnpj devolve a empresa pelo CNPJ (14 dígitos); falso se a base não a conhece.
	PorCnpj(ctx context.Context, cnpj string) (Empresa, bool, error)
}

// FiltroDaBusca é o BaseDeEmpresas.Filtro do Java.
type FiltroDaBusca struct {
	UF            string
	MunicipioIBGE int // zero = o estado inteiro
	Cnae          string
	Cursor        string // vazio = primeira página
	Limite        int
	AbertaDesde   Data // zero = sem limite
	AbertaAte     Data // zero = sem limite
}

func (f FiltroDaBusca) filtraAbertura() bool { return !f.AbertaDesde.Zero() || !f.AbertaAte.Zero() }

// aceita: ativa na Receita e, com o filtro de idade, aberta dentro da faixa (sem data de abertura fica de fora).
func (f FiltroDaBusca) aceita(e Empresa) bool {
	if !e.Ativa {
		return false
	}
	if !f.filtraAbertura() {
		return true
	}
	abertura := dataGravada(e.DataAbertura)
	return !abertura.Zero() && (f.AbertaDesde.Zero() || !abertura.Antes(f.AbertaDesde)) &&
		(f.AbertaAte.Zero() || !abertura.Depois(f.AbertaAte))
}

// ResultadoDaBusca é uma página da busca; ProximoCursor vazio = não há mais páginas.
type ResultadoDaBusca struct {
	Empresas      []Empresa
	ProximoCursor string
}

// FonteIndisponivel diz que a base falhou de um jeito temporário → 503 COMERCIAL.FONTE_INDISPONIVEL com Retry-After, nunca 500.
type FonteIndisponivel struct {
	Motivo   string
	Segundos int
}

func (f *FonteIndisponivel) Error() string { return f.Motivo }

func (f *FonteIndisponivel) problema() *erros.Erro {
	segundos := max(1, f.Segundos)
	e := erros.Novo(erros.Indisponivel, prefixoDosCodigos+"FONTE_INDISPONIVEL",
		"A base pública de empresas está ocupada ou fora do ar agora. Tente de novo em "+strconv.Itoa(segundos)+" segundos.")
	e.Titulo = "Base de empresas indisponível"
	e.TentarDeNovoEm = segundos
	return e
}

// ---------------------------------------------------------------------------------------------------------------
// Catálogo dos filtros (CNAEs e municípios do IBGE, arquivos do módulo, como no Java)

//go:embed dados/cnaes.json
var cnaesJSON []byte

//go:embed dados/municipios.json
var municipiosJSON []byte

// Cnae é uma subclasse do CNAE 2.3: código de 7 dígitos.
type Cnae struct {
	Codigo    string `json:"codigo"`
	Descricao string `json:"descricao"`
}

// Municipio do IBGE.
type Municipio struct {
	IBGE int    `json:"ibge"`
	Nome string `json:"nome"`
	UF   string `json:"uf"`
}

type catalogoDaBusca struct {
	cnaes          []Cnae
	cnaePorCodigo  map[string]Cnae
	municipiosDaUF map[string][]Municipio
	municipioIBGE  map[int]Municipio
}

var catalogo = sync.OnceValue(func() *catalogoDaBusca {
	c := &catalogoDaBusca{cnaePorCodigo: map[string]Cnae{}, municipiosDaUF: map[string][]Municipio{},
		municipioIBGE: map[int]Municipio{}}
	var municipios []Municipio
	if err := json.Unmarshal(cnaesJSON, &c.cnaes); err != nil {
		panic("catálogo de CNAEs da busca: " + err.Error())
	}
	if err := json.Unmarshal(municipiosJSON, &municipios); err != nil {
		panic("catálogo de municípios da busca: " + err.Error())
	}
	for _, x := range c.cnaes {
		c.cnaePorCodigo[x.Codigo] = x
	}
	for _, x := range municipios {
		c.municipiosDaUF[x.UF] = append(c.municipiosDaUF[x.UF], x)
		c.municipioIBGE[x.IBGE] = x
	}
	// Por nome, na ordem do português (o Collator pt-BR do Java).
	ordem := collate.New(language.BrazilianPortuguese)
	for _, lista := range c.municipiosDaUF {
		sort.SliceStable(lista, func(i, j int) bool { return ordem.CompareString(lista[i].Nome, lista[j].Nome) < 0 })
	}
	return c
})

// cacheDoCatalogo: os catálogos do IBGE mudam raramente, o navegador pode guardar por um dia.
const cacheDoCatalogo = "max-age=86400, private"

func (m *Modulo) cnaes(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Cache-Control", cacheDoCatalogo)
	return web.JSON(w, http.StatusOK, catalogo().cnaes)
}

// municipios do estado, por nome; estado desconhecido ou ausente = lista vazia.
func (m *Modulo) municipios(w http.ResponseWriter, r *http.Request) error {
	lista := catalogo().municipiosDaUF[strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("uf")))]
	if lista == nil {
		lista = []Municipio{}
	}
	w.Header().Set("Cache-Control", cacheDoCatalogo)
	return web.JSON(w, http.StatusOK, lista)
}

// ---------------------------------------------------------------------------------------------------------------
// Tempo de mercado

// faixaDeTempo é o TempoDeMercado do Java: anos no mínimo e no máximo (negativo = sem máximo).
type faixaDeTempo struct{ minimo, maximo int }

var temposDeMercado = map[string]faixaDeTempo{
	"ATE_1_ANO": {0, 1}, "DE_1_A_3_ANOS": {1, 3}, "DE_3_A_10_ANOS": {3, 10}, "MAIS_DE_10_ANOS": {10, -1},
}

// desde é a abertura mais antiga que entra na faixa (zero = sem limite); ate, a mais recente (zero = até hoje).
func (f faixaDeTempo) desde(hoje Data) Data {
	if f.maximo < 0 {
		return Data{}
	}
	return hoje.MenosAnos(f.maximo)
}

func (f faixaDeTempo) ate(hoje Data) Data {
	if f.minimo == 0 {
		return Data{}
	}
	return hoje.MenosAnos(f.minimo).MaisDias(-1)
}

// ---------------------------------------------------------------------------------------------------------------
// A busca

const tamanhoMaximoDoCursor = 512

type respostaDaBusca struct {
	Empresas      []empresaEncontrada `json:"empresas"`
	ProximoCursor *string             `json:"proximoCursor"`
}

type empresaEncontrada struct {
	Empresa respostaDaEmpresa `json:"empresa"`
	LeadID  *string           `json:"leadId"`
}

// buscarEmpresas é o BuscarEmpresasUseCase do Java: confere os filtros contra o catálogo (a fonte não aguenta busca
// aberta) e a cota diária da empresa, busca na base e marca as que já são leads. Fonte fora do ar → 503
// COMERCIAL.FONTE_INDISPONIVEL; cota do dia acabou → 422 COMERCIAL.COTA_ESGOTADA.
func (m *Modulo) buscarEmpresas(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	municipio := q.inteiro("municipio")
	if q.err != nil {
		return q.err
	}
	hoje := m.hoje()
	f, err := m.filtroDaBusca(q, municipio, hoje)
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	usadas, err := m.buscasNoDia(ctx, e, hoje)
	if err != nil {
		return err
	}
	// Continuar a mesma busca (cursor) não gasta a cota; quem segura o ritmo é o teto por minuto da fonte.
	if f.Cursor == "" && usadas >= int64(m.cfg.BuscasPorDia) {
		return regra("COTA_ESGOTADA", "A empresa já fez as "+strconv.Itoa(m.cfg.BuscasPorDia)+
			" buscas de hoje na base pública. Amanhã a cota renova.")
	}
	resultado, err := m.base.Buscar(ctx, f)
	if err != nil {
		return daFonte(err)
	}
	if f.Cursor == "" {
		if err := m.registrarBusca(ctx, e, hoje); err != nil {
			return err
		}
	}
	jaLeads, err := m.leadsPorCnpj(ctx, e)
	if err != nil {
		return err
	}
	resposta := respostaDaBusca{Empresas: make([]empresaEncontrada, 0, len(resultado.Empresas)),
		ProximoCursor: nulo(resultado.ProximoCursor)}
	for _, x := range resultado.Empresas {
		resposta.Empresas = append(resposta.Empresas, empresaEncontrada{Empresa: deEmpresa(x, hoje), LeadID: nulo(jaLeads[x.CNPJ])})
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func (m *Modulo) filtroDaBusca(q *consulta, municipio *int, hoje Data) (FiltroDaBusca, error) {
	cat := catalogo()
	uf := strings.ToUpper(strings.TrimSpace(q.texto("uf")))
	if uf == "" {
		return FiltroDaBusca{}, dadosInvalidos("Escolha o estado.")
	}
	if len(cat.municipiosDaUF[uf]) == 0 {
		return FiltroDaBusca{}, dadosInvalidos("Estado desconhecido: " + uf + ".")
	}
	cnae := somenteDigitos(q.texto("cnae"))
	if cnae == "" {
		return FiltroDaBusca{}, dadosInvalidos("Escolha o ramo de atividade (CNAE).")
	}
	if _, ok := cat.cnaePorCodigo[cnae]; !ok {
		return FiltroDaBusca{}, dadosInvalidos("CNAE desconhecido: " + q.texto("cnae") + ".")
	}
	f := FiltroDaBusca{UF: uf, Cnae: cnae, Limite: m.cfg.EmpresasPorPagina}
	if municipio != nil {
		if mun, ok := cat.municipioIBGE[*municipio]; !ok || mun.UF != uf {
			return FiltroDaBusca{}, dadosInvalidos("O município " + strconv.Itoa(*municipio) + " não é de " + uf + ".")
		}
		f.MunicipioIBGE = *municipio
	}
	f.Cursor = strings.TrimSpace(q.texto("cursor"))
	if tamanho(f.Cursor) > tamanhoMaximoDoCursor {
		return FiltroDaBusca{}, dadosInvalidos("Cursor inválido.")
	}
	if tempo := strings.TrimSpace(q.texto("tempoDeMercado")); tempo != "" {
		faixa, ok := temposDeMercado[strings.ToUpper(tempo)]
		if !ok {
			return FiltroDaBusca{}, dadosInvalidos(
				"Tempo de mercado inválido: use ATE_1_ANO, DE_1_A_3_ANOS, DE_3_A_10_ANOS ou MAIS_DE_10_ANOS.")
		}
		f.AbertaDesde, f.AbertaAte = faixa.desde(hoje), faixa.ate(hoje)
	}
	// As datas de abertura (as duas valem) mandam no tempo de mercado.
	for _, d := range []struct {
		nome    string
		destino *Data
	}{{"abertaDe", &f.AbertaDesde}, {"abertaAte", &f.AbertaAte}} {
		texto := strings.TrimSpace(q.texto(d.nome))
		if texto == "" {
			continue
		}
		data, ok := lerData(texto)
		if !ok {
			return FiltroDaBusca{}, dadosInvalidos("Data de abertura inválida: use AAAA-MM-DD.")
		}
		*d.destino = data
	}
	if !f.AbertaDesde.Zero() && !f.AbertaAte.Zero() && f.AbertaAte.Antes(f.AbertaDesde) {
		return FiltroDaBusca{}, dadosInvalidos("A data final de abertura é anterior à inicial.")
	}
	return f, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Uso da busca (a cota diária): SK = USO#<dia>, com TTL de 90 dias

func skUso(dia Data) string { return "USO#" + dia.String() }

func (m *Modulo) buscasNoDia(ctx context.Context, e tenant.EmpresaID, dia Data) (int64, error) {
	var uso struct {
		Buscas int64 `dynamodbav:"buscas"`
	}
	if _, err := m.obter(ctx, e, skUso(dia), &uso); err != nil {
		return 0, err
	}
	return uso.Buscas, nil
}

func (m *Modulo) registrarBusca(ctx context.Context, e tenant.EmpresaID, dia Data) error {
	expira := dia.MaisDias(diasDeUso + 1).t.Unix()
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName:        aws.String(m.tabela),
		Key:              m.chave(e, skUso(dia)),
		UpdateExpression: aws.String("ADD buscas :um SET " + dynamo.ExpiraEm + " = :expira"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":um": n(1), ":expira": n(expira),
		},
	})
	return err
}

// esperar dorme (os testes trocam para não dormir), parando se o contexto acabar.
type esperar func(ctx context.Context, d time.Duration) error

func dormir(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
