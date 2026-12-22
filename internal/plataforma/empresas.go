package plataforma

import (
	"context"
	"regexp"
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
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/visita"
)

// Situações da empresa (as do Java).
const (
	EmpresaAtiva     = "ATIVA"
	EmpresaInativa   = "INATIVA"
	EmpresaSuspensa  = "SUSPENSA"
	EmpresaExcluindo = "EXCLUINDO"
)

// Empresa é o cliente (tenant).
type Empresa struct {
	ID           string `dynamodbav:"id"`
	RazaoSocial  string `dynamodbav:"razaoSocial"`
	NomeFantasia string `dynamodbav:"nomeFantasia,omitempty"`
	Cnpj         string `dynamodbav:"cnpj"`
	// Telefone (só dígitos, DDD + número) e Endereco: opcionais; vão para o Asaas na assinatura.
	Telefone        string    `dynamodbav:"telefone,omitempty"`
	Endereco        *Endereco `dynamodbav:"endereco,omitempty"`
	Dominio         string    `dynamodbav:"dominio"`
	Situacao        string    `dynamodbav:"situacao"`
	CriadaEm        int64     `dynamodbav:"criadaEm"`
	TermosVersao    string    `dynamodbav:"termosVersao,omitempty"`
	TermosAceitosEm int64     `dynamodbav:"termosAceitosEm,omitempty"`
	// Origem: de qual anúncio ou link a empresa veio (cadastro do site); nil = não se sabe.
	Origem *OrigemDoCadastro `dynamodbav:"origem,omitempty"`
	// PrimeiraOrigem: o link que trouxe a pessoa ao site pela primeira vez, se foi outro dia (cookies de medição, com
	// o aceite). VisitanteID liga o cadastro às visitas dela.
	PrimeiraOrigem *OrigemDoCadastro `dynamodbav:"primeiraOrigem,omitempty"`
	PrimeiroToque  int64             `dynamodbav:"primeiroToqueEm,omitempty"`
	UltimoToque    int64             `dynamodbav:"ultimoToqueEm,omitempty"`
	VisitanteID    string            `dynamodbav:"visitanteId,omitempty"`
	Versao         int64             `dynamodbav:"versao"`
	// ExclusaoPedidaEm: quando o operador pediu a exclusão definitiva (situação EXCLUINDO).
	ExclusaoPedidaEm int64 `dynamodbav:"exclusaoPedidaEm,omitempty"`
	// Logo (opcional): o tipo da imagem guardada no serviço de arquivos e quando ela mudou (ver logo.go).
	LogoTipo         string `dynamodbav:"logoTipo,omitempty"`
	LogoAtualizadoEm int64  `dynamodbav:"logoAtualizadoEm,omitempty"`
	// TitularID: a titular da conta (a empresa que assina o plano); vazio = esta é a titular (de si mesma). Ver
	// multiempresa.go.
	TitularID string `dynamodbav:"titularId,omitempty"`
	// Secundarias: as outras empresas da conta (só na titular). Poucas (o limite do plano): ficam no item.
	Secundarias []string `dynamodbav:"secundarias,stringset,omitempty"`
}

// OrigemDoCadastro é de onde veio quem criou a empresa pelo site: os parâmetros do link (utm_*, gclid do Google e
// fbclid da Meta). Só o operador vê. Nunca recusa o cadastro: texto grande é cortado.
type OrigemDoCadastro struct {
	Fonte    string `json:"fonte,omitempty" dynamodbav:"fonte,omitempty"`
	Midia    string `json:"midia,omitempty" dynamodbav:"midia,omitempty"`
	Campanha string `json:"campanha,omitempty" dynamodbav:"campanha,omitempty"`
	Termo    string `json:"termo,omitempty" dynamodbav:"termo,omitempty"`
	Conteudo string `json:"conteudo,omitempty" dynamodbav:"conteudo,omitempty"`
	Gclid    string `json:"gclid,omitempty" dynamodbav:"gclid,omitempty"`
	Fbclid   string `json:"fbclid,omitempty" dynamodbav:"fbclid,omitempty"`
}

// doToque lê a origem de um toque dos cookies da visita.
func doToque(t *visita.Toque) *OrigemDoCadastro {
	if t == nil {
		return nil
	}
	return (&OrigemDoCadastro{Fonte: t.Fonte, Midia: t.Midia, Campanha: t.Campanha, Termo: t.Termo, Conteudo: t.Conteudo,
		Gclid: t.Gclid, Fbclid: t.Fbclid}).limpa()
}

