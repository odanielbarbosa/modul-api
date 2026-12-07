// Package arquivos guarda os arquivos enviados pelos usuários (comprovantes, anexos de contrato) fora do banco, num
// serviço compatível com S3: na VPS, o Garage do compose; na AWS, o S3. O código usa só a API do S3, então trocar
// um pelo outro é mudar o endereço (vazio = AWS).
//
// Cada arquivo fica em <empresa>/<modulo>/<id>, o mesmo caminho da pasta do backend em Java: a chave nasce da
// empresa da requisição (tenant.EmpresaID), nunca de um texto do cliente. O módulo guarda os metadados (nome,
// tamanho, hash) na tabela dele, com o mesmo id.
package arquivos

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// ErrNaoExiste diz que o arquivo pedido não está guardado.
var ErrNaoExiste = errors.New("arquivos: arquivo não existe")

// Arquivos guarda, lê e apaga arquivos por empresa e módulo.
type Arquivos interface {
	// Gravar grava (ou substitui) o conteúdo.
	Gravar(ctx context.Context, empresa tenant.EmpresaID, modulo, id string, conteudo []byte, tipo string) error
	// Abrir abre para leitura (quem chama fecha). Arquivo que não existe → ErrNaoExiste.
	Abrir(ctx context.Context, empresa tenant.EmpresaID, modulo, id string) (io.ReadCloser, error)
	// Apagar apaga um arquivo; não existir não é erro.
	Apagar(ctx context.Context, empresa tenant.EmpresaID, modulo, id string) error
	// ApagarTodos apaga todos os arquivos do módulo na empresa (exclusão da empresa); não existir não é erro.
	ApagarTodos(ctx context.Context, empresa tenant.EmpresaID, modulo string) error
}

// Opcoes do cliente S3.
type Opcoes struct {
	// Endereco do serviço (ex.: http://s3:3900 no compose); vazio = S3 da AWS.
	Endereco string
	Regiao   string
	Bucket   string
	// ChaveDeAcesso e Segredo: as credenciais do serviço local. Vazias = cadeia padrão da AWS (papel da máquina,
	// variáveis AWS_*).
	ChaveDeAcesso string
	Segredo       string
}

// S3 implementa Arquivos sobre a API do S3.
type S3 struct {
	api    *s3.Client
	bucket string
}

// NovoS3 cria o cliente. Com endereço, usa o estilo de caminho (http://host/bucket/chave), que o Garage exige.
func NovoS3(ctx context.Context, o Opcoes) (*S3, error) {
	if o.Bucket == "" {
		return nil, errors.New("arquivos: bucket não informado")
	}
	carregar := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(o.Regiao)}
	if o.ChaveDeAcesso != "" {
		carregar = append(carregar, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(o.ChaveDeAcesso, o.Segredo, "")))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, carregar...)
	if err != nil {
		return nil, fmt.Errorf("configuração do S3: %w", err)
	}
	api := s3.NewFromConfig(cfg, func(opcoes *s3.Options) {
		if o.Endereco != "" {
			opcoes.BaseEndpoint = aws.String(o.Endereco)
			opcoes.UsePathStyle = true
		}
		// Só manda e confere checksum quando a operação exige: serviços compatíveis nem sempre aceitam os novos.
		opcoes.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		opcoes.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
	})
	return &S3{api: api, bucket: o.Bucket}, nil
}

var moduloValido = regexp.MustCompile(`^[a-z0-9]+$`)

// chave monta <empresa>/<modulo>/<id>. A empresa vem do tenant (nunca vazia); módulo e id só com caracteres
// seguros, para nenhum texto escapar da pasta da empresa.
func chave(empresa tenant.EmpresaID, modulo, id string) (string, error) {
	prefixo, err := pasta(empresa, modulo)
	if err != nil {
		return "", err
	}
	if !idValido.MatchString(id) {
		return "", fmt.Errorf("arquivos: id inválido %q", id)
	}
	return prefixo + id, nil
}

var idValido = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)

func pasta(empresa tenant.EmpresaID, modulo string) (string, error) {
	if !empresa.Valida() {
		return "", errors.New("arquivos: sem empresa")
	}
	if !moduloValido.MatchString(modulo) {
		return "", fmt.Errorf("arquivos: módulo inválido %q", modulo)
	}
	return empresa.String() + "/" + modulo + "/", nil
}

// Gravar grava o conteúdo.
func (a *S3) Gravar(ctx context.Context, empresa tenant.EmpresaID, modulo, id string, conteudo []byte, tipo string) error {
	k, err := chave(empresa, modulo, id)
	if err != nil {
		return err
	}
	entrada := &s3.PutObjectInput{
		Bucket: aws.String(a.bucket), Key: aws.String(k), Body: bytes.NewReader(conteudo),
		ContentLength: aws.Int64(int64(len(conteudo))),
	}
	if tipo != "" {
		entrada.ContentType = aws.String(tipo)
	}
	_, err = a.api.PutObject(ctx, entrada)
	return err
}

// Abrir abre o arquivo.
func (a *S3) Abrir(ctx context.Context, empresa tenant.EmpresaID, modulo, id string) (io.ReadCloser, error) {
	k, err := chave(empresa, modulo, id)
	if err != nil {
		return nil, err
	}
	out, err := a.api.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(a.bucket), Key: aws.String(k)})
	if naoExiste(err) {
		return nil, ErrNaoExiste
	}
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

// Apagar apaga o arquivo (o S3 não reclama de chave inexistente).
func (a *S3) Apagar(ctx context.Context, empresa tenant.EmpresaID, modulo, id string) error {
	k, err := chave(empresa, modulo, id)
	if err != nil {
		return err
	}
	_, err = a.api.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(a.bucket), Key: aws.String(k)})
	if naoExiste(err) {
		return nil
	}
	return err
}

// ApagarTodos apaga, em lotes de até mil, tudo o que está debaixo de <empresa>/<modulo>/.
func (a *S3) ApagarTodos(ctx context.Context, empresa tenant.EmpresaID, modulo string) error {
	prefixo, err := pasta(empresa, modulo)
	if err != nil {
		return err
	}
	paginas := s3.NewListObjectsV2Paginator(a.api, &s3.ListObjectsV2Input{
		Bucket: aws.String(a.bucket), Prefix: aws.String(prefixo),
	})
	for paginas.HasMorePages() {
		pagina, err := paginas.NextPage(ctx)
		if err != nil {
			return err
		}
		if len(pagina.Contents) == 0 {
			continue
		}
		objetos := make([]types.ObjectIdentifier, 0, len(pagina.Contents))
		for _, o := range pagina.Contents {
			objetos = append(objetos, types.ObjectIdentifier{Key: o.Key})
		}
		_, err = a.api.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(a.bucket), Delete: &types.Delete{Objects: objetos, Quiet: aws.Bool(true)},
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func naoExiste(err error) bool {
	if err == nil {
		return false
	}
	var semChave *types.NoSuchKey
	if errors.As(err, &semChave) {
		return true
	}
	var api smithy.APIError
	return errors.As(err, &api) && (api.ErrorCode() == "NoSuchKey" || api.ErrorCode() == "NotFound")
}
