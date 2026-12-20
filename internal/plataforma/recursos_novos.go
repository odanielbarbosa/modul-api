package plataforma

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// Recursos novos (módulo que entra no catálogo depois que as contas já existem).
//
// Ninguém concede um acesso que não tem (ACESSO_NAO_CONCEDIVEL): o operador criado no setup e o administrador de uma
// empresa recebem os acessos do catálogo DAQUELE dia. Sem este acerto, o recurso de um módulo novo (Orçamentos e
// Compras, dez/2026) não chega a ninguém: nem o operador nem o administrador conseguem marcá-lo para si ou para os
// outros. Então, ao subir, cada recurso do catálogo ainda não distribuído vai para:
//
//   - o operador da plataforma: os dois acessos (como no setup);
//   - quem administra os usuários de uma empresa (USUARIOS_EDITAR naquela empresa): os dois acessos, se o recurso é
//     dos que o administrador de uma empresa nova recebe.
//
// Depois o recurso fica marcado como distribuído (PK = RECURSOS_DISTRIBUIDOS, SK = <recurso>) e não volta: quem tirar
// o acesso de alguém depois não o vê voltar no próximo deploy.
//
// A primeira vez (nenhuma marca): os recursos de antes já estavam com quem devia (setup e cadastro), e alguém pode
// ter tirado um deles de propósito; só os de recursosDoPrimeiroAcerto são distribuídos, e os outros são só marcados.

const pkDosDistribuidos = "RECURSOS_DISTRIBUIDOS"

// recursosDoPrimeiroAcerto são os que entraram no catálogo depois das contas existentes e nunca foram distribuídos.
var recursosDoPrimeiroAcerto = []string{"ORCAMENTOS", "COMPRAS"}

// DistribuirRecursosNovos dá os acessos dos recursos ainda não distribuídos (ver acima) e devolve quantos cadastros
// mudaram. Pode rodar a cada subida: sem recurso novo, só lê as marcas.
func (m *Modulo) DistribuirRecursosNovos(ctx context.Context) (int, error) {
	marcados, err := m.recursosDistribuidos(ctx)
	if err != nil {
		return 0, err
	}
	var novos, soMarcar []catalogo.Recurso
	for _, r := range catalogo.Recursos() {
		switch {
		case marcados[r.Codigo]:
		case len(marcados) == 0 && !slices.Contains(recursosDoPrimeiroAcerto, r.Codigo):
			soMarcar = append(soMarcar, r)
		default:
			novos = append(novos, r)
		}
	}
	mudaram := 0
	if len(novos) > 0 {
		pessoas, err := m.usuarios.todosOsUsuarios(ctx)
		if err != nil {
			return 0, err
		}
		for _, p := range pessoas {
			n, err := m.darRecursosNovos(ctx, p.ID, novos)
			if err != nil {
				return mudaram, fmt.Errorf("usuário %s: %w", p.ID, err)
			}
			mudaram += n
		}
	}
	for _, r := range append(soMarcar, novos...) {
		if err := m.marcarDistribuido(ctx, r.Codigo); err != nil {
			return mudaram, err
		}
	}
	if len(novos) > 0 {
		codigos := make([]string, len(novos))
		for i, r := range novos {
			codigos[i] = r.Codigo
		}
		slog.InfoContext(ctx, "recursos novos distribuídos", "recursos", codigos, "cadastros", mudaram)
	}
	return mudaram, nil
}

// darRecursosNovos acerta a pessoa: o operador no cadastro; o membro em cada empresa em que administra os usuários.
// Devolve quantas gravações fez.
func (m *Modulo) darRecursosNovos(ctx context.Context, id string, novos []catalogo.Recurso) (int, error) {
	pessoa, existe, err := m.usuarios.buscar(ctx, id)
	if err != nil || !existe {
		return 0, err
	}
	if pessoa.Operador() {
		return m.acertarVisao(ctx, id, "", novos)
	}
	feitas := 0
	for _, e := range empresasDaPessoa(pessoa) {
		n, err := m.acertarVisao(ctx, id, e, novos)
		if err != nil {
			return feitas, err
		}
		feitas += n
	}
	return feitas, nil
}

// acertarVisao grava os acessos que faltam na visão da pessoa na empresa (vazia = o cadastro do operador). Relê a
// cada tentativa: cada gravação sobe a versão do cadastro.
func (m *Modulo) acertarVisao(ctx context.Context, id, empresa string, novos []catalogo.Recurso) (int, error) {
	for tentativa := 0; ; tentativa++ {
		pessoa, existe, err := m.usuarios.buscar(ctx, id)
		if err != nil || !existe {
			return 0, err
		}
		visao := pessoa
		if empresa != "" {
			v, membro, err := m.usuarios.naEmpresa(ctx, pessoa, empresa)
			if err != nil || !membro {
				return 0, err
			}
			visao = v
		}
		faltam := acessosQueFaltam(visao, novos)
		if len(faltam) == 0 {
			return 0, nil
		}
		depois := visao
		depois.Acessos = NormalizarAcessos(append(slices.Clone(visao.Acessos), faltam...))
		_, err = m.salvarUsuario(ctx, visao, depois)
		if errors.Is(err, erros.VersaoDesatualizada) && tentativa < 3 {
			continue
		}
		if err != nil {
			return 0, err
		}
		return 1, nil
	}
}

// acessosQueFaltam: os dos recursos novos que a visão deve ter e não tem.
func acessosQueFaltam(visao Usuario, novos []catalogo.Recurso) []string {
	operador := visao.Operador()
	if !operador && !slices.Contains(visao.Acessos, acessoUsuariosEditar) {
		return nil
	}
	var faltam []string
	for _, r := range novos {
		if !operador && !r.ConcedidoAoAdminDaEmpresa {
			continue
		}
		for _, a := range []string{r.AcessoVisualizar(), r.AcessoEditar()} {
			if !slices.Contains(visao.Acessos, a) {
				faltam = append(faltam, a)
			}
		}
	}
	return faltam
}

// recursosDistribuidos lê as marcas.
func (m *Modulo) recursosDistribuidos(ctx context.Context) (map[string]bool, error) {
	p := dynamodb.NewQueryPaginator(m.c.API, &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": texto(dynamo.Global(pkDosDistribuidos))},
		ConsistentRead:            aws.Bool(true),
	})
	marcados := map[string]bool{}
	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			if sk, ok := item["SK"].(*types.AttributeValueMemberS); ok {
				marcados[sk.Value] = true
			}
		}
	}
	return marcados, nil
}

// marcarDistribuido grava a marca do recurso (já marcado: nada muda).
func (m *Modulo) marcarDistribuido(ctx context.Context, recurso string) error {
	item := chave(dynamo.Global(pkDosDistribuidos), recurso)
	item["distribuidoEm"] = numero(m.relogio.Agora().UnixMilli())
	_, err := m.c.Gravar(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)"),
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}
