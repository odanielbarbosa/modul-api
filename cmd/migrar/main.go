// Comando migrar copia os dados do backend Java (Postgres) para o Go (DynamoDB e S3 local), módulo a módulo, na
// virada (fase 6). Lê o Postgres numa transação só de leitura (um retrato consistente), monta os itens com as funções
// dos próprios módulos (internal/<modulo>/migracao.go), grava com Put (rodar de novo não duplica nada), copia os
// comprovantes e anexos do disco do Java para o S3 e, no fim, confere as contagens e os totais e imprime um
// relatório. Qualquer divergência faz o comando sair com código 1 (erro: 2).
//
// O que é efêmero não é copiado: sessões e refresh tokens (todos entram de novo depois da virada), links de
// redefinição de senha e de confirmação de e-mail, filas (e-mails, eventos) e a idempotência. Ver
// docs/VIRADA-DADOS.md.
//
// Variáveis: DATABASE_URL (Postgres, usuário só de leitura), DYNAMODB_ENDPOINT, AWS_REGION, MODUL_TABELA_PREFIXO,
// MODUL_S3_ENDPOINT, MODUL_S3_BUCKET, MODUL_S3_CHAVE, MODUL_S3_SEGREDO, MODUL_S3_REGIAO e MODUL_ARQUIVOS_DIR (a
// pasta dos arquivos do Java, <empresa>/<modulo>/<id>), as mesmas da API e do Java.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/google/uuid"
)

// Módulos, na ordem da cópia.
const (
	moduloPlataforma = "plataforma"
	moduloLicencas   = "licencas"
	moduloFinanceiro = "financeiro"
	moduloContratos  = "contratos"
	moduloCognitivo  = "cognitivo"
	moduloLeads      = "leads"
)

var todosOsModulos = []string{moduloPlataforma, moduloLicencas, moduloFinanceiro, moduloContratos, moduloCognitivo, moduloLeads}

// Saídas do comando.
const (
	saidaOK          = 0
	saidaDivergencia = 1
	saidaErro        = 2
)

// Opcoes da cópia.
type Opcoes struct {
	// URLDoPostgres: o banco do Java (só leitura).
	URLDoPostgres string
	// Modulos a copiar (vazio = todos).
	Modulos []string
	// Empresa: só esta empresa (vazio = todas, mais os dados da plataforma sem empresa: operadores, planos).
	Empresa string
	// Seco: lê, monta, valida e conta, sem gravar nada.
	Seco bool
	// PastaDosArquivos do Java (MODUL_ARQUIVOS_DIR).
	PastaDosArquivos string

	EnderecoDoDynamo  string
	Regiao            string
	PrefixoDasTabelas string
	EnderecoDoS3      string
	RegiaoDoS3        string
	BucketDoS3        string
	ChaveDoS3         string
	SegredoDoS3       string
}

func main() {
	os.Exit(executar(os.Args[1:], os.Stdout, os.Stderr))
}

func executar(args []string, saida, erros io.Writer) int {
	slog.SetDefault(slog.New(slog.NewTextHandler(erros, nil)))
	o, err := lerOpcoes(args, erros)
	if err != nil {
		_, _ = fmt.Fprintln(erros, "migrar:", err)
		return saidaErro
	}
	ctx, parar := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer parar()
	var d Destino
	if !o.Seco {
		if d, err = NovoDestino(ctx, o); err != nil {
			_, _ = fmt.Fprintln(erros, "migrar:", err)
			return saidaErro
		}
	}
	r, err := Migrar(ctx, o, d)
	if r != nil {
		r.Imprimir(saida)
	}
	if err != nil {
		_, _ = fmt.Fprintln(erros, "migrar:", err)
		return saidaErro
	}
	if !r.OK() {
		return saidaDivergencia
	}
	return saidaOK
}

func lerOpcoes(args []string, erros io.Writer) (Opcoes, error) {
	f := flag.NewFlagSet("migrar", flag.ContinueOnError)
	f.SetOutput(erros)
	modulos := f.String("modulo", "", "módulos a copiar, separados por vírgula ("+strings.Join(todosOsModulos, ",")+"); vazio = todos")
	empresa := f.String("empresa", "", "copia só esta empresa (UUID)")
	seco := f.Bool("seco", false, "lê, valida e conta sem gravar nada")
	pasta := f.String("arquivos", os.Getenv("MODUL_ARQUIVOS_DIR"), "pasta dos arquivos do Java (MODUL_ARQUIVOS_DIR)")
	if err := f.Parse(args); err != nil {
		return Opcoes{}, err
	}
	if f.NArg() > 0 {
		return Opcoes{}, fmt.Errorf("argumento inesperado: %s", f.Arg(0))
	}
	o := Opcoes{
		URLDoPostgres: os.Getenv("DATABASE_URL"), Empresa: strings.TrimSpace(*empresa), Seco: *seco,
		PastaDosArquivos: *pasta,
		EnderecoDoDynamo: os.Getenv("DYNAMODB_ENDPOINT"), Regiao: texto("AWS_REGION", "sa-east-1"),
		PrefixoDasTabelas: texto("MODUL_TABELA_PREFIXO", "modul-"),
		EnderecoDoS3:      os.Getenv("MODUL_S3_ENDPOINT"), BucketDoS3: texto("MODUL_S3_BUCKET", "modul"),
		ChaveDoS3: os.Getenv("MODUL_S3_CHAVE"), SegredoDoS3: os.Getenv("MODUL_S3_SEGREDO"),
	}
	o.RegiaoDoS3 = texto("MODUL_S3_REGIAO", o.Regiao)
	for _, m := range strings.Split(*modulos, ",") {
		if m = strings.TrimSpace(m); m != "" {
			o.Modulos = append(o.Modulos, m)
		}
	}
	return o, o.conferir()
}

func (o *Opcoes) conferir() error {
	if o.URLDoPostgres == "" {
		return errors.New("defina DATABASE_URL (o Postgres do Java, usuário só de leitura)")
	}
	for _, m := range o.Modulos {
		if !slices.Contains(todosOsModulos, m) {
			return fmt.Errorf("módulo desconhecido %q (use %s)", m, strings.Join(todosOsModulos, ", "))
		}
	}
	if len(o.Modulos) == 0 {
		o.Modulos = todosOsModulos
	}
	if o.Empresa != "" {
		id, err := uuid.Parse(o.Empresa)
		if err != nil {
			return fmt.Errorf("--empresa inválida: %q", o.Empresa)
		}
		o.Empresa = id.String()
	}
	return nil
}

func (o Opcoes) copia(modulo string) bool { return slices.Contains(o.Modulos, modulo) }

func texto(nome, padrao string) string {
	if v := strings.TrimSpace(os.Getenv(nome)); v != "" {
		return v
	}
	return padrao
}
