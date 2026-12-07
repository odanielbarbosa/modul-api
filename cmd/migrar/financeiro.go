package main

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/odanielbarbosa/modul-api/internal/financeiro"
)

// dadosDoFinanceiro junta, por empresa, o que vai para financeiro.ItensDaMigracao.
type dadosDoFinanceiro struct {
	financeiro.DadosDaMigracao
	categoriaPorNome map[string]financeiro.Categoria
	obras            map[string]string // id → nome
	contrapartes     map[string]string
	orcamentos       map[string]*financeiro.Orcamento
}

// Gestão Financeira: categorias, contrapartes, obras e orçamentos, lançamentos (com os parcelamentos, as contas de
// contrato e os resumos recalculados), regras recorrentes, comprovantes (metadados aqui, arquivos para o S3) e a
// escolha do aviso por e-mail.
func (p *plano) lerFinanceiro(ctx context.Context, org *origem) error {
	const t = moduloFinanceiro
	dados := map[string]*dadosDoFinanceiro{}
	da := func(e string) *dadosDoFinanceiro {
		if dados[e] == nil {
			dados[e] = &dadosDoFinanceiro{categoriaPorNome: map[string]financeiro.Categoria{},
				obras: map[string]string{}, contrapartes: map[string]string{}, orcamentos: map[string]*financeiro.Orcamento{}}
		}
		return dados[e]
	}
	for _, e := range p.empresas {
		da(e)
	}
	conta := func(classe, descricao string) func(e string) {
		p.esperar(t, classe, descricao, "", 0)
		return func(e string) { p.esperar(t, classe, "", e, 1) }
	}

	contarCategoria := conta("CATEGORIA", "gestaofinanceira.categoria (+ as criadas pela cópia)")
	contarNomeDaCategoria := conta("CATNOME", "gestaofinanceira.categoria (nome único)")
	err := org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, nome, tipo, ativa, criado_em, versao FROM gestaofinanceira.categoria
		 WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var c financeiro.Categoria
		var tipo *string
		var criado time.Time
		if err := r.Scan(&e, &c.ID, &c.Nome, &tipo, &c.Ativa, &criado, &c.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		c.Tipo, c.CriadoEm = textoNulo(tipo), ms(criado)
		d := da(e)
		d.Categorias = append(d.Categorias, c)
		d.categoriaPorNome[financeiro.ChaveDoNome(c.Nome)] = c
		contarCategoria(e)
		contarNomeDaCategoria(e)
		return nil
	})
	if err != nil {
		return err
	}
	// categoria acha a categoria do texto gravado no Java; se o texto não está no cadastro (não deveria: a migração
	// do Java criou o cadastro a partir dos lançamentos), cria uma com id estável e avisa.
	categoria := func(e, nome, tipo string, criadoEm int64) financeiro.Categoria {
		d := da(e)
		chave := financeiro.ChaveDoNome(nome)
		if c, ok := d.categoriaPorNome[chave]; ok {
			return c
		}
		c := financeiro.Categoria{ID: idDerivado("categoria", e, chave), Nome: strings.Join(strings.Fields(nome), " "),
			Tipo: tipo, Ativa: true, CriadoEm: criadoEm}
		d.Categorias = append(d.Categorias, c)
		d.categoriaPorNome[chave] = c
		contarCategoria(e)
		contarNomeDaCategoria(e)
		p.aviso("financeiro: empresa %s: categoria %q só existia no texto dos lançamentos; cadastrada com id %s", e, c.Nome, c.ID)
		return c
	}

	contarContraparte := conta("CONTRAPARTE", "gestaofinanceira.contraparte")
	contarNomeDaContraparte := conta("CONTRAPARTENOME", "gestaofinanceira.contraparte (nome único)")
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, nome, tipo, documento, telefone, email, observacoes, ativa, criado_em, versao
		  FROM gestaofinanceira.contraparte WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var c financeiro.Contraparte
		var documento, telefone, email, observacoes *string
		var criado time.Time
		if err := r.Scan(&e, &c.ID, &c.Nome, &c.Tipo, &documento, &telefone, &email, &observacoes, &c.Ativa, &criado,
			&c.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		c.Documento, c.Telefone, c.Email = textoNulo(documento), textoNulo(telefone), textoNulo(email)
		c.Observacoes, c.CriadoEm = textoNulo(observacoes), ms(criado)
		d := da(e)
		d.Contrapartes = append(d.Contrapartes, c)
		d.contrapartes[c.ID] = c.Nome
		contarContraparte(e)
		contarNomeDaContraparte(e)
		return nil
	})
	if err != nil {
		return err
	}

	contarObra := conta("OBRA", "gestaofinanceira.obra")
	contarNomeDaObra := conta("OBRANOME", "gestaofinanceira.obra (nome único)")
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, nome, cliente, endereco, to_char(data_inicio, 'YYYY-MM-DD'),
		       to_char(data_fim, 'YYYY-MM-DD'), situacao, (valor_contratado * 100)::bigint, tipo, criado_em, versao
		  FROM gestaofinanceira.obra WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var o financeiro.Obra
		var cliente, endereco, inicio, fim *string
		var valor *int64
		var criado time.Time
		if err := r.Scan(&e, &o.ID, &o.Nome, &cliente, &endereco, &inicio, &fim, &o.Situacao, &valor, &o.Tipo, &criado,
			&o.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		o.Cliente, o.Endereco, o.DataInicio, o.DataFim = textoNulo(cliente), textoNulo(endereco), textoNulo(inicio), textoNulo(fim)
		o.CriadoEm = ms(criado)
		if valor != nil {
			v := financeiro.Dinheiro(*valor)
			o.ValorContratado = &v
		}
		d := da(e)
		d.Obras = append(d.Obras, o)
		d.obras[o.ID] = o.Nome
		contarObra(e)
		contarNomeDaObra(e)
		return nil
	})
	if err != nil {
		return err
	}

	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, obra_id::text, categoria, (valor * 100)::bigint, atualizado_em, criado_em
		  FROM gestaofinanceira.orcamento_item WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)
		 ORDER BY lower(categoria), id`, func(r pgx.Rows) error {
		var e, obra, nome string
		var valor int64
		var atualizado, criado time.Time
		if err := r.Scan(&e, &obra, &nome, &valor, &atualizado, &criado); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		d := da(e)
		o := d.orcamentos[obra]
		if o == nil {
			o = &financeiro.Orcamento{ObraID: obra}
			d.orcamentos[obra] = o
		}
		c := categoria(e, nome, financeiro.Despesa, ms(criado))
		o.Itens = append(o.Itens, financeiro.ItemDoOrcamento{CategoriaID: c.ID, Categoria: nome, Valor: financeiro.Dinheiro(valor)})
		o.AtualizadoEm = max(o.AtualizadoEm, ms(atualizado))
		return nil
	})
	if err != nil {
		return err
	}
	if err := p.esperarSQL(ctx, org, t, "ORCAMENTO", "gestaofinanceira.orcamento_item (um por obra)",
		`SELECT empresa_id::text, count(DISTINCT obra_id) FROM gestaofinanceira.orcamento_item
		  WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid) GROUP BY 1`); err != nil {
		return err
	}

	contarRecorrente := conta("RECORRENTE", "gestaofinanceira.lancamento_recorrente")
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, tipo, (valor * 100)::bigint, descricao, categoria, periodicidade,
		       to_char(data_base, 'YYYY-MM-DD'), to_char(vigencia_inicio, 'YYYY-MM-DD'), to_char(vigencia_fim, 'YYYY-MM-DD'),
		       ativo, coalesce(obra_id::text, ''), coalesce(contraparte_id::text, ''), criado_em, versao
		  FROM gestaofinanceira.lancamento_recorrente WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var x financeiro.Recorrente
		var valor int64
		var fim *string
		var criado time.Time
		if err := r.Scan(&e, &x.ID, &x.Tipo, &valor, &x.Descricao, &x.Categoria, &x.Periodicidade, &x.DataBase,
			&x.VigenciaInicio, &fim, &x.Ativo, &x.ObraID, &x.ContraparteID, &criado, &x.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		x.Valor, x.VigenciaFim, x.CriadoEm = financeiro.Dinheiro(valor), textoNulo(fim), ms(criado)
		d := da(e)
		x.CategoriaID = categoria(e, x.Categoria, x.Tipo, x.CriadoEm).ID
		x.ObraNome, x.ContraparteNome = d.nomeDaObra(p, e, x.ObraID), d.nomeDaContraparte(p, e, x.ContraparteID)
		d.Recorrentes = append(d.Recorrentes, x)
		contarRecorrente(e)
		return nil
	})
	if err != nil {
		return err
	}

	contarLancamento := conta("LANC", "gestaofinanceira.lancamento")
	contarPonteiro := conta("LANCID", "gestaofinanceira.lancamento (apontador do id)")
	semNumero := map[string][]int{} // índices em d.Lancamentos
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, numero, tipo, (valor * 100)::bigint, descricao, categoria, situacao,
		       to_char(data_vencimento, 'YYYY-MM-DD'), to_char(data_pagamento, 'YYYY-MM-DD'), criado_em,
		       coalesce(recorrente_id::text, ''), coalesce(obra_id::text, ''), coalesce(contraparte_id::text, ''),
		       coalesce(parcelamento_id::text, ''), parcela, parcelas, coalesce(contrato_id::text, ''), versao
		  FROM gestaofinanceira.lancamento WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)
		 ORDER BY empresa_id, criado_em, id`, func(r pgx.Rows) error {
		var e string
		var l financeiro.Lancamento
		var numero *int64
		var valor int64
		var pagamento *string
		var criado time.Time
		var parcela, parcelas *int32
		if err := r.Scan(&e, &l.ID, &numero, &l.Tipo, &valor, &l.Descricao, &l.Categoria, &l.Situacao, &l.DataVencimento,
			&pagamento, &criado, &l.RecorrenteID, &l.ObraID, &l.ContraparteID, &l.ParcelamentoID, &parcela, &parcelas,
			&l.ContratoID, &l.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		l.Numero, l.Valor, l.DataPagamento, l.CriadoEm = inteiroNulo(numero), financeiro.Dinheiro(valor), textoNulo(pagamento), ms(criado)
		if parcela != nil && parcelas != nil {
			l.Parcela, l.Parcelas = int(*parcela), int(*parcelas)
		}
		d := da(e)
		l.CategoriaID = categoria(e, l.Categoria, l.Tipo, l.CriadoEm).ID
		l.ObraNome, l.ContraparteNome = d.nomeDaObra(p, e, l.ObraID), d.nomeDaContraparte(p, e, l.ContraparteID)
		d.Lancamentos = append(d.Lancamentos, l)
		if numero == nil {
			semNumero[e] = append(semNumero[e], len(d.Lancamentos)-1)
		}
		contarLancamento(e)
		contarPonteiro(e)
		return nil
	})
	if err != nil {
		return err
	}
	for _, consulta := range []struct{ classe, descricao, sql string }{
		{"PARCELAMENTO", "gestaofinanceira.lancamento (um por parcelamento)", `SELECT empresa_id::text, count(DISTINCT parcelamento_id)
			FROM gestaofinanceira.lancamento WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid) GROUP BY 1`},
		{"CONTRATOLANC", "gestaofinanceira.lancamento (um por contrato com contas)", `SELECT empresa_id::text, count(DISTINCT contrato_id)
			FROM gestaofinanceira.lancamento WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid) GROUP BY 1`},
		{"RESUMO", "gestaofinanceira.lancamento não cancelado (por obra, obra e categoria de despesa, contraparte)",
			`SELECT empresa_id::text, count(DISTINCT obra_id) FILTER (WHERE obra_id IS NOT NULL)
			      + count(DISTINCT (obra_id, lower(regexp_replace(btrim(categoria), '\s+', ' ', 'g'))))
			          FILTER (WHERE obra_id IS NOT NULL AND tipo = 'DESPESA')
			      + count(DISTINCT contraparte_id) FILTER (WHERE contraparte_id IS NOT NULL)
			   FROM gestaofinanceira.lancamento
			  WHERE situacao <> 'CANCELADO' AND ($1::uuid IS NULL OR empresa_id = $1::uuid) GROUP BY 1`},
	} {
		if err := p.esperarSQL(ctx, org, t, consulta.classe, consulta.descricao, consulta.sql); err != nil {
			return err
		}
	}

	contarAnexo := conta("ANEXO", "gestaofinanceira.anexo")
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, lancamento_id::text, nome_arquivo, tipo_conteudo, tamanho, sha256, criado_em
		  FROM gestaofinanceira.anexo WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var a financeiro.Anexo
		var criado time.Time
		if err := r.Scan(&e, &a.ID, &a.LancamentoID, &a.NomeArquivo, &a.TipoConteudo, &a.Tamanho, &a.Sha256, &criado); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		a.CriadoEm = ms(criado)
		d := da(e)
		d.Anexos = append(d.Anexos, a)
		contarAnexo(e)
		p.arquivos = append(p.arquivos, arquivoPlanejado{modulo: t, empresa: e, pasta: financeiro.PastaDosArquivos,
			id: a.ID, sha256: a.Sha256, tipo: a.TipoConteudo, tamanho: a.Tamanho})
		return nil
	})
	if err != nil {
		return err
	}

	contarAviso := conta("AVISO", "gestaofinanceira.aviso_de_vencimento")
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, usuario_id::text, receber_por_email, dias_de_antecedencia,
		       to_char(ultimo_envio, 'YYYY-MM-DD'), criado_em, versao
		  FROM gestaofinanceira.aviso_de_vencimento WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var a financeiro.Aviso
		var dias int32
		var ultimo *string
		var criado time.Time
		if err := r.Scan(&e, &a.UsuarioID, &a.ReceberPorEmail, &dias, &ultimo, &criado, &a.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		a.DiasDeAntecedencia, a.UltimoEnvio, a.CriadoEm = int(dias), textoNulo(ultimo), ms(criado)
		d := da(e)
		d.Avisos = append(d.Avisos, a)
		contarAviso(e)
		return nil
	})
	if err != nil {
		return err
	}

	sequencias, err := p.sequencias(ctx, org, "gestaofinanceira.lancamento")
	if err != nil {
		return err
	}
	p.esperar(t, "SEQ", "shared.sequencia gestaofinanceira.lancamento / maior número", "", 0)
	empresas := make([]string, 0, len(dados))
	for e := range dados {
		empresas = append(empresas, e)
	}
	sort.Strings(empresas)
	for _, e := range empresas {
		d := dados[e]
		d.UltimoNumero = sequencias[e]
		for _, l := range d.Lancamentos {
			d.UltimoNumero = max(d.UltimoNumero, l.Numero)
		}
		if n := len(semNumero[e]); n > 0 {
			for _, i := range semNumero[e] {
				d.UltimoNumero++
				d.Lancamentos[i].Numero = d.UltimoNumero
			}
			p.aviso("financeiro: empresa %s: %d lançamento(s) sem número receberam os números seguintes ao último", e, n)
		}
		if d.UltimoNumero > 0 {
			p.esperar(t, "SEQ", "", e, 1)
		}
		ids := make([]string, 0, len(d.orcamentos))
		for obra := range d.orcamentos {
			ids = append(ids, obra)
		}
		sort.Strings(ids)
		for _, obra := range ids {
			d.Orcamentos = append(d.Orcamentos, *d.orcamentos[obra])
		}
		itens, err := financeiro.ItensDaMigracao(tenantDe(e), d.DadosDaMigracao)
		if err != nil {
			return err
		}
		p.adicionar(t, e, itens...)
	}
	return p.lerSomasDoFinanceiro(ctx, org)
}

