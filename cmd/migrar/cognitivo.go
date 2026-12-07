package main

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/odanielbarbosa/modul-api/internal/cognitivo"
)

type dadosDaLia struct {
	usos      []cognitivo.UsoMigrado
	franquias []cognitivo.FranquiaMigrada
	pacotes   []cognitivo.PacoteMigrado
}

// Lia (cognitivo): o uso por dia (pedidos e tokens), a franquia gasta em cada mês e os pacotes extras.
func (p *plano) lerCognitivo(ctx context.Context, org *origem) error {
	const t = moduloCognitivo
	dados := map[string]*dadosDaLia{}
	da := func(e string) *dadosDaLia {
		if dados[e] == nil {
			dados[e] = &dadosDaLia{}
		}
		return dados[e]
	}
	p.esperar(t, "USO", "cognitivo.uso", "", 0)
	p.esperar(t, "FRANQUIA", "cognitivo.franquia_mes", "", 0)
	p.esperar(t, "PACOTE", "cognitivo.pacote", "", 0)
	semDivisao := 0
	err := org.porEmpresa(ctx, `
		SELECT empresa_id::text, dia, pedidos, tokens, tokens_entrada, tokens_saida FROM cognitivo.uso
		 WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid) ORDER BY dia`, func(r pgx.Rows) error {
		var e string
		var u cognitivo.UsoMigrado
		var pedidos int32
		var tokens int64
		if err := r.Scan(&e, &u.Dia, &pedidos, &tokens, &u.TokensEntrada, &u.TokensSaida); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		u.Pedidos = int64(pedidos)
		// Antes de o Java separar entrada e saída, só havia o total: a diferença conta como entrada.
		if falta := tokens - u.TokensEntrada - u.TokensSaida; falta > 0 {
			u.TokensEntrada += falta
			semDivisao++
		}
		da(e).usos = append(da(e).usos, u)
		p.esperar(t, "USO", "", e, 1)
		return nil
	})
	if err != nil {
		return err
	}
	if semDivisao > 0 {
		p.aviso("cognitivo: %d dia(s) de uso só com o total de tokens (antes da divisão entrada/saída): o total foi contado como entrada", semDivisao)
	}
	err = org.porEmpresa(ctx, `SELECT empresa_id::text, mes, usados FROM cognitivo.franquia_mes
		WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var f cognitivo.FranquiaMigrada
		var usados int32
		if err := r.Scan(&e, &f.Mes, &usados); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		f.Usados = int(usados)
		da(e).franquias = append(da(e).franquias, f)
		p.esperar(t, "FRANQUIA", "", e, 1)
		return nil
	})
	if err != nil {
		return err
	}
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, quantidade, restante, to_char(valido_ate, 'YYYY-MM-DD'), (valor * 100)::bigint,
		       cortesia, observacao, coalesce(lancado_por, ''), criado_em
		  FROM cognitivo.pacote WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var x cognitivo.PacoteMigrado
		var quantidade, restante int32
		var criado time.Time
		if err := r.Scan(&e, &x.ID, &quantidade, &restante, &x.ValidoAte, &x.Valor, &x.Cortesia, &x.Observacao,
			&x.LancadoPor, &criado); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		x.Quantidade, x.Restante, x.CriadoEm = int(quantidade), int(restante), ms(criado)
		da(e).pacotes = append(da(e).pacotes, x)
		p.esperar(t, "PACOTE", "", e, 1)
		return nil
	})
	if err != nil {
		return err
	}
	empresas := make([]string, 0, len(dados))
	for e := range dados {
		empresas = append(empresas, e)
	}
	sort.Strings(empresas)
	for _, e := range empresas {
		d := dados[e]
		itens, err := cognitivo.ItensDaMigracao(tenantDe(e), d.usos, d.franquias, d.pacotes)
		if err != nil {
			return err
		}
		p.adicionar(t, e, itens...)
	}
	return nil
}
