package plataforma

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// Multiempresa (a conta do cliente com 1, 2 ou 3 empresas, como no Bom Controle).
//
// Conta: a empresa que assina o plano é a TITULAR (TitularID vazio: titular de si mesma, o caso de toda empresa de
// antes do multiempresa). As outras empresas da conta são SECUNDÁRIAS: apontam para a titular (TitularID), herdam o
// plano e os módulos dela (o módulo de licenças resolve a titular) e não têm assinatura própria. A titular guarda a
// lista das secundárias (poucas: o limite). O limite de empresas é o do plano da titular mais as empresas extras
// licenciadas (módulo licencas, como os pacotes extras da Lia).
//
// Pessoa em várias empresas: o cadastro (USUARIO#<id>) continua com a empresa de ORIGEM (EmpresaID, onde a pessoa
// foi criada) e os acessos de lá. Em cada outra empresa da conta, um item de vínculo na partição dela:
//
//	PK = EMPRESA#<e>   SK = MEMBRO#<usuário>   (acessos e situação naquela empresa; cópia do nome, login e e-mail)
//	GSI1 = EMPRESA#<e>#USUARIOS / <nome>#<id>  (entra na lista de usuários da empresa, junto com os de origem)
//
// e o cadastro lista essas empresas em OutrasEmpresas. Sem vínculo e sem a lista = o caso de antes (uma empresa só):
// nada a migrar. A visão da pessoa numa empresa (projetar) é um Usuario com a EmpresaID, os acessos e a situação de
// lá; o token, a conferência, a lista e as telas de usuário trabalham com essa visão, e salvarUsuario sabe gravar cada
// parte no seu item.

// Atributos e chaves do vínculo.
const (
	prefixoDoMembro = "MEMBRO#"
	tipoDoVinculo   = "MEMBRO"
)

// origemDoMembro é o que a visão de uma pessoa noutra empresa guarda do cadastro de origem, para gravar de volta.
type origemDoMembro struct {
	EmpresaID string
	Acessos   []string
	Situacao  string
	// VinculoCriadoEm: quando a pessoa entrou nesta empresa.
	VinculoCriadoEm int64
}

// vinculo é o item MEMBRO# (a pessoa numa empresa da conta que não é a de origem). Os nomes dos atributos são os do
// Usuario: a lista de usuários da empresa (GSI1) lê os dois do mesmo jeito.
type vinculo struct {
	ID        string   `dynamodbav:"id"`
	Tipo      string   `dynamodbav:"tipo"`
	EmpresaID string   `dynamodbav:"empresaId"`
	OrigemID  string   `dynamodbav:"origemId"`
	Nome      string   `dynamodbav:"nome"`
	Login     string   `dynamodbav:"login,omitempty"`
	Email     string   `dynamodbav:"email"`
	Acessos   []string `dynamodbav:"acessos"`
	Situacao  string   `dynamodbav:"situacao"`
	CriadoEm  int64    `dynamodbav:"criadoEm"`
	Vinculo   string   `dynamodbav:"vinculo"`
}

func chaveDoVinculo(e tenant.EmpresaID, usuarioID string) map[string]types.AttributeValue {
	return chave(dynamo.DaEmpresa(e), prefixoDoMembro+usuarioID)
}

// ehVinculo diz se o item lido da lista de usuários é um vínculo (não o cadastro da pessoa).
func ehVinculo(item map[string]types.AttributeValue) bool {
	sk, ok := item[dynamo.SK].(*types.AttributeValueMemberS)
	return ok && strings.HasPrefix(sk.Value, prefixoDoMembro)
}

// DeOutraEmpresa diz se este Usuario é a visão da pessoa numa empresa que não é a de origem.
func (u Usuario) DeOutraEmpresa() bool { return u.origem != nil }

// OrigemID é a empresa de origem da pessoa (a própria EmpresaID quando não é visão de outra empresa).
func (u Usuario) OrigemID() string {
	if u.origem != nil {
		return u.origem.EmpresaID
	}
	return u.EmpresaID
}

// cadastro devolve o Usuario como o cadastro de origem (desfaz a visão de outra empresa).
func (u Usuario) cadastro() Usuario {
	if u.origem == nil {
		return u
	}
	c := u
	c.EmpresaID, c.Acessos, c.Situacao, c.origem = u.origem.EmpresaID, u.origem.Acessos, u.origem.Situacao, nil
	return c
}

