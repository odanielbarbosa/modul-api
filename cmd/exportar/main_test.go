package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamotest"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

func TestItemEmJSONTodosOsTipos(t *testing.T) {
	item := map[string]types.AttributeValue{
		"s":    &types.AttributeValueMemberS{Value: "olá"},
		"n":    &types.AttributeValueMemberN{Value: "12.50"},
		"b":    &types.AttributeValueMemberB{Value: []byte{1, 2, 3}},
		"bool": &types.AttributeValueMemberBOOL{Value: true},
		"null": &types.AttributeValueMemberNULL{Value: true},
		"ss":   &types.AttributeValueMemberSS{Value: []string{"a", "b"}},
		"ns":   &types.AttributeValueMemberNS{Value: []string{"1", "2"}},
		"bs":   &types.AttributeValueMemberBS{Value: [][]byte{{9}}},
		"l":    &types.AttributeValueMemberL{Value: []types.AttributeValue{&types.AttributeValueMemberS{Value: "x"}}},
		"m":    &types.AttributeValueMemberM{Value: map[string]types.AttributeValue{"k": &types.AttributeValueMemberN{Value: "1"}}},
	}
	got, err := json.Marshal(ItemEmJSON(item))
	if err != nil {
		t.Fatal(err)
	}
	esperado := `{"b":{"B":"AQID"},"bool":{"BOOL":true},"bs":{"BS":["CQ=="]},"l":{"L":[{"S":"x"}]},` +
		`"m":{"M":{"k":{"N":"1"}}},"n":{"N":"12.50"},"ns":{"NS":["1","2"]},"null":{"NULL":true},` +
		`"s":{"S":"olá"},"ss":{"SS":["a","b"]}}`
	if string(got) != esperado {
		t.Errorf("DynamoDB JSON:\n obtido   %s\n esperado %s", got, esperado)
	}
}

func TestExportarTodasAsTabelasDoPrefixo(t *testing.T) {
	c := dynamotest.Cliente(t, dynamo.DefinicaoDeTabela{Nome: "a", Indices: 1}, dynamo.DefinicaoDeTabela{Nome: "b"})
	ctx := context.Background()
	prefixo := c.Tabela("")
	// Mais de 1 MB na tabela a: o Scan devolve em várias páginas, e todas precisam sair.
	grande := strings.Repeat("x", 8000)
	const itensDeA = 300
	gravarEmLotes(t, c.API, c.Tabela("a"), itensDeA, func(i int) map[string]types.AttributeValue {
		return map[string]types.AttributeValue{
			dynamo.PK:  &types.AttributeValueMemberS{Value: fmt.Sprintf("P#%03d", i)},
			dynamo.SK:  &types.AttributeValueMemberS{Value: "S"},
			"carga":    &types.AttributeValueMemberS{Value: grande},
			"valor":    &types.AttributeValueMemberN{Value: fmt.Sprint(i)},
			"expiraEm": &types.AttributeValueMemberN{Value: "4102444800"},
		}
	})

	pasta := t.TempDir()
	quando := time.Date(2026, 12, 7, 3, 30, 0, 0, time.UTC)
	m, err := Exportar(ctx, c.API, prefixo, pasta, relogio.NovoFixo(quando))
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tabelas) != 2 || m.Tabelas[0].Nome != prefixo+"a" || m.Tabelas[1].Nome != prefixo+"b" {
		t.Fatalf("tabelas exportadas: %+v", m.Tabelas)
	}
	a, b := m.Tabelas[0], m.Tabelas[1]
	if a.Itens != itensDeA || b.Itens != 0 {
		t.Errorf("itens: a=%d b=%d, esperado %d e 0", a.Itens, b.Itens, itensDeA)
	}
	if a.AtributoTTL != "expiraEm" || len(a.Indices) != 1 || a.Indices[0].Nome != "GSI1" || a.Indices[0].Projeta != "ALL" {
		t.Errorf("descrição da tabela a: %+v", a)
	}
	if len(a.Chaves) != 2 || a.Chaves[0] != (Chave{Atributo: dynamo.PK, Tipo: "HASH"}) || a.Atributos[dynamo.SK] != "S" {
		t.Errorf("chaves da tabela a: %+v %+v", a.Chaves, a.Atributos)
	}

	// Cada linha do arquivo é {"Item": {...}} e todos os itens estão lá, uma vez só.
	vistos := map[string]bool{}
	f, err := os.Open(filepath.Join(pasta, a.Arquivo))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 64*1024), 1<<20)
	for s.Scan() {
		var linha struct {
			Item map[string]map[string]any
		}
		if err := json.Unmarshal(s.Bytes(), &linha); err != nil {
			t.Fatalf("linha inválida: %v", err)
		}
		if linha.Item["carga"]["S"] != grande || linha.Item["valor"]["N"] == nil {
			t.Fatalf("item incompleto: chaves %v", linha.Item[dynamo.PK])
		}
		vistos[linha.Item[dynamo.PK]["S"].(string)] = true
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	if len(vistos) != itensDeA {
		t.Errorf("itens distintos no arquivo: %d, esperado %d", len(vistos), itensDeA)
	}

	// O manifesto gravado é o devolvido, e nenhum temporário ficou para trás.
	var gravado Manifesto
	conteudo, err := os.ReadFile(filepath.Join(pasta, ArquivoDoManifesto))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(conteudo, &gravado); err != nil {
		t.Fatal(err)
	}
	if !gravado.ExportadoEm.Equal(quando) || gravado.Formato != "DYNAMODB_JSON" || len(gravado.Tabelas) != 2 {
		t.Errorf("manifesto: %+v", gravado)
	}
	arquivos, _ := filepath.Glob(filepath.Join(pasta, "*"))
	if len(arquivos) != 3 {
		t.Errorf("arquivos na pasta: %v (esperado as duas tabelas e o manifesto)", arquivos)
	}
}

func TestRodarExigePastaEPrefixo(t *testing.T) {
	var saida strings.Builder
	if err := rodar(context.Background(), nil, &saida); err == nil || !strings.Contains(err.Error(), "-saida") {
		t.Errorf("sem -saida: %v", err)
	}
	if err := rodar(context.Background(), []string{"-saida", t.TempDir(), "-prefixo", ""}, &saida); err == nil {
		t.Error("prefixo vazio deveria ser recusado")
	}
}

func gravarEmLotes(t *testing.T, api *dynamodb.Client, tabela string, n int, item func(int) map[string]types.AttributeValue) {
	t.Helper()
	for inicio := 0; inicio < n; inicio += 25 {
		var pedidos []types.WriteRequest
		for i := inicio; i < min(inicio+25, n); i++ {
			pedidos = append(pedidos, types.WriteRequest{PutRequest: &types.PutRequest{Item: item(i)}})
		}
		lote := map[string][]types.WriteRequest{tabela: pedidos}
		for len(lote) > 0 {
			out, err := api.BatchWriteItem(context.Background(), &dynamodb.BatchWriteItemInput{RequestItems: lote})
			if err != nil {
				t.Fatal(err)
			}
			lote = out.UnprocessedItems
		}
	}
}
