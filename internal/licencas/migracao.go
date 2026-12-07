package licencas

import (
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Cópia do Postgres (cmd/migrar, fase 6), com as mesmas chaves e itens que o módulo grava:
//   - contratolicenca.licenca e plano_empresa → EMPRESA#<e> / CONTRATACAO (uma licença por módulo, o plano);
//   - contratolicenca.contrato → EMPRESA#<e> / CONTRATO#<id>;
//   - contratolicenca.plano → PLANOS / PLANO#<id> e PLANOS / CODIGO#<codigo>;
//   - contratolicenca.modulo_desligado → MODULOS_DESLIGADOS / <codigo>.

// ContratoMigrado é o contrato de licença (histórico).
type ContratoMigrado = contrato

// ContratacaoMigrada são as licenças (uma por módulo) e o plano da empresa.
type ContratacaoMigrada struct {
	Licencas         map[string]Licenca
	PlanoID          string
	PlanoAtribuidoEm int64
}

// EscolherLicenca decide qual de duas licenças do mesmo módulo fica (o Go guarda uma por módulo; o Java, várias):
// a vigente ganha da não vigente; entre duas vigentes, a de validade mais longa (sem validade = para sempre), para a
// empresa não perder acesso que tem hoje; no resto, a mais recente (a "mais relevante" do Java).
func EscolherLicenca(a, b Licenca, hoje string) Licenca {
	va, vb := a.Vigente(hoje), b.Vigente(hoje)
	if va != vb {
		if va {
			return a
		}
		return b
	}
	if va && a.Validade != b.Validade {
		switch {
		case a.Validade == "":
			return a
		case b.Validade == "":
			return b
		case a.Validade > b.Validade:
			return a
		default:
			return b
		}
	}
	if b.CriadaEm > a.CriadaEm {
		return b
	}
	return a
}

// ItemDaContratacaoMigrada monta EMPRESA#<e> / CONTRATACAO (com o GSI1 do plano, se houver).
func ItemDaContratacaoMigrada(e tenant.EmpresaID, c ContratacaoMigrada) (map[string]types.AttributeValue, error) {
	if c.Licencas == nil {
		c.Licencas = map[string]Licenca{}
	}
	return itemDaContratacao(e, contratacao{Licencas: c.Licencas, PlanoID: c.PlanoID, PlanoAtribuidoEm: c.PlanoAtribuidoEm})
}

// ItemDoContratoMigrado monta EMPRESA#<e> / CONTRATO#<id>.
func ItemDoContratoMigrado(e tenant.EmpresaID, c ContratoMigrado) (map[string]types.AttributeValue, error) {
	put, err := store{}.putDoContrato(e, c)
	if err != nil {
		return nil, err
	}
	return put.Put.Item, nil
}

// ItensDoPlanoMigrado monta o plano e o código único.
func ItensDoPlanoMigrado(p Plano) ([]map[string]types.AttributeValue, error) {
	put, err := store{}.putDoPlano(p, -1)
	if err != nil {
		return nil, err
	}
	unico := chaveDoCodigo(p.Codigo)
	unico["planoId"] = texto(p.ID)
	return []map[string]types.AttributeValue{put.Put.Item, unico}, nil
}

// ItemDoModuloDesligadoMigrado monta MODULOS_DESLIGADOS / <codigo>.
func ItemDoModuloDesligadoMigrado(codigo string, desligadoEm int64, desligadoPor string) (map[string]types.AttributeValue, error) {
	item, err := attributevalue.MarshalMap(desligado{Codigo: codigo, DesligadoEm: desligadoEm, DesligadoPor: desligadoPor})
	if err != nil {
		return nil, err
	}
	for k, v := range chave(pkDosDesligados, codigo) {
		item[k] = v
	}
	return item, nil
}