// projetar monta a visão da pessoa na empresa do vínculo: os acessos e a situação de lá. A pessoa inativa na origem
// não entra em nenhuma (o login e a conferência olham o cadastro), mas a visão mostra a situação do vínculo.
func projetar(pessoa Usuario, v vinculo) Usuario {
	p := pessoa.cadastro()
	origem := &origemDoMembro{EmpresaID: p.EmpresaID, Acessos: p.Acessos, Situacao: p.Situacao, VinculoCriadoEm: v.CriadoEm}
	p.EmpresaID, p.Acessos, p.Situacao, p.origem = v.EmpresaID, v.Acessos, v.Situacao, origem
	return p
}

// itemDoVinculo é o item MEMBRO# da visão u (com as cópias do cadastro e o índice da lista de usuários).
func itemDoVinculo(u Usuario, criadoEm int64) (map[string]types.AttributeValue, error) {
	v := vinculo{ID: u.ID, Tipo: u.Tipo, EmpresaID: u.EmpresaID, OrigemID: u.OrigemID(), Nome: u.Nome, Login: u.Login,
		Email: u.Email, Acessos: u.Acessos, Situacao: u.Situacao, CriadoEm: criadoEm, Vinculo: tipoDoVinculo}
	if v.Acessos == nil {
		v.Acessos = []string{}
	}
	item, err := attributevalue.MarshalMap(v)
	if err != nil {
		return nil, err
	}
	for k, valor := range chaveDoVinculo(idDaEmpresa(u.EmpresaID), u.ID) {
		item[k] = valor
	}
	_, pk, sk := dynamo.Indice(1)
	item[pk] = texto(dynamo.DaEmpresa(idDaEmpresa(u.EmpresaID), "USUARIOS"))
	item[sk] = texto(strings.ToLower(u.Nome) + "#" + u.ID)
	return item, nil
}

// buscarVinculo lê o vínculo da pessoa com a empresa. Falso se não existe.
func (s usuarios) buscarVinculo(ctx context.Context, e tenant.EmpresaID, usuarioID string) (vinculo, bool, error) {
	if !e.Valida() {
		return vinculo{}, false, nil
	}
	out, err := s.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(s.tabela), Key: chaveDoVinculo(e, usuarioID), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return vinculo{}, false, err
	}
	var v vinculo
	err = attributevalue.UnmarshalMap(out.Item, &v)
	return v, err == nil, err
}

// naEmpresa é a visão da pessoa na empresa: a de origem = o próprio cadastro; outra = pelo vínculo. Falso = a pessoa
// não é membro dela (o operador não é membro de nenhuma).
func (s usuarios) naEmpresa(ctx context.Context, pessoa Usuario, empresa string) (Usuario, bool, error) {
	pessoa = pessoa.cadastro()
	if pessoa.Operador() || empresa == "" {
		return Usuario{}, false, nil
	}
	if pessoa.EmpresaID == empresa {
		return pessoa, true, nil
	}
	if !slices.Contains(pessoa.OutrasEmpresas, empresa) {
		return Usuario{}, false, nil
	}
	v, existe, err := s.buscarVinculo(ctx, idDaEmpresa(empresa), pessoa.ID)
	if err != nil || !existe {
		return Usuario{}, false, err
	}
	return projetar(pessoa, v), true, nil
}

// naEmpresaOuOrigem: a visão na empresa e ou, se a pessoa não é mais membro dela, o cadastro de origem.
func (m *Modulo) naEmpresaOuOrigem(ctx context.Context, pessoa Usuario, e tenant.EmpresaID) (Usuario, error) {
	if !e.Valida() {
		return pessoa.cadastro(), nil
	}
	visao, ok, err := m.usuarios.naEmpresa(ctx, pessoa, e.String())
	if err != nil || !ok {
		return pessoa.cadastro(), err
	}
	return visao, nil
}

// empresasDaPessoa são as empresas em que a pessoa é membro: a de origem primeiro, depois as outras.
func empresasDaPessoa(pessoa Usuario) []string {
	pessoa = pessoa.cadastro()
	if pessoa.Operador() {
		return nil
	}
	lista := []string{pessoa.EmpresaID}
	for _, e := range pessoa.OutrasEmpresas {
		if e != pessoa.EmpresaID {
			lista = append(lista, e)
		}
	}
	return lista
}

// empresaDoLogin escolhe a empresa em que a pessoa entra: a última usada (se ainda é membro, o vínculo está ativo e a
// empresa também), senão a de origem, senão a primeira outra ativa. Nenhuma ativa = 403 EMPRESA_INATIVA.
func (m *Modulo) empresaDoLogin(ctx context.Context, pessoa Usuario) (Usuario, error) {
	pessoa = pessoa.cadastro()
	if pessoa.Operador() {
		return pessoa, nil
	}
	candidatas := empresasDaPessoa(pessoa)
	if u := pessoa.UltimaEmpresaID; u != "" && slices.Contains(candidatas, u) {
		candidatas = append([]string{u}, candidatas...)
	}
	for _, e := range candidatas {
		visao, ok, err := m.usuarios.naEmpresa(ctx, pessoa, e)
		if err != nil {
			return Usuario{}, err
		}
		if !ok || !visao.Ativo() {
			continue
		}
		ativa, err := m.empresas.ativa(ctx, idDaEmpresa(e))
		if err != nil {
			return Usuario{}, err
		}
		if ativa {
			return visao, nil
		}
	}
	return Usuario{}, errEmpresaInativa
}

