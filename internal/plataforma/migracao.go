package plataforma

import (
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
)

// Cópia do Postgres (cmd/migrar, fase 6): os itens que o módulo grava, montados pelas mesmas funções de chave e
// de item que as rotas usam. Assim a cópia nunca diverge da modelagem. Cada função devolve os itens prontos para um
// Put (sem condição): gravar de novo o mesmo item não duplica nada.

// ConviteMigrado é o link de convite ativo de uma empresa. Do Java vem só o hash do token (SHA-256 em hexa, o mesmo
// cálculo daqui), então os links já enviados continuam valendo.
type ConviteMigrado struct {
	EmpresaID string
	TokenHash string
	CriadoEm  int64
	CriadoPor string
}

// PedidoMigrado é o pedido de acesso (pendente ou decidido).
type PedidoMigrado = pedidoDeAcesso

// RetencaoDoPedidoDecidido é quanto o pedido decidido fica guardado (TTL) depois da decisão.
const RetencaoDoPedidoDecidido = retencaoDoPedido

func soPuts(itens []types.TransactWriteItem) []map[string]types.AttributeValue {
	lista := make([]map[string]types.AttributeValue, 0, len(itens))
	for _, i := range itens {
		if i.Put != nil {
			lista = append(lista, i.Put.Item)
		}
	}
	return lista
}

// ItensDaEmpresaMigrada devolve o cadastro (EMPRESA#<id> / META, no GSI1 da lista), o CNPJ e o domínio únicos.
func ItensDaEmpresaMigrada(e Empresa) ([]map[string]types.AttributeValue, error) {
	itens, err := empresas{}.itensParaCriar(e, idDaEmpresa(e.ID))
	if err != nil {
		return nil, err
	}
	return soPuts(itens), nil
}

// ItensDoUsuarioMigrado devolve o cadastro (USUARIO#<id> / META, no GSI1 da empresa ou dos operadores) e o e-mail único.
// O hash BCrypt vem como está: a senha de cada um continua a mesma.
func ItensDoUsuarioMigrado(u Usuario) ([]map[string]types.AttributeValue, error) {
	if u.Acessos == nil {
		u.Acessos = []string{}
	}
	itens, err := usuarios{}.itensParaCriar(u)
	if err != nil {
		return nil, err
	}
	return soPuts(itens), nil
}

// ItensDoConviteMigrado devolve o link ativo da empresa (EMPRESA#<id> / CONVITE) e o apontador CONVITE#<hash> / META.
func ItensDoConviteMigrado(c ConviteMigrado) ([]map[string]types.AttributeValue, error) {
	item, err := attributevalue.MarshalMap(convite{TokenHash: c.TokenHash, CriadoEm: c.CriadoEm, CriadoPor: c.CriadoPor})
	if err != nil {
		return nil, err
	}
	for k, v := range chaveDoConvite(idDaEmpresa(c.EmpresaID)) {
		item[k] = v
	}
	link := chaveDoLinkDoConvite(c.TokenHash)
	link["empresaId"] = texto(c.EmpresaID)
	return []map[string]types.AttributeValue{item, link}, nil
}

// ItensDoPedidoMigrado devolve o pedido (EMPRESA#<id> / PEDIDO#<id>) e, se pendente, o marcador PEDIDO_EMAIL; decidido,
// com o TTL de 90 dias da decisão. Decidido há mais tempo que isso já teria sumido no Go: nada a gravar (nil).
func ItensDoPedidoMigrado(p PedidoMigrado, agora time.Time) ([]map[string]types.AttributeValue, error) {
	e := idDaEmpresa(p.EmpresaID)
	if p.Situacao != situacaoPendente {
		if !instante(p.DecididoEm).Add(retencaoDoPedido).After(agora) {
			return nil, nil
		}
		itens, err := (&Modulo{}).itensDaDecisao(e, p)
		if err != nil {
			return nil, err
		}
		return soPuts(itens), nil
	}
	item, err := attributevalue.MarshalMap(p)
	if err != nil {
		return nil, err
	}
	for k, v := range chaveDoPedido(e, p.ID) {
		item[k] = v
	}
	marcador := chaveDoPedidoPendente(p.Email, p.EmpresaID)
	marcador["pedidoId"] = texto(p.ID)
	return []map[string]types.AttributeValue{marcador, item}, nil
}

// ItemDaMarcaDoSistema é a marca SISTEMA / META, que faz o POST /setup responder "já inicializado". A origem
// "postgres" diz que veio da cópia (rodar a cópia de novo a regrava; um /setup feito no Go não tem origem).
func ItemDaMarcaDoSistema(inicializadoEm, migradoEm int64) map[string]types.AttributeValue {
	marca := chave(dynamo.Global("SISTEMA"), "META")
	marca["inicializadoEm"] = numero(inicializadoEm)
	marca["migradoEm"] = numero(migradoEm)
	marca["origem"] = texto(OrigemDaMarcaMigrada)
	return marca
}

// OrigemDaMarcaMigrada é o atributo origem da marca gravada pela cópia.
const OrigemDaMarcaMigrada = "postgres"

// ChaveDaMarcaDoSistema é a chave da marca SISTEMA / META.
func ChaveDaMarcaDoSistema() map[string]types.AttributeValue {
	return chave(dynamo.Global("SISTEMA"), "META")
}