// comAVisita completa a empresa com o que os cookies da visita dizem. O link desta visita (origem, do pedido) vale mais
// que o último dos cookies.
func (e *Empresa) comAVisita(v visita.Visitante, agora int64) {
	e.VisitanteID = v.ID
	if e.Origem != nil {
		e.UltimoToque = agora
	} else if v.Ultimo != nil {
		e.Origem, e.UltimoToque = doToque(v.Ultimo), v.Ultimo.Em
	}
	if v.Primeiro != nil {
		e.PrimeiraOrigem, e.PrimeiroToque = doToque(v.Primeiro), v.Primeiro.Em
	}
}

const maximoDaOrigem = 255

// limpa corta e apara os textos; sem nada, devolve nil.
func (o *OrigemDoCadastro) limpa() *OrigemDoCadastro {
	if o == nil {
		return nil
	}
	curto := func(s string) string {
		letras := []rune(umaLinha(s))
		return string(letras[:min(len(letras), maximoDaOrigem)])
	}
	c := OrigemDoCadastro{Fonte: curto(o.Fonte), Midia: curto(o.Midia), Campanha: curto(o.Campanha), Termo: curto(o.Termo),
		Conteudo: curto(o.Conteudo), Gclid: curto(o.Gclid), Fbclid: curto(o.Fbclid)}
	if c == (OrigemDoCadastro{}) {
		return nil
	}
	return &c
}

// empresas guarda as empresas na tabela plataforma:
//   - EMPRESA#<id> / META: o cadastro; GSI1 = EMPRESAS, por razão social (a lista do operador);
//   - CNPJ#<cnpj> / META e DOMINIO#<dominio> / META: gravados na mesma transação, garantem CNPJ e domínio únicos.
type empresas struct {
	c      *dynamo.Cliente
	tabela string
}

func chaveDaEmpresa(e tenant.EmpresaID) map[string]types.AttributeValue {
	return chave(dynamo.DaEmpresa(e), "META")
}

// ativa diz se a empresa existe e está ATIVA.
func (s empresas) ativa(ctx context.Context, e tenant.EmpresaID) (bool, error) {
	if !e.Valida() {
		return false, nil
	}
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDaEmpresa(e), ProjectionExpression: aws.String("situacao"),
	})
	if err != nil || out.Item == nil {
		return false, err
	}
	situacao, _ := out.Item["situacao"].(*types.AttributeValueMemberS)
	return situacao != nil && situacao.Value == EmpresaAtiva, nil
}

// posicoesUnicas diz onde ficaram, nos itens de itensParaCriar, as chaves únicas (para achar qual condição recusou
// a transação); semPosicao = o item não entrou (empresa sem CNPJ).
type posicoesUnicas struct{ cnpj, dominio int }

const semPosicao = -100

// deslocadas: as posições quando os itens da empresa entram depois de outros n.
func (p posicoesUnicas) deslocadas(n int) posicoesUnicas {
	if p.cnpj != semPosicao {
		p.cnpj += n
	}
	p.dominio += n
	return p
}

// itensParaCriar são o CNPJ único (só se a empresa tem CNPJ; o cadastro do teste grátis cria sem), o domínio único e
// a empresa, nessa ordem, para entrar numa transação.
func (s empresas) itensParaCriar(e Empresa, id tenant.EmpresaID) ([]types.TransactWriteItem, posicoesUnicas, error) {
	item, err := attributevalue.MarshalMap(e)
	if err != nil {
		return nil, posicoesUnicas{}, err
	}
	for k, v := range chaveDaEmpresa(id) {
		item[k] = v
	}
	_, pk, sk := dynamo.Indice(1)
	item[pk] = texto(dynamo.Global("EMPRESAS"))
	item[sk] = texto(strings.ToLower(e.RazaoSocial) + "#" + e.ID)
	dominio := chave(dynamo.Global("DOMINIO", e.Dominio), "META")
	dominio["empresaId"] = texto(e.ID)
	naoExiste := aws.String("attribute_not_exists(PK)")
	var itens []types.TransactWriteItem
	posicoes := posicoesUnicas{cnpj: semPosicao}
	if e.Cnpj != "" {
		posicoes.cnpj = len(itens)
		itens = append(itens, s.itemDoCnpj(e))
	}
	posicoes.dominio = len(itens)
	itens = append(itens,
		types.TransactWriteItem{Put: &types.Put{TableName: aws.String(s.tabela), Item: dominio, ConditionExpression: naoExiste}},
		types.TransactWriteItem{Put: &types.Put{TableName: aws.String(s.tabela), Item: item, ConditionExpression: naoExiste}})
	return itens, posicoes, nil
}

