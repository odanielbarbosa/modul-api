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

// itensParaSalvar regrava o usuário alterado (como o save do JPA): condição na versão lida, versão + 1 e, se o login
// ou o e-mail mudou, a troca do apontador único. O primeiro item é o usuário.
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
	trocar := func(velha, nova map[string]types.AttributeValue, tinha, tem bool) {
		if tinha {
			itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(s.tabela), Key: velha}})
		}
		if tem {
			itens = append(itens, s.apontador(nova, depois.ID))
		}
	}
	if depois.Email != antes.Email {
		trocar(chaveDoEmail(antes.Email), chaveDoEmail(depois.Email), antes.Email != "", depois.Email != "")
	}
	if depois.Login != antes.Login {
		trocar(chaveDoLogin(antes.Login), chaveDoLogin(depois.Login), antes.Login != "", depois.Login != "")
	}
	return itens, depois, nil
}

// salvarUsuario grava o usuário alterado e os extras (e-mails na fila, links...) numa transação só. Outro gravou
// antes: COMUM.CONFLITO_DE_VERSAO; login ou e-mail novos já usados: 409.
func (m *Modulo) salvarUsuario(ctx context.Context, antes, depois Usuario, extras ...types.TransactWriteItem) (Usuario, error) {
	itens, salvo, err := m.usuarios.itensParaSalvar(antes, depois)
	if err != nil {
		return Usuario{}, err
	}
	doUsuario := len(itens)
	trilha, err := m.itensDaTrilha(m.registroDoUsuario(ctx, &antes, &depois))
	if err != nil {
		return Usuario{}, err
	}
	// A trilha vai no fim: as posições acima (usuário 0, apontadores até doUsuario, vaga) não mudam.
	itens = append(append(itens, extras...), trilha...)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	switch i := indiceRecusado(err); {
	case vagaDisputada(err, itens):
		return Usuario{}, errVagaDisputada
	case i == 0:
		return Usuario{}, erros.VersaoDesatualizada
	case i > 0 && i < doUsuario:
		return Usuario{}, errDeUnicidade(itens, i, depois)
	case err != nil:
		return Usuario{}, err
	}
	return salvo, nil
}
