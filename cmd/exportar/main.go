// Comando exportar grava todas as tabelas do Modul (as de nome começado por MODUL_TABELA_PREFIXO) em arquivos JSON,
// um por tabela, mais um manifesto com a contagem e as chaves de cada uma. É a cópia lógica do backup da VPS (a
// física é o arquivo SQLite do DynamoDB Local) e o caminho para a AWS: o formato de cada linha é o "DynamoDB JSON" que
// o import do DynamoDB a partir do S3 aceita.
//
//	exportar -saida /pasta
//
// Lê DYNAMODB_ENDPOINT, AWS_REGION e MODUL_TABELA_PREFIXO, como a API. A leitura é um Scan paginado com leitura
// consistente, tabela por tabela: não é uma foto do banco inteiro num instante (gravações durante a exportação podem
// entrar numa tabela e não em outra). A foto consistente é a cópia do SQLite.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
)

// ArquivoDoManifesto é o nome do manifesto na pasta de saída.
const ArquivoDoManifesto = "manifesto.json"

func main() {
	ctx, parar := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := rodar(ctx, os.Args[1:], os.Stdout)
	parar()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "exportar:", err)
		os.Exit(1)
	}
}

func rodar(ctx context.Context, args []string, saida io.Writer) error {
	f := flag.NewFlagSet("exportar", flag.ContinueOnError)
	pasta := f.String("saida", "", "pasta onde gravar os arquivos (criada se não existir)")
	endereco := f.String("endpoint", os.Getenv("DYNAMODB_ENDPOINT"), "endereço do DynamoDB (vazio = AWS)")
	regiao := f.String("regiao", valor("AWS_REGION", "sa-east-1"), "região")
	prefixo := f.String("prefixo", valor("MODUL_TABELA_PREFIXO", "modul-"), "prefixo das tabelas exportadas")
	if err := f.Parse(args); err != nil {
		return err
	}
	if *pasta == "" {
		return errors.New("informe a pasta de saída: -saida /pasta")
	}
	if *prefixo == "" {
		return errors.New("o prefixo não pode ser vazio (exportaria tabelas que não são do Modul)")
	}
	cliente, err := dynamo.Novo(ctx, dynamo.Opcoes{Endereco: *endereco, Regiao: *regiao})
	if err != nil {
		return err
	}
	m, err := Exportar(ctx, cliente.API, *prefixo, *pasta, relogio.Sistema{})
	if err != nil {
		return err
	}
	total := 0
	for _, t := range m.Tabelas {
		_, _ = fmt.Fprintf(saida, "%s: %d itens\n", t.Nome, t.Itens)
		total += t.Itens
	}
	_, _ = fmt.Fprintf(saida, "ok: %d tabelas, %d itens em %s\n", len(m.Tabelas), total, *pasta)
	return nil
}

func valor(nome, padrao string) string {
	if v := strings.TrimSpace(os.Getenv(nome)); v != "" {
		return v
	}
	return padrao
}

// Manifesto descreve uma exportação: o que foi exportado, quando e quantos itens.
type Manifesto struct {
	ExportadoEm time.Time         `json:"exportadoEm"`
	Prefixo     string            `json:"prefixo"`
	Formato     string            `json:"formato"`
	Tabelas     []TabelaExportada `json:"tabelas"`
}

// TabelaExportada é uma tabela no manifesto, com o necessário para recriá-la (chaves, índices e TTL).
type TabelaExportada struct {
	Nome        string            `json:"nome"`
	Arquivo     string            `json:"arquivo"`
	Itens       int               `json:"itens"`
	Atributos   map[string]string `json:"atributos"`
	Chaves      []Chave           `json:"chaves"`
	Indices     []Indice          `json:"indices,omitempty"`
	AtributoTTL string            `json:"atributoTTL,omitempty"`
}

// Chave é um elemento da chave (HASH ou RANGE).
type Chave struct {
	Atributo string `json:"atributo"`
	Tipo     string `json:"tipo"`
}

// Indice é um GSI.
type Indice struct {
	Nome    string  `json:"nome"`
	Chaves  []Chave `json:"chaves"`
	Projeta string  `json:"projeta"`
}

// Exportar grava cada tabela de nome começado por prefixo em <pasta>/<tabela>.jsonl (uma linha {"Item": {...}} por
// item, em DynamoDB JSON) e o manifesto em <pasta>/manifesto.json, por último: manifesto presente = exportação
// completa.
func Exportar(ctx context.Context, api *dynamodb.Client, prefixo, pasta string, r relogio.Relogio) (Manifesto, error) {
	if err := os.MkdirAll(pasta, 0o700); err != nil {
		return Manifesto{}, err
	}
	nomes, err := tabelas(ctx, api, prefixo)
	if err != nil {
		return Manifesto{}, err
	}
	m := Manifesto{ExportadoEm: r.Agora(), Prefixo: prefixo, Formato: "DYNAMODB_JSON", Tabelas: []TabelaExportada{}}
	for _, nome := range nomes {
		t, err := exportarTabela(ctx, api, nome, pasta)
		if err != nil {
			return Manifesto{}, fmt.Errorf("tabela %s: %w", nome, err)
		}
		m.Tabelas = append(m.Tabelas, t)
	}
	conteudo, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return Manifesto{}, err
	}
	return m, gravarAtomico(filepath.Join(pasta, ArquivoDoManifesto), func(w io.Writer) error {
		_, err := w.Write(append(conteudo, '\n'))
		return err
	})
}

