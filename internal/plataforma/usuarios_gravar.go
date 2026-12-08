package plataforma

import (
	"context"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

func errUsuarioJaExisteCom(email string) error {
	return erros.Novo(erros.Conflito, "IDENTIDADE_ACESSO.USUARIO_JA_EXISTE", "Já existe um usuário com o e-mail "+email+".")
}

// itensParaSalvar regrava o usuário alterado (como o save do JPA): condição na versão lida, versão + 1 e, se o
// e-mail mudou, a troca do e-mail único. O primeiro item é o usuário; o último, o e-mail novo (se houver).
func (s usuarios) itensParaSalvar(antes Usuario, depois Usuario) ([]types.TransactWriteItem, Usuario, error) {
	depois.Versao = antes.Versao + 1
	item, err := itemDoUsuario(depois)
	if err != nil {
		return nil, depois, err
	}
	itens := []types.TransactWriteItem{{Put: &types.Put{
		TableName: aws.String(s.tabela), Item: item, ConditionExpression: aws.String("versao = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":v": numero(antes.Versao)},
	}}}
	if depois.Email != antes.Email {
		novo := chaveDoEmail(depois.Email)
		novo["usuarioId"] = texto(depois.ID)
		itens = append(itens,
			types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(s.tabela), Key: chaveDoEmail(antes.Email)}},
			types.TransactWriteItem{Put: &types.Put{TableName: aws.String(s.tabela), Item: novo,
				ConditionExpression: aws.String("attribute_not_exists(PK)")}})
	}
	return itens, depois, nil
}

// salvarUsuario grava o usuário alterado e os extras (e-mails na fila, links...) numa transação só. Outro gravou
// antes: COMUM.CONFLITO_DE_VERSAO; e-mail novo já usado: IDENTIDADE_ACESSO.USUARIO_JA_EXISTE.
func (m *Modulo) salvarUsuario(ctx context.Context, antes, depois Usuario, extras ...types.TransactWriteItem) (Usuario, error) {
	itens, salvo, err := m.usuarios.itensParaSalvar(antes, depois)
	if err != nil {
		return Usuario{}, err
	}
	emailNovo := len(itens) - 1
	if len(itens) == 1 {
		emailNovo = -2
	}
	trilha, err := m.itensDaTrilha(m.registroDoUsuario(ctx, &antes, &depois))
	if err != nil {
		return Usuario{}, err
	}
	// A trilha vai no fim: as posições acima (usuário 0, e-mail novo no fim dos itens do usuário, vaga) não mudam.
	itens = append(append(itens, extras...), trilha...)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	switch i := indiceRecusado(err); {
	case vagaDisputada(err, itens):
		return Usuario{}, errVagaDisputada
	case i == 0:
		return Usuario{}, erros.VersaoDesatualizada
	case i == emailNovo:
		return Usuario{}, errUsuarioJaExisteCom(depois.Email)
	case err != nil:
		return Usuario{}, err
	}
	return salvo, nil
}
