package leads

import (
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Cópia do Postgres (cmd/migrar): os itens da Gestão de Clientes de uma empresa, com as mesmas chaves que as rotas
// gravam.

// UsoMigrado é uma linha de leads.uso_da_busca: as buscas da empresa num dia (AAAA-MM-DD).
type UsoMigrado struct {
	Dia    string
	Buscas int64
}

// DadosDaMigracao é tudo o que a empresa tem no módulo.
type DadosDaMigracao struct {
	Leads      []Lead
	Interacoes []Interacao
	Usos       []UsoMigrado
}

// ItensDaMigracao monta os leads (com a marca do CNPJ), as interações e o uso da busca (com o TTL de 90 dias).
func ItensDaMigracao(e tenant.EmpresaID, d DadosDaMigracao) ([]map[string]types.AttributeValue, error) {
	m := &Modulo{}
	var itens []map[string]types.AttributeValue
	for _, l := range d.Leads {
		lead, marca, err := m.itensDoLeadNovo(e, l)
		if err != nil {
			return nil, err
		}
		itens = append(itens, lead, marca)
	}
	for _, i := range d.Interacoes {
		item, err := m.item(e, skInteracao(i.LeadID, i.ID), i)
		if err != nil {
			return nil, err
		}
		itens = append(itens, item)
	}
	for _, u := range d.Usos {
		dia, ok := lerData(u.Dia)
		if !ok {
			continue
		}
		item := m.chave(e, skUso(dia))
		item["buscas"] = n(u.Buscas)
		item[dynamo.ExpiraEm] = n(dia.MaisDias(diasDeUso + 1).t.Unix())
		itens = append(itens, item)
	}
	return itens, nil
}
