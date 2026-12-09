// Comando renomear migra os dados gravados para os nomes internos do produto (docs/NOMES.md): módulos FINANCEIRO,
// COMERCIAL e LIA no lugar de GESTAO_FINANCEIRA, LEADS e COGNITIVO, e conta, centro de custo e fornecedor ou cliente no
// lugar de lançamento, obra e contraparte no Financeiro. Roda uma vez, com a API parada, antes de subir a versão nova:
//
//	renomear --seco    só conta o que mudaria, por tabela e tipo de mudança
//	renomear           grava e mostra o mesmo resumo
//
// Lê DYNAMODB_ENDPOINT, AWS_REGION e MODUL_TABELA_PREFIXO, como a API.
//
// Idempotente: o item que já está no formato novo fica como está, e rodar de novo não muda nada. Chave nova = o item
// novo gravado e o antigo apagado na MESMA transação (uma queda no meio não perde item). Se o item novo já existe ao
// lado do antigo, nada é sobrescrito: vira um conflito no resumo, e o comando termina com erro depois de fazer o resto.
// As tabelas leads e cognitivo são COPIADAS para comercial e lia (criadas como a API cria) e ficam como estavam, para
// conferência; saem à mão depois.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
)

func main() {
	ctx, parar := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := rodar(ctx, os.Args[1:], os.Stdout)
	parar()
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "renomear:", err)
		os.Exit(1)
	}
}

func rodar(ctx context.Context, args []string, saida io.Writer) error {
	f := flag.NewFlagSet("renomear", flag.ContinueOnError)
	f.SetOutput(saida)
	seco := f.Bool("seco", false, "só conta o que mudaria (nada é gravado)")
	endereco := f.String("endpoint", os.Getenv("DYNAMODB_ENDPOINT"), "endereço do DynamoDB (vazio = AWS)")
	regiao := f.String("regiao", valor("AWS_REGION", "sa-east-1"), "região")
	prefixo := f.String("prefixo", valor("MODUL_TABELA_PREFIXO", "modul-"), "prefixo das tabelas")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() > 0 {
		return fmt.Errorf("argumento inesperado: %s (use --seco ou nada)", f.Arg(0))
	}
	if *prefixo == "" {
		return errors.New("o prefixo não pode ser vazio")
	}
	cliente, err := dynamo.Novo(ctx, dynamo.Opcoes{Endereco: *endereco, Regiao: *regiao, PrefixoDasTabelas: *prefixo})
	if err != nil {
		return err
	}
	r, err := Renomear(ctx, cliente, *seco)
	if err != nil {
		_, _ = fmt.Fprintln(saida, "PAROU COM ERRO: o resumo abaixo é só do que foi feito até ali.")
	}
	r.Imprimir(saida, *seco)
	if err != nil {
		return err
	}
	if len(r.Conflitos) > 0 {
		return fmt.Errorf("%d conflito(s): os itens acima ficaram como estavam", len(r.Conflitos))
	}
	return nil
}

func valor(nome, padrao string) string {
	if v := strings.TrimSpace(os.Getenv(nome)); v != "" {
		return v
	}
	return padrao
}