// lerVinculosDaLista troca, na lista de usuários de uma empresa (GSI1), cada vínculo pela visão da pessoa naquela
// empresa (o cadastro da pessoa lido de novo: o vínculo só tem a cópia do nome, para a ordem).
func (s usuarios) lerVinculosDaLista(ctx context.Context, itens []map[string]types.AttributeValue) ([]Usuario, error) {
	type linha struct {
		u *Usuario
		v *vinculo
	}
	linhas := make([]linha, 0, len(itens))
	var ids []string
	for _, item := range itens {
		if ehVinculo(item) {
			var v vinculo
			if err := attributevalue.UnmarshalMap(item, &v); err != nil {
				return nil, err
			}
			ids = append(ids, v.ID)
			linhas = append(linhas, linha{v: &v})
			continue
		}
		var u Usuario
		if err := attributevalue.UnmarshalMap(item, &u); err != nil {
			return nil, err
		}
		linhas = append(linhas, linha{u: &u})
	}
	pessoas := map[string]Usuario{}
	if len(ids) > 0 {
		var err error
		if pessoas, err = s.buscarVarios(ctx, ids); err != nil {
			return nil, err
		}
	}
	lista := make([]Usuario, 0, len(linhas))
	for _, l := range linhas {
		if l.u != nil {
			lista = append(lista, *l.u)
		} else if pessoa, ok := pessoas[l.v.ID]; ok {
			lista = append(lista, projetar(pessoa, *l.v))
		}
	}
	return lista, nil
}

// buscarVarios lê os cadastros por id (BatchGetItem, de 100 em 100).
func (s usuarios) buscarVarios(ctx context.Context, ids []string) (map[string]Usuario, error) {
	resultado := map[string]Usuario{}
	for inicio := 0; inicio < len(ids); inicio += 100 {
		fim := min(inicio+100, len(ids))
		chaves := make([]map[string]types.AttributeValue, 0, fim-inicio)
		for _, id := range ids[inicio:fim] {
			chaves = append(chaves, chaveDoUsuario(id))
		}
		pedido := map[string]types.KeysAndAttributes{s.tabela: {Keys: chaves, ConsistentRead: aws.Bool(true)}}
		for len(pedido) > 0 {
			out, err := s.c.API.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: pedido})
			if err != nil {
				return nil, err
			}
			for _, item := range out.Responses[s.tabela] {
				var u Usuario
				if err := attributevalue.UnmarshalMap(item, &u); err != nil {
					return nil, err
				}
				resultado[u.ID] = u
			}
			pedido = out.UnprocessedKeys
		}
	}
	return resultado, nil
}

// itensDasCopias atualiza o nome, o login e o e-mail copiados nos vínculos da pessoa (menos o da empresa pular, que
// é regravado inteiro), quando mudam.
func (s usuarios) itensDasCopias(antes, depois Usuario, pular string) []types.TransactWriteItem {
	if antes.Nome == depois.Nome && antes.Login == depois.Login && antes.Email == depois.Email {
		return nil
	}
	_, _, sk := dynamo.Indice(1)
	var itens []types.TransactWriteItem
	for _, e := range depois.cadastro().OutrasEmpresas {
		if e == pular || e == depois.OrigemID() {
			continue
		}
		itens = append(itens, types.TransactWriteItem{Update: &types.Update{
			TableName: aws.String(s.tabela), Key: chaveDoVinculo(idDaEmpresa(e), depois.ID),
			UpdateExpression:         aws.String("SET nome = :n, login = :l, email = :e, #sk = :sk"),
			ConditionExpression:      aws.String("attribute_exists(PK)"),
			ExpressionAttributeNames: map[string]string{"#sk": sk},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":n": texto(depois.Nome), ":l": texto(depois.Login), ":e": texto(depois.Email),
				":sk": texto(strings.ToLower(depois.Nome) + "#" + depois.ID),
			},
		}})
	}
	return itens
}

// ---- a conta (titular e secundárias) ----

// Titular diz se a empresa é a titular da conta (assina o plano).
func (e Empresa) Titular() bool { return e.TitularID == "" }

// IDDaTitular é a titular da conta da empresa (ela mesma, se é a titular).
func (e Empresa) IDDaTitular() string {
	if e.TitularID != "" {
		return e.TitularID
	}
	return e.ID
}