func (d *dadosDoFinanceiro) nomeDaObra(p *plano, e, id string) string {
	if id == "" {
		return ""
	}
	nome, ok := d.obras[id]
	if !ok {
		p.aviso("financeiro: empresa %s: centro de custo %s usado mas não cadastrado (fica sem nome)", e, id)
	}
	return nome
}

func (d *dadosDoFinanceiro) nomeDaContraparte(p *plano, e, id string) string {
	if id == "" {
		return ""
	}
	nome, ok := d.contrapartes[id]
	if !ok {
		p.aviso("financeiro: empresa %s: fornecedor/cliente %s usado mas não cadastrado (fica sem nome)", e, id)
	}
	return nome
}

// esperarSQL registra uma contagem do Postgres ("empresa, quantidade") para uma classe.
func (p *plano) esperarSQL(ctx context.Context, org *origem, tabela, classe, descricao, sql string) error {
	contas, err := org.contarPorEmpresa(ctx, sql)
	if err != nil {
		return err
	}
	p.esperarPorEmpresa(tabela, classe, descricao, contas)
	return nil
}

// sequencias lê o último número usado de uma sequência do Java (shared.sequencia), por empresa.
func (p *plano) sequencias(ctx context.Context, org *origem, nome string) (map[string]int64, error) {
	valores := map[string]int64{}
	err := org.linhas(ctx, `SELECT empresa_id::text, valor FROM shared.sequencia
		WHERE nome = $2 AND ($1::uuid IS NULL OR empresa_id = $1::uuid)`, []any{org.filtro, nome}, func(r pgx.Rows) error {
		var e string
		var v int64
		if err := r.Scan(&e, &v); err != nil {
			return err
		}
		valores[e] = v
		return nil
	})
	return valores, err
}
