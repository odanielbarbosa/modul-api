package main

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/odanielbarbosa/modul-api/internal/licencas"
)

// fuso das datas de negócio (o "hoje" da validade da licença), o do Java.
var fuso = time.FixedZone("America/Sao_Paulo", -3*60*60)

// Licenças (no Java, contratolicenca): licença e plano da empresa viram o item CONTRATACAO (uma licença por módulo:
// fica a vigente de validade mais longa, ver licencas.EscolherLicenca), os contratos o histórico CONTRATO#; os
// planos e os módulos desligados, que não têm empresa, só sem --empresa.
func (p *plano) lerLicencas(ctx context.Context, org *origem) error {
	const t = moduloLicencas
	hoje := p.agora.In(fuso).Format(time.DateOnly)
	contratacoes := map[string]*licencas.ContratacaoMigrada{}
	contratacao := func(e string) *licencas.ContratacaoMigrada {
		if contratacoes[e] == nil {
			contratacoes[e] = &licencas.ContratacaoMigrada{Licencas: map[string]licencas.Licenca{}}
		}
		return contratacoes[e]
	}
	varias := 0
	err := org.porEmpresa(ctx, `
		SELECT empresa_id::text, coalesce(contrato_id::text, ''), modulo, status, to_char(validade, 'YYYY-MM-DD'), criada_em
		  FROM contratolicenca.licenca WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)
		 ORDER BY criada_em, id`, func(r pgx.Rows) error {
		var e string
		var l licencas.Licenca
		var validade *string
		var criada time.Time
		if err := r.Scan(&e, &l.ContratoID, &l.Modulo, &l.Status, &validade, &criada); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		l.Validade, l.CriadaEm = textoNulo(validade), ms(criada)
		c := contratacao(e)
		if atual, ok := c.Licencas[l.Modulo]; ok {
			varias++
			l = licencas.EscolherLicenca(atual, l, hoje)
		}
		c.Licencas[l.Modulo] = l
		return nil
	})
	if err != nil {
		return err
	}
	if varias > 0 {
		p.aviso("licenças: %d licença(s) a mais do mesmo módulo e empresa juntadas numa só (o Go guarda uma por módulo; os contratos continuam no histórico)", varias)
	}
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, plano_id::text, atribuido_em FROM contratolicenca.plano_empresa
		 WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var e, plano string
		var em time.Time
		if err := r.Scan(&e, &plano, &em); err != nil {
			return err
		}
		if p.empresaValida(e) {
			c := contratacao(e)
			c.PlanoID, c.PlanoAtribuidoEm = plano, ms(em)
		}
		return nil
	})
	if err != nil {
		return err
	}
	empresas := make([]string, 0, len(contratacoes))
	for e := range contratacoes {
		empresas = append(empresas, e)
	}
	sort.Strings(empresas)
	p.esperar(t, "CONTRATACAO", "contratolicenca.licenca + plano_empresa (uma por empresa)", "", 0)
	for _, e := range empresas {
		item, err := licencas.ItemDaContratacaoMigrada(tenantDe(e), *contratacoes[e])
		if err != nil {
			return err
		}
		p.adicionar(t, e, item)
		p.esperar(t, "CONTRATACAO", "", e, 1)
	}

	p.esperar(t, "CONTRATO", "contratolicenca.contrato", "", 0)
	err = org.porEmpresa(ctx, `
		SELECT id::text, empresa_id::text, status, to_char(inicio_vigencia, 'YYYY-MM-DD'),
		       to_char(fim_vigencia, 'YYYY-MM-DD'), criado_em, versao
		  FROM contratolicenca.contrato WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var c licencas.ContratoMigrado
		var e string
		var fim *string
		var criado time.Time
		if err := r.Scan(&c.ID, &e, &c.Status, &c.InicioVigencia, &fim, &criado, &c.Versao); err != nil {
			return err
		}
		if !p.empresaValida(e) {
			return nil
		}
		c.FimVigencia, c.CriadoEm = textoNulo(fim), ms(criado)
		item, err := licencas.ItemDoContratoMigrado(tenantDe(e), c)
		if err != nil {
			return err
		}
		p.adicionar(t, e, item)
		p.esperar(t, "CONTRATO", "", e, 1)
		return nil
	})
	if err != nil || p.o.Empresa != "" {
		return err
	}

	err = org.linhas(ctx, `
		SELECT id::text, codigo, nome, descricao, modulos, limite_usuarios, ativo, padrao, criado_em, versao,
		       pedidos_lia_mes
		  FROM contratolicenca.plano`, nil, func(r pgx.Rows) error {
		var pl licencas.Plano
		var descricao *string
		var modulos string
		var limite, lia *int32
		var criado time.Time
		if err := r.Scan(&pl.ID, &pl.Codigo, &pl.Nome, &descricao, &modulos, &limite, &pl.Ativo, &pl.Padrao, &criado,
			&pl.Versao, &lia); err != nil {
			return err
		}
		pl.Descricao, pl.CriadoEm = textoNulo(descricao), ms(criado)
		pl.Modulos = []string{}
		for _, m := range strings.Split(modulos, ",") {
			if m = strings.TrimSpace(m); m != "" {
				pl.Modulos = append(pl.Modulos, m)
			}
		}
		pl.LimiteDeUsuarios, pl.PedidosDaLiaPorMes = inteiroOpcional(limite), inteiroOpcional(lia)
		itens, err := licencas.ItensDoPlanoMigrado(pl)
		if err != nil {
			return err
		}
		p.adicionar(t, "", itens...)
		p.esperar(t, "PLANO (global)", "contratolicenca.plano", "", 1)
		p.esperar(t, "CODIGO (global)", "contratolicenca.plano (código único)", "", 1)
		return nil
	})
	if err != nil {
		return err
	}
	return org.linhas(ctx, `SELECT codigo, desligado_em, coalesce(desligado_por::text, '') FROM contratolicenca.modulo_desligado`,
		nil, func(r pgx.Rows) error {
			var codigo, por string
			var em time.Time
			if err := r.Scan(&codigo, &em, &por); err != nil {
				return err
			}
			item, err := licencas.ItemDoModuloDesligadoMigrado(codigo, ms(em), por)
			if err != nil {
				return err
			}
			p.adicionar(t, "", item)
			p.esperar(t, "MODULOS_DESLIGADOS (global)", "contratolicenca.modulo_desligado", "", 1)
			return nil
		})
}

func inteiroOpcional(n *int32) *int {
	if n == nil {
		return nil
	}
	v := int(*n)
	return &v
}
