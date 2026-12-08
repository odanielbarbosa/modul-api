package main

import (
	"context"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/odanielbarbosa/modul-api/internal/leads"
)

// Gestão de Clientes (leads): os leads (com a marca do CNPJ, a chave única do Java), as interações da linha do tempo
// e o uso da busca por dia (a cota).
func (p *plano) lerLeads(ctx context.Context, org *origem) error {
	const t = moduloLeads
	dados := map[string]*leads.DadosDaMigracao{}
	da := func(e string) *leads.DadosDaMigracao {
		if dados[e] == nil {
			dados[e] = &leads.DadosDaMigracao{}
		}
		return dados[e]
	}
	p.esperar(t, "LEAD", "leads.lead", "", 0)
	p.esperar(t, "CNPJ", "leads.lead (um CNPJ por lead)", "", 0)
	p.esperar(t, "INTERACAO", "leads.interacao", "", 0)
	p.esperar(t, "USO", "leads.uso_da_busca", "", 0)

	err := org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, cnpj, razao_social, nome_fantasia, cnae_codigo, cnae_descricao, municipio,
		       municipio_ibge, uf, telefone, email, porte, to_char(data_abertura, 'YYYY-MM-DD'), ativa, etapa, anotacoes,
		       to_char(proximo_contato, 'YYYY-MM-DD'), instagram, whatsapp, criado_em, versao
		  FROM leads.lead WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var l leads.Lead
		var fantasia, cnae, cnaeDescricao, municipio, uf, telefone, email, porte, abertura, anotacoes, proximo,
			instagram, whatsapp *string
		var ibge *int32
		var criado time.Time
		if err := r.Scan(&e, &l.ID, &l.CNPJ, &l.RazaoSocial, &fantasia, &cnae, &cnaeDescricao, &municipio, &ibge, &uf,
			&telefone, &email, &porte, &abertura, &l.Ativa, &l.Etapa, &anotacoes, &proximo, &instagram, &whatsapp,
			&criado, &l.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		l.NomeFantasia, l.CnaeCodigo, l.CnaeDescricao = textoNulo(fantasia), textoNulo(cnae), textoNulo(cnaeDescricao)
		l.Municipio, l.UF, l.Telefone, l.Email = textoNulo(municipio), textoNulo(uf), textoNulo(telefone), textoNulo(email)
		l.Porte, l.DataAbertura, l.Anotacoes = textoNulo(porte), textoNulo(abertura), textoNulo(anotacoes)
		l.ProximoContato, l.Instagram, l.Whatsapp = textoNulo(proximo), textoNulo(instagram), textoNulo(whatsapp)
		l.CriadoEm = ms(criado)
		if ibge != nil {
			l.MunicipioIBGE = int(*ibge)
		}
		da(e).Leads = append(da(e).Leads, l)
		p.esperar(t, "LEAD", "", e, 1)
		p.esperar(t, "CNPJ", "", e, 1)
		return nil
	})
	if err != nil {
		return err
	}

	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, id::text, lead_id::text, tipo, data_hora, texto, autor_id::text, autor_nome, criado_em
		  FROM leads.interacao WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var i leads.Interacao
		var quando, criado time.Time
		if err := r.Scan(&e, &i.ID, &i.LeadID, &i.Tipo, &quando, &i.Texto, &i.AutorID, &i.AutorNome, &criado); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		i.DataHora, i.CriadoEm = ms(quando), ms(criado)
		da(e).Interacoes = append(da(e).Interacoes, i)
		p.esperar(t, "INTERACAO", "", e, 1)
		return nil
	})
	if err != nil {
		return err
	}

	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, to_char(dia, 'YYYY-MM-DD'), buscas
		  FROM leads.uso_da_busca WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e string
		var u leads.UsoMigrado
		var buscas int32
		if err := r.Scan(&e, &u.Dia, &buscas); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		u.Buscas = int64(buscas)
		da(e).Usos = append(da(e).Usos, u)
		p.esperar(t, "USO", "", e, 1)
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
		itens, err := leads.ItensDaMigracao(tenantDe(e), *dados[e])
		if err != nil {
			return err
		}
		p.adicionar(t, e, itens...)
	}
	return nil
}
