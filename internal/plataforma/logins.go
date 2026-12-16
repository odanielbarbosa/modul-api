package plataforma

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"golang.org/x/text/unicode/norm"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// O usuário (ex.: joao.silva) é o login antigo. Desde 16/12/2026 a pessoa entra pelo E-MAIL, e as telas não mostram
// mais o usuário; ele continua sendo gerado do nome (com número no fim se já existir: joao.silva2) e aceito no login,
// porque é por ele que entra quem ainda não tem e-mail no cadastro.

const (
	prefixoDoLogin      = "LOGIN"
	tamanhoMinimoLogin  = 3
	tamanhoMaximoLogin  = 40
	tentativasDeSufixo  = 500
	loginQuandoSemNome  = "usuario"
	mensagemLoginFormat = "Usuário inválido: use de 3 a 40 letras minúsculas, números, ponto, hífen ou sublinhado, começando por letra ou número."
)

var padraoDoLogin = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,39}$`)

func errLoginEmUso(login string) error {
	return erros.Novo(erros.Conflito, "IDENTIDADE_ACESSO.LOGIN_EM_USO", "O usuário "+login+" já está em uso. Escolha outro.")
}

// NormalizarLogin deixa o usuário minúsculo, sem espaços nas pontas, e confere o formato.
func NormalizarLogin(login string) (string, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	if !padraoDoLogin.MatchString(login) {
		return "", erros.Novo(erros.RegraDeNegocio, "IDENTIDADE_ACESSO.LOGIN_INVALIDO", mensagemLoginFormat)
	}
	return login, nil
}

// semAcento tira os acentos (João → Joao).
func semAcento(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(s) {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// baseDoLogin limpa um texto qualquer para o formato do login: minúsculo, sem acento, palavras separadas por ponto.
func baseDoLogin(texto string) string {
	var palavras []string
	atual := strings.Builder{}
	fechar := func() {
		if atual.Len() > 0 {
			palavras = append(palavras, atual.String())
			atual.Reset()
		}
	}
	for _, r := range strings.ToLower(semAcento(texto)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			atual.WriteRune(r)
		default:
			fechar()
		}
	}
	fechar()
	base := strings.Join(palavras, ".")
	if len(base) > tamanhoMaximoLogin-3 {
		base = strings.TrimRight(base[:tamanhoMaximoLogin-3], ".")
	}
	for len(base) < tamanhoMinimoLogin {
		if base == "" {
			return loginQuandoSemNome
		}
		base += "0"
	}
	return base
}

// SugerirLogin é o login sugerido para um nome: primeiro e último nome (João da Silva → joao.silva). Ignora "da",
// "de", "dos"... no meio.
func SugerirLogin(nome string) string {
	partes := strings.Fields(semAcento(nome))
	if len(partes) > 2 {
		partes = []string{partes[0], partes[len(partes)-1]}
	}
	return baseDoLogin(strings.Join(partes, " "))
}

// loginLivre devolve a base, ou a base com o menor número livre (joao.silva2, joao.silva3...). Livre na leitura: a
// gravação ainda confere (condição no LOGIN#), e quem perder a corrida recebe 409.
func (s usuarios) loginLivre(ctx context.Context, base string, reservados map[string]bool) (string, error) {
	for n := 1; n <= tentativasDeSufixo; n++ {
		candidato := base
		if n > 1 {
			candidato = base + strconv.Itoa(n)
		}
		if reservados[candidato] {
			continue
		}
		_, existe, err := s.buscarPorLogin(ctx, candidato)
		if err != nil {
			return "", err
		}
		if !existe {
			return candidato, nil
		}
	}
	return "", errLoginEmUso(base)
}

// loginDoPedido é o login de uma conta nova: o pedido (normalizado e livre) ou, vazio, o sugerido pelo nome.
func (s usuarios) loginDoPedido(ctx context.Context, pedido, nome string) (string, error) {
	if strings.TrimSpace(pedido) == "" {
		return s.loginLivre(ctx, SugerirLogin(nome), nil)
	}
	login, err := NormalizarLogin(pedido)
	if err != nil {
		return "", err
	}
	if _, existe, err := s.buscarPorLogin(ctx, login); err != nil || existe {
		if err != nil {
			return "", err
		}
		return "", errLoginEmUso(login)
	}
	return login, nil
}

// LoginMigrado é o login que uma conta de antes do login por usuário recebe ("api logins").
type LoginMigrado struct {
	UsuarioID string
	Nome      string
	Email     string
	Login     string
}

// LoginsPendentes lista as contas sem login e o login que cada uma recebe: a parte do e-mail antes do @ (o login de
// hoje, joao@artico.com.br → joao), com número se repetir. Não grava nada.
func LoginsPendentes(ctx context.Context, c *dynamo.Cliente) ([]LoginMigrado, error) {
	us := usuarios{c, c.Tabela(Tabela.Nome)}
	todos, err := us.todosOsUsuarios(ctx)
	if err != nil {
		return nil, err
	}
	// as contas mais antigas ficam com o login sem número
	sort.Slice(todos, func(i, j int) bool {
		if todos[i].CriadoEm != todos[j].CriadoEm {
			return todos[i].CriadoEm < todos[j].CriadoEm
		}
		return todos[i].ID < todos[j].ID
	})
	reservados := map[string]bool{}
	var lista []LoginMigrado
	for _, u := range todos {
		if u.Login != "" {
			continue
		}
		local, _, _ := strings.Cut(u.Email, "@")
		base := baseDoLogin(local)
		if local == "" {
			base = SugerirLogin(u.Nome)
		}
		login, err := us.loginLivre(ctx, base, reservados)
		if err != nil {
			return nil, err
		}
		reservados[login] = true
		lista = append(lista, LoginMigrado{UsuarioID: u.ID, Nome: u.Nome, Email: u.Email, Login: login})
	}
	return lista, nil
}

// AplicarLogins grava o login de cada conta da lista (o usuário e o LOGIN#, numa transação por conta). Não mexe na
// versão do usuário: os tokens continuam valendo. Conta que ganhou login no meio tempo fica como está.
func AplicarLogins(ctx context.Context, c *dynamo.Cliente, lista []LoginMigrado) (int, error) {
	us := usuarios{c, c.Tabela(Tabela.Nome)}
	gravados := 0
	for _, l := range lista {
		_, err := c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
			{Update: &types.Update{
				TableName: aws.String(us.tabela), Key: chaveDoUsuario(l.UsuarioID),
				UpdateExpression:          aws.String("SET login = :l"),
				ConditionExpression:       aws.String("attribute_exists(PK) AND attribute_not_exists(login)"),
				ExpressionAttributeValues: map[string]types.AttributeValue{":l": texto(l.Login)},
			}},
			us.apontador(chaveDoLogin(l.Login), l.UsuarioID),
		}})
		if dynamo.CondicaoFalhou(err) {
			continue
		}
		if err != nil {
			return gravados, fmt.Errorf("login %s: %w", l.Login, err)
		}
		gravados++
	}
	return gravados, nil
}

// todosOsUsuarios varre a tabela atrás dos cadastros (USUARIO#<id> / META). Só para o "api logins": uma vez, poucas
// contas.
func (s usuarios) todosOsUsuarios(ctx context.Context) ([]Usuario, error) {
	p := dynamodb.NewScanPaginator(s.c.API, &dynamodb.ScanInput{
		TableName:                 aws.String(s.tabela),
		FilterExpression:          aws.String("begins_with(PK, :u) AND SK = :meta"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":u": texto(dynamo.Global("USUARIO", "")), ":meta": texto("META")},
		ConsistentRead:            aws.Bool(true),
	})
	var lista []Usuario
	for p.HasMorePages() {
		out, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			var u Usuario
			if err := attributevalue.UnmarshalMap(item, &u); err != nil {
				return nil, err
			}
			lista = append(lista, u)
		}
	}
	return lista, nil
}
