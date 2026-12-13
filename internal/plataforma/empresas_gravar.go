package plataforma

import (
	"context"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

var padraoDeDominio = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// NormalizarDominio aplica o Dominio do Java: minúsculo, sem espaços, formato suaempresa.com.br, até 120 caracteres.
func NormalizarDominio(dominio string) (string, error) {
	dominio = strings.ToLower(strings.TrimSpace(dominio))
	if len(dominio) > 120 || !padraoDeDominio.MatchString(dominio) {
		return "", erros.Novo(erros.RegraDeNegocio, "EMPRESA.DOMINIO_INVALIDO",
			"Domínio inválido: use o formato suaempresa.com.br (sem @ e sem espaços).")
	}
	return dominio, nil
}

func errDominioJaCadastrado(dominio string) error {
	return erros.Novo(erros.RegraDeNegocio, "EMPRESA.DOMINIO_JA_CADASTRADO", "Já existe uma empresa com o domínio "+dominio+".")
}

func errEmpresaNaoEncontrada(id string) error {
	return erros.Novo(erros.NaoEncontrado, "EMPRESA.NAO_ENCONTRADA", "Empresa não encontrada: "+id)
}

// idDaEmpresa é a empresa de um cadastro já lido do banco (nunca de parâmetro do cliente sem conferência).
func idDaEmpresa(id string) tenant.EmpresaID {
	u, err := uuid.Parse(id)
	if err != nil {
		return tenant.EmpresaID{}
	}
	return tenant.DoCadastro(u)
}

// itemDaEmpresa monta o item com as chaves e o índice da lista de empresas.
func itemDaEmpresa(e Empresa) (map[string]types.AttributeValue, error) {
	item, err := attributevalue.MarshalMap(e)
	if err != nil {
		return nil, err
	}
	for k, v := range chaveDaEmpresa(idDaEmpresa(e.ID)) {
		item[k] = v
	}
	_, pk, sk := dynamo.Indice(1)
	item[pk] = texto(dynamo.Global("EMPRESAS"))
	item[sk] = texto(strings.ToLower(e.RazaoSocial) + "#" + e.ID)
	return item, nil
}

// buscar lê a empresa pelo id (texto de um cadastro ou do caminho; inválido = não existe).
func (s empresas) buscar(ctx context.Context, id string) (Empresa, bool, error) {
	empresa := idDaEmpresa(id)
	if !empresa.Valida() {
		return Empresa{}, false, nil
	}
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDaEmpresa(empresa), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return Empresa{}, false, err
	}
	var e Empresa
	err = attributevalue.UnmarshalMap(out.Item, &e)
	return e, err == nil, err
}

// salvarEmpresa regrava a empresa alterada: condição na versão lida, versão + 1 e, se o domínio mudou, a troca do
// domínio único. Extras entram na mesma transação.
func (m *Modulo) salvarEmpresa(ctx context.Context, antes, depois Empresa, extras ...types.TransactWriteItem) (Empresa, error) {
	depois.Versao = antes.Versao + 1
	item, err := itemDaEmpresa(depois)
	if err != nil {
		return Empresa{}, err
	}
	itens := []types.TransactWriteItem{{Put: &types.Put{
		TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String("versao = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":v": numero(antes.Versao)},
	}}}
	dominioNovo := -2
	if depois.Dominio != antes.Dominio {
		novo := chave(dynamo.Global("DOMINIO", depois.Dominio), "META")
		novo["empresaId"] = texto(depois.ID)
		itens = append(itens,
			types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela),
				Key: chave(dynamo.Global("DOMINIO", antes.Dominio), "META")}},
			types.TransactWriteItem{Put: &types.Put{TableName: aws.String(m.tabela), Item: novo,
				ConditionExpression: aws.String("attribute_not_exists(PK)")}})
		dominioNovo = 2
	}
	trilha, err := m.itensDaTrilha(m.registroDaEmpresa(ctx, &antes, &depois))
	if err != nil {
		return Empresa{}, err
	}
	// A trilha vai no fim: as posições acima (empresa 0, domínio novo 2) não mudam.
	inicioDosExtras := len(itens)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: append(append(itens, extras...), trilha...)})
	switch i := indiceRecusado(err); {
	case i == 0:
		return Empresa{}, erros.VersaoDesatualizada
	case i == dominioNovo:
		return Empresa{}, errDominioJaCadastrado(depois.Dominio)
	case i >= inicioDosExtras && i < inicioDosExtras+len(extras):
		return Empresa{}, &extraRecusado{indice: i - inicioDosExtras, err: err}
	case err != nil:
		return Empresa{}, err
	}
	return depois, nil
}

