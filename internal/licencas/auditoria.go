package licencas

import (
	"context"
	"maps"
	"slices"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Trilha de auditoria (a captura automática do Java, AuditoriaDeEntidades): no Java, licenca, contrato e
// plano_empresa eram linhas do schema contratolicenca, cada uma auditada no INSERT/UPDATE/DELETE. No Go as licenças e
// o plano da empresa moram no item CONTRATACAO; os registros saem da comparação desse item antes e depois da mudança,
// com as entidades e os nomes de campo do Java, e entram na mesma transação (no FIM da lista, para não mudar os
// índices que indiceRecusado/errExtraRecusado usam).
//
//   - licenca: entidadeId = o código do módulo. No Go a licença não tem id (é uma por módulo, chave do mapa), e o
//     módulo é o que a identifica dentro da empresa. Campos: contratoId, modulo, status, validade.
//   - contrato: entidadeId = id do contrato. Campos: status, inicioVigencia, fimVigencia.
//   - plano_empresa: entidadeId = id da empresa (uma linha por empresa no Java). Campo: planoId (atribuidoEm é o
//     criadoEm da entidade, de controle).
const schemaDoJava = "contratolicenca"

// licencaAuditada é a licença com os nomes de propriedade da LicencaEntity (vazio = nulo).
func licencaAuditada(l Licenca) map[string]any {
	return semVazios(map[string]any{"contratoId": l.ContratoID, "modulo": l.Modulo, "status": l.Status,
		"validade": l.Validade})
}

// contratoAuditado é o contrato com os nomes de propriedade da ContratoEntity.
func contratoAuditado(k contrato) map[string]any {
	return semVazios(map[string]any{"status": k.Status, "inicioVigencia": k.InicioVigencia,
		"fimVigencia": k.FimVigencia})
}

func semVazios(m map[string]any) map[string]any {
	maps.DeleteFunc(m, func(_ string, v any) bool { return v == "" })
	return m
}

// registro de uma entidade de contratolicenca; antes/depois nil = não existia / deixou de existir.
func (m *Modulo) registro(ctx context.Context, e tenant.EmpresaID, entidade, id string, antes, depois map[string]any) auditoriaapi.Registro {
	acao := auditoriaapi.Alterou
	switch {
	case antes == nil:
		acao = auditoriaapi.Criou
	case depois == nil:
		acao = auditoriaapi.Excluiu
	}
	var a, d any
	if antes != nil {
		a = antes
	}
	if depois != nil {
		d = depois
	}
	return auditoriaapi.DoRequest(ctx, e, m.relogio.Agora(), schemaDoJava, entidade, id, acao,
		auditoriaapi.Diferenca(a, d))
}

// registrosDaContratacao compara a contratação antes e depois: um registro por licença criada, alterada ou excluída
// (por módulo, em ordem) e um pela troca do plano. Alterações vazias ficam de fora.
func (m *Modulo) registrosDaContratacao(ctx context.Context, e tenant.EmpresaID, antes, depois contratacao) []auditoriaapi.Registro {
	var registros []auditoriaapi.Registro
	codigos := slices.Sorted(maps.Keys(antes.Licencas))
	for codigo := range depois.Licencas {
		if _, ok := antes.Licencas[codigo]; !ok {
			codigos = append(codigos, codigo)
		}
	}
	slices.Sort(codigos)
	for _, codigo := range codigos {
		var a, d map[string]any
		if l, ok := antes.Licencas[codigo]; ok {
			a = licencaAuditada(l)
		}
		if l, ok := depois.Licencas[codigo]; ok {
			d = licencaAuditada(l)
		}
		registros = append(registros, m.registro(ctx, e, "licenca", codigo, a, d))
	}
	if antes.PlanoID != depois.PlanoID || antes.PlanoValidoAte != depois.PlanoValidoAte {
		var a, d map[string]any
		if antes.PlanoID != "" {
			a = semVazios(map[string]any{"planoId": antes.PlanoID, "validoAte": antes.PlanoValidoAte})
		}
		if depois.PlanoID != "" {
			d = semVazios(map[string]any{"planoId": depois.PlanoID, "validoAte": depois.PlanoValidoAte})
		}
		registros = append(registros, m.registro(ctx, e, "plano_empresa", e.String(), a, d))
	}
	return slices.DeleteFunc(registros, auditoriaapi.Registro.Vazio)
}

// itensDeAuditoria são os itens da trilha para os registros (nenhum se não há o que registrar).
func (m *Modulo) itensDeAuditoria(registros ...auditoriaapi.Registro) ([]types.TransactWriteItem, error) {
	if len(registros) == 0 {
		return nil, nil
	}
	return m.trilha.Itens(registros...)
}

// auditarContratacao é o que alterarContratacao chama: os itens da trilha para a mudança na contratação.
func (m *Modulo) auditarContratacao(ctx context.Context, e tenant.EmpresaID, antes, depois contratacao) ([]types.TransactWriteItem, error) {
	return m.itensDeAuditoria(m.registrosDaContratacao(ctx, e, antes, depois)...)
}

// copiar devolve a contratação com o próprio mapa de licenças (para comparar com a mudada).
func (c contratacao) copiar() contratacao {
	c.Licencas = maps.Clone(c.Licencas)
	if c.Licencas == nil {
		c.Licencas = map[string]Licenca{}
	}
	return c
}
