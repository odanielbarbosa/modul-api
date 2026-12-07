package main

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

// lerEmpresas lê os ids das empresas copiadas (todas, ou a do --empresa).
func (p *plano) lerEmpresas(ctx context.Context, org *origem) error {
	err := org.linhas(ctx, `SELECT id::text FROM empresa.empresa WHERE ($1::uuid IS NULL OR id = $1::uuid) ORDER BY id`,
		[]any{org.filtro}, func(r pgx.Rows) error {
			var id string
			if err := r.Scan(&id); err != nil {
				return err
			}
			p.empresas = append(p.empresas, id)
			return nil
		})
	return err
}

// Plataforma: empresas, usuários (o hash BCrypt como está), o convite ativo e os pedidos de acesso. Fica de fora o
// efêmero: sessões (todo mundo entra de novo), links de redefinição de senha e de confirmação de e-mail (pede-se
// outro) e os recursos conhecidos do Java (a reconciliação de acessos ainda não existe no Go).
func (p *plano) lerPlataforma(ctx context.Context, org *origem) error {
	const t = moduloPlataforma
	var inicializadoEm int64
	err := org.porEmpresa(ctx, `
		SELECT id::text, razao_social, nome_fantasia, cnpj, dominio, situacao, criada_em, termos_versao,
		       termos_aceitos_em, versao, exclusao_solicitada_em
		  FROM empresa.empresa WHERE ($1::uuid IS NULL OR id = $1::uuid)`, func(r pgx.Rows) error {
		var e plataforma.Empresa
		var fantasia, termos *string
		var criada time.Time
		var aceitos, exclusao *time.Time
		if err := r.Scan(&e.ID, &e.RazaoSocial, &fantasia, &e.Cnpj, &e.Dominio, &e.Situacao, &criada, &termos,
			&aceitos, &e.Versao, &exclusao); err != nil {
			return err
		}
		e.NomeFantasia, e.CriadaEm, e.TermosVersao = textoNulo(fantasia), ms(criada), textoNulo(termos)
		e.TermosAceitosEm, e.ExclusaoPedidaEm = msNulo(aceitos), msNulo(exclusao)
		if inicializadoEm == 0 || e.CriadaEm < inicializadoEm {
			inicializadoEm = e.CriadaEm
		}
		itens, err := plataforma.ItensDaEmpresaMigrada(e)
		if err != nil {
			return err
		}
		p.adicionar(t, e.ID, itens...)
		for _, c := range []string{"META", "CNPJ (global)", "DOMINIO (global)"} {
			p.esperar(t, c, "empresa.empresa", e.ID, 1)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Usuários: com --empresa, só os membros dela (o operador não tem empresa).
	err = org.linhas(ctx, `
		SELECT id::text, coalesce(empresa_id::text, ''), tipo, nome, email, senha_hash, acessos, situacao, criado_em,
		       senha_provisoria, primeiro_acesso_pendente, email_confirmado_em, ultimo_acesso_em, versao
		  FROM identidadeacesso.usuario
		 WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, []any{org.filtro}, func(r pgx.Rows) error {
		var u plataforma.Usuario
		var acessos string
		var criado time.Time
		var confirmado, ultimo *time.Time
		if err := r.Scan(&u.ID, &u.EmpresaID, &u.Tipo, &u.Nome, &u.Email, &u.SenhaHash, &acessos, &u.Situacao, &criado,
			&u.SenhaProvisoria, &u.PrimeiroAcessoPendente, &confirmado, &ultimo, &u.Versao); err != nil {
			return err
		}
		if u.EmpresaID != "" && !p.empresaValida(u.EmpresaID) {
			p.aviso("usuário %s é de uma empresa que não existe (%s): não copiado", u.ID, u.EmpresaID)
			return nil
		}
		u.Acessos = plataforma.NormalizarAcessos(strings.Split(acessos, ","))
		u.CriadoEm, u.EmailConfirmadoEm, u.UltimoAcessoEm = ms(criado), msNulo(confirmado), msNulo(ultimo)
		itens, err := plataforma.ItensDoUsuarioMigrado(u)
		if err != nil {
			return err
		}
		p.adicionar(t, u.EmpresaID, itens...)
		p.esperar(t, "USUARIO (global)", "identidadeacesso.usuario", u.EmpresaID, 1)
		p.esperar(t, "EMAIL (global)", "identidadeacesso.usuario", u.EmpresaID, 1)
		return nil
	})
	if err != nil {
		return err
	}

	// Convite: só o ativo (o Go apaga o desativado na hora).
	err = org.porEmpresa(ctx, `
		SELECT empresa_id::text, token_hash, criado_em, criado_por::text FROM identidadeacesso.convite
		 WHERE ativo AND ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var c plataforma.ConviteMigrado
		var criado time.Time
		if err := r.Scan(&c.EmpresaID, &c.TokenHash, &criado, &c.CriadoPor); err != nil {
			return err
		}
		if !p.empresaValida(c.EmpresaID) {
			return nil
		}
		c.CriadoEm = ms(criado)
		itens, err := plataforma.ItensDoConviteMigrado(c)
		if err != nil {
			return err
		}
		p.adicionar(t, c.EmpresaID, itens...)
		p.esperar(t, "CONVITE", "identidadeacesso.convite (ativo)", c.EmpresaID, 1)
		p.esperar(t, "CONVITE (global)", "identidadeacesso.convite (ativo)", c.EmpresaID, 1)
		return nil
	})
	if err != nil {
		return err
	}

	// Pedidos de acesso: os pendentes e os decididos há menos de 90 dias (a retenção do Go).
	pulados := 0
	err = org.porEmpresa(ctx, `
		SELECT id::text, empresa_id::text, nome, email, via_google, situacao, criado_em, decidido_por::text, decidido_em
		  FROM identidadeacesso.pedido_de_acesso WHERE ($1::uuid IS NULL OR empresa_id = $1::uuid)`, func(r pgx.Rows) error {
		var d plataforma.PedidoMigrado
		var criado time.Time
		var por *string
		var em *time.Time
		if err := r.Scan(&d.ID, &d.EmpresaID, &d.Nome, &d.Email, &d.ViaGoogle, &d.Situacao, &criado, &por, &em); err != nil {
			return err
		}
		if !p.empresaValida(d.EmpresaID) {
			return nil
		}
		d.CriadoEm, d.DecididoPor, d.DecididoEm = ms(criado), textoNulo(por), msNulo(em)
		if d.Situacao != "PENDENTE" && d.DecididoEm == 0 {
			d.DecididoEm = d.CriadoEm
		}
		itens, err := plataforma.ItensDoPedidoMigrado(d, p.agora)
		if err != nil {
			return err
		}
		if len(itens) == 0 {
			pulados++
			return nil
		}
		p.adicionar(t, d.EmpresaID, itens...)
		p.esperar(t, "PEDIDO", "identidadeacesso.pedido_de_acesso (pendente ou decidido há < 90 dias)", d.EmpresaID, 1)
		if d.Situacao == "PENDENTE" {
			p.esperar(t, "PEDIDO_EMAIL (global)", "identidadeacesso.pedido_de_acesso (pendente)", d.EmpresaID, 1)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if pulados > 0 {
		p.aviso("plataforma: %d pedido(s) de acesso decididos há mais de 90 dias não copiados (no Go já teriam vencido)", pulados)
	}

	// A marca do sistema: o /setup do Go responde "já inicializado".
	if inicializadoEm == 0 {
		inicializadoEm = p.agora.UnixMilli()
	}
	p.adicionar(t, "", plataforma.ItemDaMarcaDoSistema(inicializadoEm, p.agora.UnixMilli()))
	p.esperar(t, "SISTEMA (global)", "marca SISTEMA / META (o /setup não roda de novo)", "", 1)
	return nil
}
