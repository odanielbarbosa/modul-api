package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// O Postgres dos testes tem o schema criado pelas migrações Flyway do origin/main do modul-backend, extraídas com
// git show para testdata/flyway (para atualizar: ver docs/VIRADA-DADOS.md). Cada .sql roda pelo psql de dentro do
// container, na ordem de versão do Flyway, como o Java faria (os CREATE INDEX CONCURRENTLY não aceitam transação).

const imagemDoPostgres = "postgres:16-alpine" // a mesma do compose do Java

// bancoDoJava sobe o Postgres, aplica as migrações e devolve a URL do superusuário (para popular) e a de um
// usuário só de leitura, sem BYPASSRLS (como o de produção: a cópia precisa ligar o modo plataforma).
func bancoDoJava(t *testing.T) (dono, leitura string) {
	t.Helper()
	ctx, cancelar := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancelar()
	migracoes := migracoesEmOrdem(t)
	var arquivos []testcontainers.ContainerFile
	for _, m := range migracoes {
		arquivos = append(arquivos, testcontainers.ContainerFile{
			HostFilePath: filepath.Join("testdata", "flyway", m), ContainerFilePath: "/flyway/" + m, FileMode: 0o644,
		})
	}
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        imagemDoPostgres,
			Env:          map[string]string{"POSTGRES_PASSWORD": "segredo", "POSTGRES_DB": "modul"},
			ExposedPorts: []string{"5432/tcp"},
			Files:        arquivos,
			WaitingFor: wait.ForAll(
				wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
				wait.ForListeningPort("5432/tcp"),
			).WithDeadline(2 * time.Minute),
		},
		Started: true,
	})
	if err != nil {
		if os.Getenv("MODUL_TESTE_EXIGE_DOCKER") == "1" {
			t.Fatalf("Postgres não subiu: %v", err)
		}
		t.Skipf("sem Docker para o Postgres: %v", err)
	}
	t.Cleanup(func() { _ = c.Terminate(context.Background()) })
	for _, m := range migracoes {
		codigo, saida, err := c.Exec(ctx, []string{"psql", "-q", "-v", "ON_ERROR_STOP=1", "-U", "postgres", "-d", "modul",
			"-f", "/flyway/" + m})
		if err != nil || codigo != 0 {
			texto, _ := io.ReadAll(saida)
			t.Fatalf("migração %s: código %d, %v\n%s", m, codigo, err, texto)
		}
	}
	host, err := c.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	porta, err := c.MappedPort(ctx, "5432/tcp")
	if err != nil {
		t.Fatal(err)
	}
	base := "@" + host + ":" + porta.Port() + "/modul?sslmode=disable"
	dono = "postgres://postgres:segredo" + base
	executarSQL(t, dono, `
		CREATE ROLE leitura LOGIN PASSWORD 'leitura' NOSUPERUSER NOBYPASSRLS;
		DO $$ DECLARE s text; BEGIN
		  FOR s IN SELECT nspname FROM pg_namespace WHERE nspname NOT LIKE 'pg_%' AND nspname <> 'information_schema' LOOP
		    EXECUTE format('GRANT USAGE ON SCHEMA %I TO leitura', s);
		    EXECUTE format('GRANT SELECT ON ALL TABLES IN SCHEMA %I TO leitura', s);
		  END LOOP;
		END $$;`)
	return dono, "postgres://leitura:leitura" + base
}

// migracoesEmOrdem lista testdata/flyway na ordem de versão do Flyway (V1 < V2 < ... < V14 < V2026_11_21_2100).
func migracoesEmOrdem(t *testing.T) []string {
	t.Helper()
	entradas, err := os.ReadDir(filepath.Join("testdata", "flyway"))
	if err != nil {
		t.Fatal(err)
	}
	var nomes []string
	for _, e := range entradas {
		if strings.HasSuffix(e.Name(), ".sql") {
			nomes = append(nomes, e.Name())
		}
	}
	versao := func(nome string) []int {
		v, _, _ := strings.Cut(strings.TrimPrefix(nome, "V"), "__")
		var partes []int
		for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == '_' || r == '.' }) {
			n, err := strconv.Atoi(p)
			if err != nil {
				t.Fatalf("versão inválida em %s", nome)
			}
			partes = append(partes, n)
		}
		return partes
	}
	sort.Slice(nomes, func(i, j int) bool {
		a, b := versao(nomes[i]), versao(nomes[j])
		for k := 0; k < len(a) && k < len(b); k++ {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return len(a) < len(b)
	})
	if len(nomes) == 0 {
		t.Fatal("nenhuma migração em testdata/flyway")
	}
	return nomes
}

func executarSQL(t *testing.T, url, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, sql, args...); err != nil {
		t.Fatalf("%v\n%s", err, sql)
	}
}