// itemDoCnpj é o CNPJ#<cnpj> / META da empresa, que só grava se o CNPJ estiver livre.
func (s empresas) itemDoCnpj(e Empresa) types.TransactWriteItem {
	cnpj := chave(dynamo.Global("CNPJ", e.Cnpj), "META")
	cnpj["empresaId"] = texto(e.ID)
	return types.TransactWriteItem{Put: &types.Put{TableName: aws.String(s.tabela), Item: cnpj,
		ConditionExpression: aws.String("attribute_not_exists(PK)")}}
}

// existe diz se a chave única (CNPJ#..., DOMINIO#...) já está em uso.
func (s empresas) existe(ctx context.Context, pk string) (bool, error) {
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chave(pk, "META"), ConsistentRead: aws.Bool(true),
	})
	return err == nil && out.Item != nil, err
}

// dominioLivre é o domínio padrão da razão social (art.com.br), com sufixo numérico em caso de empate
// (art2.com.br...), como no Java.
func (s empresas) dominioLivre(ctx context.Context, razaoSocial string) (string, error) {
	nome := primeiroNome(razaoSocial)
	dominio := nome + ".com.br"
	for sufixo := 2; ; sufixo++ {
		usado, err := s.existe(ctx, dynamo.Global("DOMINIO", dominio))
		if err != nil || !usado {
			return dominio, err
		}
		dominio = nome + strconv.Itoa(sufixo) + ".com.br"
	}
}

var semLetraNemNumero = regexp.MustCompile(`[^A-Za-z0-9]`)

// primeiroNome é a primeira palavra da razão social, minúscula, sem acentos nem símbolos ("Art … Ltda" → "art").
func primeiroNome(razaoSocial string) string {
	for _, palavra := range strings.Fields(razaoSocial) {
		semAcento := strings.Map(func(r rune) rune {
			if unicode.Is(unicode.Mn, r) {
				return -1
			}
			return r
		}, norm.NFD.String(palavra))
		if limpa := strings.ToLower(semLetraNemNumero.ReplaceAllString(semAcento, "")); limpa != "" {
			return limpa
		}
	}
	return "empresa"
}

// SomenteDigitos tira tudo que não é dígito.
func SomenteDigitos(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// CnpjValido confere os 14 dígitos e os dígitos verificadores (só dígitos; repetidos como 000... são inválidos).
func CnpjValido(cnpj string) bool {
	if len(cnpj) != 14 || strings.Count(cnpj, cnpj[:1]) == 14 {
		return false
	}
	digito := func(n int) byte {
		pesos := []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}[13-n:]
		soma := 0
		for i := 0; i < n; i++ {
			soma += int(cnpj[i]-'0') * pesos[i]
		}
		resto := soma % 11
		if resto < 2 {
			return '0'
		}
		return byte('0' + 11 - resto)
	}
	return cnpj[12] == digito(12) && cnpj[13] == digito(13)
}

// formatarCnpj: 12.345.678/0001-95. Sem os 14 dígitos (empresa ainda sem CNPJ), devolve como está.
func formatarCnpj(c string) string {
	if len(c) != 14 {
		return c
	}
	return c[0:2] + "." + c[2:5] + "." + c[5:8] + "/" + c[8:12] + "-" + c[12:14]
}

var (
	errCnpjJaCadastrado = func(cnpj string) error {
		return erros.Novo(erros.RegraDeNegocio, "EMPRESA.CNPJ_JA_CADASTRADO",
			"Já existe uma empresa com o CNPJ "+formatarCnpj(cnpj)+".")
	}
	errCnpjInvalido = func(cnpj string) error {
		return erros.Novo(erros.RegraDeNegocio, "EMPRESA.CNPJ_INVALIDO", "CNPJ inválido: "+cnpj)
	}
)
