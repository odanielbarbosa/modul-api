package contratos

import (
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Cópia do Postgres (cmd/migrar, fase 6): os itens da Gestão de Contratos de uma empresa, com as mesmas chaves e
// índices que as rotas gravam (o GSI1 da rotina só para os contratos que entram nela).

// PastaDosArquivos é a pasta dos PDFs no serviço de arquivos (<empresa>/<pasta>/<id>, a mesma do Java).
const PastaDosArquivos = pastaDosArquivos

// DadosDaMigracao é tudo o que a empresa tem no módulo.
type DadosDaMigracao struct {
	Contratos  []Contrato
	Alteracoes []Alteracao
	Anexos     []Anexo
	// UltimoNumero é o último número de contrato usado (a sequência do Java).
	UltimoNumero int64
}

// ItensDaMigracao monta os contratos, o histórico, os anexos (metadados), a quantidade de anexos de cada contrato e
// o contador do número.
func ItensDaMigracao(e tenant.EmpresaID, d DadosDaMigracao) ([]map[string]types.AttributeValue, error) {
	m := &Modulo{}
	var itens []map[string]types.AttributeValue
	ultimo := d.UltimoNumero
	for _, c := range d.Contratos {
		item, err := m.itemDoContrato(e, c)
		if err != nil {
			return nil, err
		}
		itens = append(itens, item)
		ultimo = max(ultimo, c.Numero)
	}
	for _, a := range d.Alteracoes {
		item, err := m.item(e, skAlteracao(a.ContratoID, a.CriadoEm, a.ID), a, nil)
		if err != nil {
			return nil, err
		}
		itens = append(itens, item)
	}
	quantos := map[string]int64{}
	var ordem []string
	for _, a := range d.Anexos {
		item, err := m.item(e, skAnexo(a.ContratoID, a.ID), a, nil)
		if err != nil {
			return nil, err
		}
		itens = append(itens, item)
		if quantos[a.ContratoID] == 0 {
			ordem = append(ordem, a.ContratoID)
		}
		quantos[a.ContratoID]++
	}
	for _, c := range ordem {
		item, err := m.item(e, skQuantidadeDeAnexos(c), quantidadeDeAnexos{Quantidade: quantos[c]}, nil)
		if err != nil {
			return nil, err
		}
		itens = append(itens, item)
	}
	if ultimo > 0 {
		item := m.chave(e, skSequencia)
		item["ultimo"] = n(ultimo)
		itens = append(itens, item)
	}
	return itens, nil
}
