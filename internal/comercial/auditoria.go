package comercial

import (
	"context"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Trilha de auditoria (a captura automática do Java, AuditoriaDeEntidades): toda gravação de lead e de interação põe
// o registro na MESMA transação, com "comercial" como módulo (no Java, o schema leads) e a tabela como entidade. Os
// campos têm os nomes das propriedades das entidades do Java (LeadEntity, InteracaoEntity). O uso diário da busca
// não é auditado.
const moduloNaTrilha = "comercial"

// Entidades (as tabelas do Java).
const (
	entidadeLead      = "lead"
	entidadeInteracao = "interacao"
)

// auditar põe na transação o registro da mudança de uma entidade.
func (m *Modulo) auditar(ctx context.Context, t *transacao, e tenant.EmpresaID, entidade, id string,
	acao auditoriaapi.Acao, alteracoes map[string]auditoriaapi.Alteracao) error {
	itens, err := m.trilha.Itens(auditoriaapi.DoRequest(ctx, e, m.agora(), moduloNaTrilha, entidade, id, acao,
		alteracoes))
	if err != nil {
		return err
	}
	t.auditoria = append(t.auditoria, itens...)
	return nil
}

// opcional: vazio é nulo (a coluna nula do Java).
func opcional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// naTrilha é o lead como a LeadEntity do Java (sem os campos de controle, que a trilha ignora).
func (l Lead) naTrilha() map[string]any {
	var ibge any
	if l.MunicipioIBGE != 0 {
		ibge = l.MunicipioIBGE
	}
	return map[string]any{
		"cnpj": l.CNPJ, "razaoSocial": l.RazaoSocial, "nomeFantasia": opcional(l.NomeFantasia),
		"cnaeCodigo": opcional(l.CnaeCodigo), "cnaeDescricao": opcional(l.CnaeDescricao),
		"municipio": opcional(l.Municipio), "municipioIbge": ibge, "uf": opcional(l.UF),
		"telefone": opcional(l.Telefone), "email": opcional(l.Email), "porte": opcional(l.Porte),
		"dataAbertura": opcional(l.DataAbertura), "ativa": l.Ativa, "etapa": l.Etapa,
		"anotacoes": opcional(l.Anotacoes), "proximoContato": opcional(l.ProximoContato),
		"instagram": opcional(l.Instagram), "whatsapp": opcional(l.Whatsapp),
		"origem": opcional(l.Origem),
	}
}

// naTrilha é a interação como a InteracaoEntity do Java (dataHora como o Instant.toString).
func (i Interacao) naTrilha() map[string]any {
	return map[string]any{
		"leadId": i.LeadID, "tipo": i.Tipo, "dataHora": Instante(i.DataHora).texto(), "texto": i.Texto,
		"autorId": i.AutorID, "autorNome": i.AutorNome,
	}
}