// extraRecusado: a condição de um dos extras de salvarEmpresa (pela posição na lista dos extras) recusou a gravação.
type extraRecusado struct {
	indice int
	err    error
}

func (e *extraRecusado) Error() string { return e.err.Error() }
func (e *extraRecusado) Unwrap() error { return e.err }

// alterarDominio troca o domínio de e-mail da empresa (deve estar livre; o mesmo = nada) e migra o login dos usuários
// que usam o domínio antigo (joao@antigo.com.br → joao@novo.com.br). Quem entra com o próprio e-mail não muda.
//
// No Java é uma transação só. Aqui os e-mails novos são conferidos antes de gravar qualquer coisa (já usado → 409) e
// depois cada usuário é gravado na sua transação. Devolve também quantos usuários migraram.
func (m *Modulo) alterarDominio(ctx context.Context, e Empresa, dominio string) (Empresa, int, error) {
	novo, err := NormalizarDominio(dominio)
	if err != nil {
		return Empresa{}, 0, err
	}
	if novo == e.Dominio {
		return e, 0, nil
	}
	if usado, err := m.empresas.existe(ctx, dynamo.Global("DOMINIO", novo)); err != nil || usado {
		if err != nil {
			return Empresa{}, 0, err
		}
		return Empresa{}, 0, errDominioJaCadastrado(novo)
	}
	todos, err := m.usuarios.deOrigem(ctx, idDaEmpresa(e.ID))
	if err != nil {
		return Empresa{}, 0, err
	}
	sufixo := "@" + e.Dominio
	var migrar []Usuario
	for _, u := range todos {
		if e.Dominio == "" || !strings.HasSuffix(u.Email, sufixo) {
			continue
		}
		local, _, _ := strings.Cut(u.Email, "@")
		email := local + "@" + novo
		if _, existe, err := m.usuarios.buscarPorEmail(ctx, email); err != nil || existe {
			if err != nil {
				return Empresa{}, 0, err
			}
			return Empresa{}, 0, errUsuarioJaExisteCom(email)
		}
		migrar = append(migrar, u)
	}
	depois := e
	depois.Dominio = novo
	salva, err := m.salvarEmpresa(ctx, e, depois)
	if err != nil {
		return Empresa{}, 0, err
	}
	for _, u := range migrar {
		local, _, _ := strings.Cut(u.Email, "@")
		alterado := u
		alterado.Email = local + "@" + novo
		alterado.EmailConfirmadoEm = 0 // e-mail novo ainda não confirmado, como no Java
		alterado.SenhaPeloEmail = false
		if _, err := m.salvarUsuario(ctx, u, alterado); err != nil {
			return Empresa{}, 0, err
		}
	}
	return salva, len(migrar), nil
}

// daEmpresa lê todos os usuários da empresa (GSI1, por nome): os de origem e, pelos vínculos, a visão das pessoas de
// outras empresas da conta.
func (s usuarios) daEmpresa(ctx context.Context, e tenant.EmpresaID) ([]Usuario, error) {
	return s.consultarIndice(ctx, dynamo.DaEmpresa(e, "USUARIOS"))
}

// deOrigem são só os usuários que nasceram na empresa (sem a visão das pessoas de outras empresas da conta).
func (s usuarios) deOrigem(ctx context.Context, e tenant.EmpresaID) ([]Usuario, error) {
	todos, err := s.daEmpresa(ctx, e)
	if err != nil {
		return nil, err
	}
	lista := todos[:0]
	for _, u := range todos {
		if !u.DeOutraEmpresa() {
			lista = append(lista, u)
		}
	}
	return lista, nil
}

// consultarIndice lê todos os usuários de uma partição do GSI1 (empresa ou operadores), em ordem de nome.
func (s usuarios) consultarIndice(ctx context.Context, pk string) ([]Usuario, error) {
	indice, campo, _ := dynamo.Indice(1)
	var lista []Usuario
	var inicio map[string]types.AttributeValue
	for {
		out, err := s.c.API.Query(ctx, &dynamodb.QueryInput{
			TableName: aws.String(s.tabela), IndexName: aws.String(indice),
			KeyConditionExpression:    aws.String(campo + " = :pk"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":pk": texto(pk)},
			ExclusiveStartKey:         inicio,
		})
		if err != nil {
			return nil, err
		}
		pagina, err := s.lerVinculosDaLista(ctx, out.Items)
		if err != nil {
			return nil, err
		}
		lista = append(lista, pagina...)
		if out.LastEvaluatedKey == nil {
			return lista, nil
		}
		inicio = out.LastEvaluatedKey
	}
}