// conta lê a titular da conta da empresa e todas as empresas dela (a titular primeiro). Empresa inexistente = vazio.
func (m *Modulo) conta(ctx context.Context, empresa string) (Empresa, []Empresa, error) {
	e, existe, err := m.empresas.buscar(ctx, empresa)
	if err != nil || !existe {
		return Empresa{}, nil, err
	}
	titular := e
	if !e.Titular() {
		if titular, existe, err = m.empresas.buscar(ctx, e.TitularID); err != nil || !existe {
			return Empresa{}, nil, err
		}
	}
	todas := []Empresa{titular}
	secundarias, err := m.empresas.buscarVarias(ctx, titular.Secundarias)
	if err != nil {
		return Empresa{}, nil, err
	}
	return titular, append(todas, secundarias...), nil
}

// buscarVarias lê as empresas por id (BatchGetItem; as que não existem ficam de fora), na ordem dos ids.
func (s empresas) buscarVarias(ctx context.Context, ids []string) ([]Empresa, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	lidas := map[string]Empresa{}
	for inicio := 0; inicio < len(ids); inicio += 100 {
		fim := min(inicio+100, len(ids))
		chaves := make([]map[string]types.AttributeValue, 0, fim-inicio)
		for _, id := range ids[inicio:fim] {
			if e := idDaEmpresa(id); e.Valida() {
				chaves = append(chaves, chaveDaEmpresa(e))
			}
		}
		if len(chaves) == 0 {
			continue
		}
		pedido := map[string]types.KeysAndAttributes{s.tabela: {Keys: chaves, ConsistentRead: aws.Bool(true)}}
		for len(pedido) > 0 {
			out, err := s.c.API.BatchGetItem(ctx, &dynamodb.BatchGetItemInput{RequestItems: pedido})
			if err != nil {
				return nil, err
			}
			for _, item := range out.Responses[s.tabela] {
				var e Empresa
				if err := attributevalue.UnmarshalMap(item, &e); err != nil {
					return nil, err
				}
				lidas[e.ID] = e
			}
			pedido = out.UnprocessedKeys
		}
	}
	lista := make([]Empresa, 0, len(lidas))
	for _, id := range ids {
		if e, ok := lidas[id]; ok {
			lista = append(lista, e)
		}
	}
	return lista, nil
}

// Titular devolve a titular da conta da empresa (ela mesma, se é a titular ou não existe), para o módulo de
// licenças: a secundária herda o plano e os módulos da titular.
func (m *Modulo) Titular(ctx context.Context, empresa tenant.EmpresaID) (tenant.EmpresaID, error) {
	if !empresa.Valida() {
		return empresa, nil
	}
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: chaveDaEmpresa(empresa), ProjectionExpression: aws.String("titularId"),
	})
	if err != nil {
		return empresa, err
	}
	if t, ok := out.Item["titularId"].(*types.AttributeValueMemberS); ok && t.Value != "" {
		if titular := idDaEmpresa(t.Value); titular.Valida() {
			return titular, nil
		}
	}
	return empresa, nil
}

// limiteDeEmpresas é quantas empresas a conta pode ter: as do plano da titular mais as empresas extras vigentes
// (licenças que o operador libera, como os pacotes extras da Lia). nil = sem limite (sem o módulo de licenças, nos
// testes da plataforma).
func (m *Modulo) limiteDeEmpresas(ctx context.Context, titular Empresa) (*licencasapi.LimiteDeEmpresas, error) {
	if m.licencas == nil {
		return nil, nil
	}
	limite, err := m.licencas.LimiteDeEmpresas(ctx, idDaEmpresa(titular.ID))
	if err != nil {
		return nil, err
	}
	return &limite, nil
}

// errLimiteDeEmpresas: 422 EMPRESA.LIMITE_DE_EMPRESAS, no tom do saldo esgotado da Lia (o que acabou e como ter mais).
func errLimiteDeEmpresas(limite licencasapi.LimiteDeEmpresas) error {
	quantas := func(n int) string {
		if n == 1 {
			return "1 empresa"
		}
		return strconv.Itoa(n) + " empresas"
	}
	texto := "Seu plano permite " + quantas(limite.Total())
	if limite.Extras > 0 {
		texto = "Sua conta permite " + quantas(limite.Total()) + " (" + strconv.Itoa(limite.DoPlano) + " do plano e " +
			strconv.Itoa(limite.Extras) + " extra"
		if limite.Extras > 1 {
			texto += "s"
		}
		texto += ")"
	}
	return erros.Novo(erros.RegraDeNegocio, "EMPRESA.LIMITE_DE_EMPRESAS",
		texto+". Para adicionar outra, contrate uma empresa extra: fale com a gente.")
}
