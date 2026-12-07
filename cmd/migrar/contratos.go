package main

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/odanielbarbosa/modul-api/internal/contratos"
)

// Gestão de Contratos: contratos (com o GSI da rotina), o histórico de alterações e os anexos (metadados aqui, PDFs
// para o S3). O inicio_do_aviso do Java não é copiado: é calculado do fim e dos dias de aviso.
func (p *plano) lerContratos(ctx context.Context, org *origem) error {
	const t = moduloContratos
	dados := map[string]*contratos.DadosDaMigracao{}
	da := func(e string) *contratos.DadosDaMigracao {
		if dados[e] == nil {
			dados[e] = &contratos.DadosDaMigracao{}
		}
		return dados[e]
	}
	for _, classe := range []struct{ c, d string }{
		{"CONTRATO", "contratos.contrato"}, {"ALTERACAO", "contratos.alteracao"}, {"ANEXO", "contratos.anexo"},
		{"ANEXOS", "contratos.anexo (quantidade por contrato)"}, {"SEQ", "shared.sequencia contratos.contrato / maior número"},
	} {
		p.esperar(t, classe.c, classe.d, "", 0)
	}

	err := org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, numero, tipo, titulo, parte_nome, parte_documento, parte_email,
		       (valor * 100)::bigint, periodicidade, to_char(data_inicio, 'YYYY-MM-DD'), to_char(data_fim, 'YYYY-MM-DD'),
		       renovacao_automatica, meses_de_renovacao, indice_de_reajuste, dias_de_aviso, email_de_aviso, observacoes,
		       to_char(encerrado_em, 'YYYY-MM-DD'), motivo_do_encerramento, to_char(aviso_enviado_para_fim, 'YYYY-MM-DD'),
		       to_char(ultimo_reajuste_em, 'YYYY-MM-DD'), to_char(aviso_reajuste_enviado_para, 'YYYY-MM-DD'),
		       coalesce(obra_id::text, ''), criado_em, versao
		  FROM contratos.contrato WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var c contratos.Contrato
		var documento, email, periodicidade, fim, emailDeAviso, observacoes, encerrado, motivo, avisoFim, reajuste, avisoReajuste *string
		var valor *int64
		var meses *int32
		var dias int32
		var criado time.Time
		if err := r.Scan(&e, &c.ID, &c.Numero, &c.Tipo, &c.Titulo, &c.ParteNome, &documento, &email, &valor, &periodicidade,
			&c.DataInicio, &fim, &c.RenovacaoAutomatica, &meses, &c.IndiceDeReajuste, &dias, &emailDeAviso, &observacoes,
			&encerrado, &motivo, &avisoFim, &reajuste, &avisoReajuste, &c.ObraID, &criado, &c.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		c.ParteDocumento, c.ParteEmail, c.Periodicidade, c.DataFim = textoNulo(documento), textoNulo(email), textoNulo(periodicidade), textoNulo(fim)
		c.EmailDeAviso, c.Observacoes, c.EncerradoEm = textoNulo(emailDeAviso), textoNulo(observacoes), textoNulo(encerrado)
		c.MotivoEncerramento, c.AvisoEnviadoParaFim = textoNulo(motivo), textoNulo(avisoFim)
		c.UltimoReajusteEm, c.AvisoDeReajusteEnviadoPara = textoNulo(reajuste), textoNulo(avisoReajuste)
		c.DiasDeAviso, c.CriadoEm = int(dias), ms(criado)
		if meses != nil {
			c.MesesDeRenovacao = int(*meses)
		}
		if valor != nil {
			v := contratos.Dinheiro(*valor)
			c.Valor = &v
		}
		d := da(e)
		d.Contratos = append(d.Contratos, c)
		p.esperar(t, "CONTRATO", "", e, 1)
		return nil
	})
	if err != nil {
		return err
	}

	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, contrato_id::text, tipo, to_char(data, 'YYYY-MM-DD'), descricao,
		       (valor_anterior * 100)::bigint, (valor_novo * 100)::bigint, to_char(fim_anterior, 'YYYY-MM-DD'),
		       to_char(fim_novo, 'YYYY-MM-DD'), (percentual * 10000)::bigint, usuario_id::text, usuario_nome, criado_em
		  FROM contratos.alteracao WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var a contratos.Alteracao
		var anterior, novo, percentual *int64
		var fimAnterior, fimNovo, usuario, nome *string
		var criado time.Time
		if err := r.Scan(&e, &a.ID, &a.ContratoID, &a.Tipo, &a.Data, &a.Descricao, &anterior, &novo, &fimAnterior, &fimNovo,
			&percentual, &usuario, &nome, &criado); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		a.FimAnterior, a.FimNovo, a.UsuarioID, a.UsuarioNome = textoNulo(fimAnterior), textoNulo(fimNovo), textoNulo(usuario), textoNulo(nome)
		a.CriadoEm = ms(criado)
		if anterior != nil {
			v := contratos.Dinheiro(*anterior)
			a.ValorAnterior = &v
		}
		if novo != nil {
			v := contratos.Dinheiro(*novo)
			a.ValorNovo = &v
		}
		if percentual != nil {
			v := contratos.Percentual(*percentual)
			a.Percentual = &v
		}
		d := da(e)
		d.Alteracoes = append(d.Alteracoes, a)
		p.esperar(t, "ALTERACAO", "", e, 1)
		return nil
	})
	if err != nil {
		return err
	}

	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, contrato_id::text, nome_arquivo, tamanho, sha256, criado_em
		  FROM contratos.anexo WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid) ORDER BY criado_em, id`, func(r pgx.Rows) error {
		var e string
		var a contratos.Anexo
		var criado time.Time
		if err := r.Scan(&e, &a.ID, &a.ContratoID, &a.NomeArquivo, &a.Tamanho, &a.Sha256, &criado); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		a.CriadoEm = ms(criado)
		d := da(e)
		d.Anexos = append(d.Anexos, a)
		p.esperar(t, "ANEXO", "", e, 1)
		p.arquivos = append(p.arquivos, arquivoPlanejado{modulo: t, empresa: e, pasta: contratos.PastaDosArquivos,
			id: a.ID, sha256: a.Sha256, tipo: "application/pdf", tamanho: a.Tamanho})
		return nil
	})
	if err != nil {
		return err
	}
	if err := p.esperarSQL(ctx, org, t, "ANEXOS", "", `SELECT empresa_id::text, count(DISTINCT contrato_id)
		FROM contratos.anexo WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid) GROUP BY 1`); err != nil {
		return err
	}

	sequencias, err := p.sequencias(ctx, org, "contratos.contrato")
	if err != nil {
		return err
	}
	for e, v := range sequencias {
		if p.empresaValida(e) && v > 0 {
			da(e).UltimoNumero = v
		}
	}
	empresas := make([]string, 0, len(dados))
	for e := range dados {
		empresas = append(empresas, e)
	}
	sort.Strings(empresas)
	for _, e := range empresas {
		d := dados[e]
		ultimo := d.UltimoNumero
		for _, c := range d.Contratos {
			ultimo = max(ultimo, c.Numero)
		}
		if ultimo > 0 {
			p.esperar(t, "SEQ", "", e, 1)
		}
		itens, err := contratos.ItensDaMigracao(tenantDe(e), *d)
		if err != nil {
			return err
		}
		p.adicionar(t, e, itens...)
	}
	return nil
}