func tabelas(ctx context.Context, api *dynamodb.Client, prefixo string) ([]string, error) {
	var nomes []string
	p := dynamodb.NewListTablesPaginator(api, &dynamodb.ListTablesInput{})
	for p.HasMorePages() {
		pagina, err := p.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("listar as tabelas: %w", err)
		}
		for _, n := range pagina.TableNames {
			if strings.HasPrefix(n, prefixo) {
				nomes = append(nomes, n)
			}
		}
	}
	slices.Sort(nomes)
	return nomes, nil
}

func exportarTabela(ctx context.Context, api *dynamodb.Client, nome, pasta string) (TabelaExportada, error) {
	t, err := descrever(ctx, api, nome)
	if err != nil {
		return t, err
	}
	err = gravarAtomico(filepath.Join(pasta, t.Arquivo), func(w io.Writer) error {
		enc := json.NewEncoder(w)
		p := dynamodb.NewScanPaginator(api, &dynamodb.ScanInput{TableName: aws.String(nome), ConsistentRead: aws.Bool(true)})
		for p.HasMorePages() {
			pagina, err := p.NextPage(ctx)
			if err != nil {
				return err
			}
			for _, item := range pagina.Items {
				if err := enc.Encode(map[string]any{"Item": ItemEmJSON(item)}); err != nil {
					return err
				}
				t.Itens++
			}
		}
		return nil
	})
	return t, err
}

func descrever(ctx context.Context, api *dynamodb.Client, nome string) (TabelaExportada, error) {
	t := TabelaExportada{Nome: nome, Arquivo: nome + ".jsonl", Atributos: map[string]string{}}
	d, err := api.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(nome)})
	if err != nil {
		return t, err
	}
	for _, a := range d.Table.AttributeDefinitions {
		t.Atributos[aws.ToString(a.AttributeName)] = string(a.AttributeType)
	}
	t.Chaves = chaves(d.Table.KeySchema)
	for _, g := range d.Table.GlobalSecondaryIndexes {
		i := Indice{Nome: aws.ToString(g.IndexName), Chaves: chaves(g.KeySchema)}
		if g.Projection != nil {
			i.Projeta = string(g.Projection.ProjectionType)
		}
		t.Indices = append(t.Indices, i)
	}
	ttl, err := api.DescribeTimeToLive(ctx, &dynamodb.DescribeTimeToLiveInput{TableName: aws.String(nome)})
	if err != nil {
		return t, err
	}
	if d := ttl.TimeToLiveDescription; d != nil && d.TimeToLiveStatus == types.TimeToLiveStatusEnabled {
		t.AtributoTTL = aws.ToString(d.AttributeName)
	}
	return t, nil
}

func chaves(ks []types.KeySchemaElement) []Chave {
	c := make([]Chave, 0, len(ks))
	for _, k := range ks {
		c = append(c, Chave{Atributo: aws.ToString(k.AttributeName), Tipo: string(k.KeyType)})
	}
	return c
}

// gravarAtomico escreve num arquivo temporário e renomeia no fim: o arquivo final ou está completo ou não existe.
func gravarAtomico(caminho string, escrever func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(caminho), ".exportando-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // depois do Rename não existe mais: o erro é esperado
	w := bufio.NewWriterSize(tmp, 1<<20)
	if err := errors.Join(escrever(w), w.Flush()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), caminho)
}

// ItemEmJSON converte um item no "DynamoDB JSON" (o tipo de cada valor explícito: {"S": "..."}, {"N": "12"}...), o
// formato do export e do import do DynamoDB. Binário sai em base64 (o []byte do encoding/json).
func ItemEmJSON(item map[string]types.AttributeValue) map[string]any {
	m := make(map[string]any, len(item))
	for k, v := range item {
		m[k] = valorEmJSON(v)
	}
	return m
}

func valorEmJSON(v types.AttributeValue) any {
	switch v := v.(type) {
	case *types.AttributeValueMemberS:
		return map[string]string{"S": v.Value}
	case *types.AttributeValueMemberN:
		return map[string]string{"N": v.Value}
	case *types.AttributeValueMemberB:
		return map[string][]byte{"B": v.Value}
	case *types.AttributeValueMemberBOOL:
		return map[string]bool{"BOOL": v.Value}
	case *types.AttributeValueMemberNULL:
		return map[string]bool{"NULL": true}
	case *types.AttributeValueMemberSS:
		return map[string][]string{"SS": v.Value}
	case *types.AttributeValueMemberNS:
		return map[string][]string{"NS": v.Value}
	case *types.AttributeValueMemberBS:
		return map[string][][]byte{"BS": v.Value}
	case *types.AttributeValueMemberL:
		l := make([]any, 0, len(v.Value))
		for _, e := range v.Value {
			l = append(l, valorEmJSON(e))
		}
		return map[string][]any{"L": l}
	case *types.AttributeValueMemberM:
		return map[string]any{"M": ItemEmJSON(v.Value)}
	default:
		// Tipo novo do SDK que este código não conhece: falhar seria perder o backup inteiro; grava o que der.
		return map[string]string{"DESCONHECIDO": fmt.Sprintf("%T", v)}
	}
}
