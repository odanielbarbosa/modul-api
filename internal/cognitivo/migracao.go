package cognitivo

import (
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Cópia do Postgres (cmd/migrar, fase 6): o uso por dia, a franquia gasta no mês e os pacotes extras de uma empresa,
// com as mesmas chaves, índice e TTL que o módulo grava.

// UsoMigrado é o uso de um dia (pedidos e tokens).
type UsoMigrado struct {
	Dia           time.Time
	Pedidos       int64
	TokensEntrada int64
	TokensSaida   int64
}

// FranquiaMigrada é quanto da franquia de um mês foi gasto.
type FranquiaMigrada struct {
	Mes    time.Time
	Usados int
}

// PacoteMigrado é um pacote extra de pedidos.
type PacoteMigrado = pacote

// ItensDaMigracao monta os itens USO#, FRANQUIA# e PACOTE# da empresa.
func ItensDaMigracao(e tenant.EmpresaID, usos []UsoMigrado, franquias []FranquiaMigrada, pacotes []PacoteMigrado) ([]map[string]types.AttributeValue, error) {
	m := &Modulo{}
	var itens []map[string]types.AttributeValue
	for _, u := range usos {
		item, err := attributevalue.MarshalMap(usoDoDia{
			EmpresaID: e.String(), Dia: u.Dia.Format(formatoDeDia), Pedidos: u.Pedidos,
			TokensEntrada: u.TokensEntrada, TokensSaida: u.TokensSaida,
		})
		if err != nil {
			return nil, err
		}
		// Os mesmos atributos de índice e TTL do chavesDoUso (o SET das gravações do dia).
		_, valores := chavesDoUso(e, u.Dia)
		_, gsiPK, gsiSK := dynamo.Indice(1)
		item[gsiPK], item[gsiSK], item[dynamo.ExpiraEm] = valores[":gpk"], valores[":gsk"], valores[":expira"]
		for k, v := range m.chave(e, prefixoDoUso+u.Dia.Format(formatoDeDia)) {
			item[k] = v
		}
		itens = append(itens, item)
	}
	for _, f := range franquias {
		item := m.chave(e, skDaFranquia(f.Mes))
		item["mes"] = s(f.Mes.Format("2006-01"))
		item["usados"] = n(int64(f.Usados))
		itens = append(itens, item)
	}
	for _, p := range pacotes {
		item, err := attributevalue.MarshalMap(p)
		if err != nil {
			return nil, err
		}
		for k, v := range m.chave(e, prefixoDoPacote+p.ID) {
			item[k] = v
		}
		itens = append(itens, item)
	}
	return itens, nil
}
