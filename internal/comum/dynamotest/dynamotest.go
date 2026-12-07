// Package dynamotest sobe o DynamoDB Local para os testes (um container por pacote de teste, via testcontainers)
// e entrega um cliente com tabelas exclusivas do teste (prefixo aleatório), sem mock do banco.
//
// DYNAMODB_TESTE_ENDPOINT aponta para um DynamoDB Local já rodando (mais rápido no dia a dia). Sem Docker, os testes
// que precisam do banco são pulados, salvo com MODUL_TESTE_EXIGE_DOCKER=1 (o CI liga), que os faz falhar.
package dynamotest

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
)

// Imagem do DynamoDB Local usada nos testes (a mesma da VPS).
const Imagem = "amazon/dynamodb-local:2.6.1"

var (
	uma         sync.Once
	endereco    string
	erroAoSubir error
)

func subir() {
	if e := os.Getenv("DYNAMODB_TESTE_ENDPOINT"); e != "" {
		endereco = e
		return
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancelar()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        Imagem,
			Cmd:          []string{"-jar", "DynamoDBLocal.jar", "-inMemory", "-sharedDb"},
			ExposedPorts: []string{"8000/tcp"},
			WaitingFor:   wait.ForListeningPort("8000/tcp").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		erroAoSubir = err
		return
	}
	e, err := c.PortEndpoint(ctx, "8000/tcp", "http")
	if err != nil {
		erroAoSubir = err
		return
	}
	endereco = e
}

// Cliente devolve um cliente do DynamoDB Local com as tabelas criadas, só deste teste.
func Cliente(t testing.TB, tabelas ...dynamo.DefinicaoDeTabela) *dynamo.Cliente {
	t.Helper()
	uma.Do(subir)
	if erroAoSubir != nil {
		if os.Getenv("MODUL_TESTE_EXIGE_DOCKER") == "1" {
			t.Fatalf("DynamoDB Local não subiu: %v", erroAoSubir)
		}
		t.Skipf("sem Docker para o DynamoDB Local: %v", erroAoSubir)
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelar()
	prefixo := "t" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12] + "-"
	c, err := dynamo.Novo(ctx, dynamo.Opcoes{Endereco: endereco, Regiao: "sa-east-1", PrefixoDasTabelas: prefixo})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.GarantirTabelas(ctx, tabelas...); err != nil {
		t.Fatal(err)
	}
	return c
}
