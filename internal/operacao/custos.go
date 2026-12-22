package operacao

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Custos das campanhas: o que o operador copia da Meta (gasto, impressões, cliques), um por dia e link. Lançar de novo
// o mesmo dia e link troca o valor. O gasto em dólar é convertido na hora pela cotação da configuração (a mesma do
// gasto da LIA) e fica guardado nos dois.

const (
	moedaReal  = "BRL"
	moedaDolar = "USD"
)

var idDoCusto = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}_[0-9a-f-]{36}$`)

func pkDosCustos() string { return dynamo.Global("CAMPANHA", "CUSTOS") }

type pedidoDeCusto struct {
	Data       string  `json:"data" validate:"naovazio" msg:"naovazio:data é obrigatória"`
	Fonte      string  `json:"fonte" validate:"naovazio,max=100" msg:"naovazio:fonte é obrigatória|max:fonte: no máximo 100 caracteres"`
	Midia      string  `json:"midia" validate:"max=100" msg:"max:midia: no máximo 100 caracteres"`
	Campanha   string  `json:"campanha" validate:"naovazio,max=100" msg:"naovazio:campanha é obrigatória|max:campanha: no máximo 100 caracteres"`
	Anuncio    string  `json:"anuncio" validate:"max=100" msg:"max:anuncio: no máximo 100 caracteres"`
	Moeda      string  `json:"moeda" validate:"oneof=BRL USD" msg:"oneof:moeda deve ser BRL ou USD"`
	Gasto      float64 `json:"gasto" validate:"gt=0,lte=10000000" msg:"gt:gasto deve ser maior que zero|lte:gasto alto demais"`
	Impressoes *int64  `json:"impressoes" validate:"omitempty,gte=0" msg:"gte:impressões não pode ser negativo"`
	Cliques    *int64  `json:"cliques" validate:"omitempty,gte=0" msg:"gte:cliques não pode ser negativo"`
}

type custoDaCampanha struct {
	ID       string  `json:"id"`
	Data     string  `json:"data"`
	Fonte    string  `json:"fonte"`
	Midia    string  `json:"midia"`
	Campanha string  `json:"campanha"`
	Anuncio  string  `json:"anuncio"`
	Moeda    string  `json:"moeda"`
	Gasto    decimal `json:"gasto"`
	// GastoEmReais: o próprio gasto, ou ele convertido pela cotação do dia em que foi lançado.
	GastoEmReais decimal `json:"gastoEmReais"`
	Impressoes   *int64  `json:"impressoes"`
	Cliques      *int64  `json:"cliques"`
}

func reais(centavos int64) decimal {
	return decimal(fmt.Sprintf("%d.%02d", centavos/100, centavos%100))
}

func (m *Modulo) emReais(centavos int64, moeda string) (int64, error) {
	if moeda == moedaReal {
		return centavos, nil
	}
	cotacao, ok := new(big.Rat).SetString(m.assistente.Precos().CotacaoDolar)
	if !ok || cotacao.Sign() <= 0 {
		return 0, dadosInvalidos("Sem cotação do dólar configurada: lance o gasto em reais.")
	}
	valor, _ := new(big.Rat).Mul(big.NewRat(centavos, 1), cotacao).Float64()
	return int64(math.Round(valor)), nil
}

func (m *Modulo) lancarCusto(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeCusto
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	dia, err := time.Parse(formatoDeDia, p.Data)
	if err != nil {
		return dadosInvalidos("data inválida: use aaaa-mm-dd")
	}
	if p.Data = dia.Format(formatoDeDia); p.Data > diaEmSaoPaulo(m.relogio.Agora()) {
		return dadosInvalidos("A data do gasto não pode ser no futuro.")
	}
	for _, campo := range []*string{&p.Fonte, &p.Midia, &p.Campanha, &p.Anuncio} {
		*campo = strings.ToLower(strings.TrimSpace(*campo))
	}
	centavos := int64(math.Round(p.Gasto * 100))
	if centavos < 1 {
		return dadosInvalidos("gasto deve ser de pelo menos 0,01")
	}
	convertido, err := m.emReais(centavos, p.Moeda)
	if err != nil {
		return err
	}
	link := strings.Join([]string{p.Fonte, p.Midia, p.Campanha, p.Anuncio}, "\x00")
	id := p.Data + "_" + uuid.NewSHA1(uuid.NameSpaceURL, []byte(link)).String()
	item := chave(pkDosCustos(), id)
	for nome, valor := range map[string]string{"fonte": p.Fonte, "midia": p.Midia, "campanha": p.Campanha,
		"anuncio": p.Anuncio, "moeda": p.Moeda} {
		item[nome] = s(valor)
	}
	item["centavos"], item["centavosEmReais"] = n(centavos), n(convertido)
	if p.Impressoes != nil {
		item["impressoes"] = n(*p.Impressoes)
	}
	if p.Cliques != nil {
		item["cliques"] = n(*p.Cliques)
	}
	if _, err := m.c.Gravar(r.Context(), &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item}); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, custoDoItem(item))
}

func (m *Modulo) excluirCusto(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if !idDoCusto.MatchString(id) {
		return naoEncontrado("CUSTO_NAO_ENCONTRADO", "Gasto não encontrado.")
	}
	_, err := m.c.Excluir(r.Context(), &dynamodb.DeleteItemInput{TableName: aws.String(m.tabela),
		Key: chave(pkDosCustos(), id), ConditionExpression: aws.String("attribute_exists(PK)")})
	if dynamo.CondicaoFalhou(err) {
		return naoEncontrado("CUSTO_NAO_ENCONTRADO", "Gasto não encontrado.")
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func custoDoItem(item map[string]types.AttributeValue) custoDaCampanha {
	id := texto(item, dynamo.SK)
	data, _, _ := strings.Cut(id, "_")
	opcional := func(nome string) *int64 {
		if _, ok := item[nome]; !ok {
			return nil
		}
		v := numero(item, nome)
		return &v
	}
	return custoDaCampanha{ID: id, Data: data, Fonte: texto(item, "fonte"), Midia: texto(item, "midia"),
		Campanha: texto(item, "campanha"), Anuncio: texto(item, "anuncio"), Moeda: texto(item, "moeda"),
		Gasto: reais(numero(item, "centavos")), GastoEmReais: reais(numero(item, "centavosEmReais")),
		Impressoes: opcional("impressoes"), Cliques: opcional("cliques")}
}

func (m *Modulo) custosDoPeriodo(ctx context.Context, de, ate string) ([]custoDaCampanha, error) {
	itens, err := m.particao(ctx, pkDosCustos(), max(de, "0"), ate+"_~")
	if err != nil {
		return nil, err
	}
	lista := make([]custoDaCampanha, 0, len(itens))
	for _, item := range itens {
		lista = append(lista, custoDoItem(item))
	}
	return lista, nil
}
