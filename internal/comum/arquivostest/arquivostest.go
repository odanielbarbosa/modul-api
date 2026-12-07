// Package arquivostest sobe o serviço S3 dos testes (o Garage, o mesmo do compose) via testcontainers, um container
// por pacote de teste, e entrega um cliente de arquivos.
//
// S3_TESTE_ENDPOINT aponta para um Garage já rodando (com as credenciais e o bucket abaixo). Sem Docker, os testes
// são pulados, salvo com MODUL_TESTE_EXIGE_DOCKER=1, que os faz falhar.
package arquivostest

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
)

// Imagem do Garage usada nos testes (a mesma do compose).
const Imagem = "dxflrs/garage:v2.6.0"

// Credenciais e bucket do Garage dos testes (só valem dentro do container).
const (
	Chave   = "GK0123456789abcdef01234567"
	Segredo = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	Bucket  = "modul"
	Regiao  = "sa-east-1"
)

// Configuracao é o garage.toml de um nó só (o segredo do RPC vem do ambiente).
const Configuracao = `metadata_dir = "/var/lib/garage/meta"
data_dir = "/var/lib/garage/data"
db_engine = "sqlite"
replication_factor = 1
rpc_bind_addr = "[::]:3901"

[s3_api]
s3_region = "sa-east-1"
api_bind_addr = "[::]:3900"
`

var (
	uma         sync.Once
	endereco    string
	erroAoSubir error
)

func subir() {
	if e := os.Getenv("S3_TESTE_ENDPOINT"); e != "" {
		endereco = e
		return
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancelar()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image: Imagem,
			Cmd:   []string{"/garage", "server", "--single-node", "--default-bucket"},
			Env: map[string]string{
				"GARAGE_RPC_SECRET":         strings.Repeat("ab", 32),
				"GARAGE_DEFAULT_ACCESS_KEY": Chave,
				"GARAGE_DEFAULT_SECRET_KEY": Segredo,
				"GARAGE_DEFAULT_BUCKET":     Bucket,
			},
			Files: []testcontainers.ContainerFile{{
				Reader: strings.NewReader(Configuracao), ContainerFilePath: "/etc/garage.toml", FileMode: 0o644,
			}},
			ExposedPorts: []string{"3900/tcp"},
			WaitingFor: wait.ForAll(
				wait.ForListeningPort("3900/tcp"),
				wait.ForLog("S3 API server listening"),
			).WithDeadline(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		erroAoSubir = err
		return
	}
	e, err := c.PortEndpoint(ctx, "3900/tcp", "http")
	if err != nil {
		erroAoSubir = err
		return
	}
	endereco = e
}

// Cliente devolve um cliente de arquivos ligado ao Garage dos testes.
func Cliente(t testing.TB) *arquivos.S3 {
	t.Helper()
	uma.Do(subir)
	if erroAoSubir != nil {
		if os.Getenv("MODUL_TESTE_EXIGE_DOCKER") == "1" {
			t.Fatalf("Garage não subiu: %v", erroAoSubir)
		}
		t.Skipf("sem Docker para o Garage: %v", erroAoSubir)
	}
	a, err := arquivos.NovoS3(context.Background(), arquivos.Opcoes{
		Endereco: endereco, Regiao: Regiao, Bucket: Bucket, ChaveDeAcesso: Chave, Segredo: Segredo,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}
