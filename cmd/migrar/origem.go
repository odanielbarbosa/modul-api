package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// origem é o Postgres do Java, lido numa transação só: REPEATABLE READ e READ ONLY, um retrato consistente de todas
// as tabelas (o que o Java gravar durante a cópia não entra pela metade). O RLS das tabelas com empresa exige o modo
// plataforma (app.plataforma = 'on', o mesmo que o Flyway usa), senão a leitura não vê nenhuma linha.
type origem struct {
	conn *pgx.Conn
	tx   pgx.Tx
	// filtro é o $1 das consultas por empresa: nil = todas.
	filtro any
}

func abrirOrigem(ctx context.Context, url, empresa string) (*origem, error) {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL inválida: %w", err)
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	// Mesmo que o usuário tenha permissão de escrita, nada aqui grava.
	cfg.RuntimeParams["default_transaction_read_only"] = "on"
	cfg.RuntimeParams["application_name"] = "modul-migrar"
	// O modul_app do Java tem statement_timeout de 15 s e idle_in_transaction de 30 s: a leitura do retrato inteiro
	// pode passar disso numa base grande.
	cfg.RuntimeParams["statement_timeout"] = "0"
	cfg.RuntimeParams["idle_in_transaction_session_timeout"] = "0"
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("conexão com o Postgres: %w", err)
	}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		_ = conn.Close(ctx)
		return nil, err
	}
	if _, err := tx.Exec(ctx, "SELECT set_config('app.plataforma', 'on', true)"); err != nil {
		_ = conn.Close(ctx)
		return nil, err
	}
	o := &origem{conn: conn, tx: tx}
	if empresa != "" {
		o.filtro = empresa
	}
	return o, nil
}

func (o *origem) fechar(ctx context.Context) {
	_ = o.tx.Rollback(ctx)
	_ = o.conn.Close(ctx)
}

// porEmpresa lê as linhas de uma consulta com o filtro da empresa no $1 (use "($1::uuid IS NULL OR empresa_id =
// $1::uuid)").
func (o *origem) porEmpresa(ctx context.Context, sql string, ler func(pgx.Rows) error) error {
	return o.linhas(ctx, sql, []any{o.filtro}, ler)
}

func (o *origem) linhas(ctx context.Context, sql string, args []any, ler func(pgx.Rows) error) error {
	rows, err := o.tx.Query(ctx, sql, args...)
	if err != nil {
		return fmt.Errorf("%w (consulta: %s)", err, resumoDaConsulta(sql))
	}
	defer rows.Close()
	for rows.Next() {
		if err := ler(rows); err != nil {
			return fmt.Errorf("%w (consulta: %s)", err, resumoDaConsulta(sql))
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%w (consulta: %s)", err, resumoDaConsulta(sql))
	}
	return nil
}

// contarPorEmpresa roda uma consulta "empresa, quantidade" (com o filtro no $1).
func (o *origem) contarPorEmpresa(ctx context.Context, sql string) (map[string]int64, error) {
	contas := map[string]int64{}
	err := o.porEmpresa(ctx, sql, func(r pgx.Rows) error {
		var e string
		var n int64
		if err := r.Scan(&e, &n); err != nil {
			return err
		}
		contas[e] += n
		return nil
	})
	return contas, err
}

func resumoDaConsulta(sql string) string {
	if len(sql) > 80 {
		return sql[:80] + "..."
	}
	return sql
}

// ---------------------------------------------------------------------------------------------------------------
// Conversões das colunas

func ms(t time.Time) int64 { return t.UnixMilli() }

func msNulo(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixMilli()
}

func textoNulo(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func inteiroNulo(n *int64) int64 {
	if n == nil {
		return 0
	}
	return *n
}
