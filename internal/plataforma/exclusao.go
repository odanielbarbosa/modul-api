package plataforma

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/trava"
)

// Exclusão definitiva de empresa, em etapas (ExcluirEmpresaUseCase + ExclusaoDeEmpresas do Java): o DELETE só marca
// a empresa INATIVA como EXCLUINDO (sem volta, ninguém dela entra); a rotina (RodarExclusoes) apaga os dados em lotes
// — primeiro os dos outros módulos (as limpezas registradas), depois os da plataforma — e por fim o cadastro.

// LimpezaDeEmpresa apaga um lote dos dados de uma empresa num módulo e diz quantos itens apagou (0 = acabou). Deve
// ser idempotente: a rotina pode ser interrompida e rodar de novo.
type LimpezaDeEmpresa func(ctx context.Context, e tenant.EmpresaID, lote int) (int, error)

type limpezaRegistrada struct {
	nome string
	f    LimpezaDeEmpresa
}

const (
	loteDaExclusao  = 25 // itens por transação
	travaDaExclusao = "plataforma.exclusao-de-empresa"
)

// RegistrarLimpeza põe a limpeza de um módulo na exclusão de empresas (chamar no main, antes de RodarExclusoes).
func (m *Modulo) RegistrarLimpeza(nome string, f LimpezaDeEmpresa) {
	m.limpezas = append(m.limpezas, limpezaRegistrada{nome, f})
}

// excluirEmpresa: só o operador com EMPRESAS_EDITAR; só empresa INATIVA; já em exclusão = nada (204).
func (m *Modulo) excluirEmpresa(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id, err := uuidDoTexto("id", r.PathValue("id"))
	if err != nil {
		return err
	}
	u, err := m.chamadorDoBanco(ctx)
	if err != nil {
		return err
	}
	if !u.Operador() || !contem(u.Acessos, acessoEmpresasEditar) {
		return erros.Novo(erros.AcessoNegado, "PLATAFORMA.EXCLUSAO_ACESSO_NEGADO", "Apenas o operador de plataforma pode excluir empresas.")
	}
	e, existe, err := m.empresas.buscar(ctx, id)
	if err != nil {
		return err
	}
	if !existe {
		return errFluxoNaoEncontrado("EMPRESA_NAO_ENCONTRADA", "Empresa não encontrada: "+id)
	}
	if e.Situacao == EmpresaExcluindo {
		return semConteudo(w)
	}
	if e.Titular() && len(e.Secundarias) > 0 {
		return erros.Novo(erros.RegraDeNegocio, "PLATAFORMA.TITULAR_COM_SECUNDARIAS",
			"Esta empresa é a titular da conta e tem outras empresas ligadas a ela. Exclua as outras empresas antes.")
	}
	if e.Situacao != EmpresaInativa {
		return erros.Novo(erros.RegraDeNegocio, "PLATAFORMA.EMPRESA_NAO_INATIVA",
			"Só é possível excluir empresas INATIVAS. Inative a empresa antes de excluí-la.")
	}
	depois := e
	depois.Situacao = EmpresaExcluindo
	depois.ExclusaoPedidaEm = m.relogio.Agora().UnixMilli()
	if _, err := m.salvarEmpresa(ctx, e, depois); err != nil {
		return err
	}
	slog.InfoContext(ctx, "exclusão definitiva de empresa pedida (continua em segundo plano)", "empresa", id, "usuario", u.ID)
	return semConteudo(w)
}

// RodarExclusoes continua as exclusões pedidas a cada intervalo, até o contexto acabar. Com várias cópias da API, uma
// por vez (trava).
func (m *Modulo) RodarExclusoes(ctx context.Context, travas *trava.Travas, intervalo time.Duration) {
	t := time.NewTicker(intervalo)
	defer t.Stop()
	for {
		if _, err := travas.Executar(ctx, travaDaExclusao, 10*time.Minute, m.ContinuarExclusoes); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "exclusões de empresa não continuadas", "erro", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ContinuarExclusoes apaga, até o fim, cada empresa em EXCLUINDO.
func (m *Modulo) ContinuarExclusoes(ctx context.Context) error {
	todas, err := m.empresas.todas(ctx)
	if err != nil {
		return err
	}
	for _, e := range todas {
		if e.Situacao != EmpresaExcluindo {
			continue
		}
		if err := m.excluirDados(ctx, e); err != nil {
			return err
		}
	}
	return nil
}

func (m *Modulo) excluirDados(ctx context.Context, e Empresa) error {
	id := idDaEmpresa(e.ID)
	apagados := 0
	for _, l := range m.limpezas {
		for {
			n, err := l.f(ctx, id, loteDaExclusao)
			if err != nil {
				return err
			}
			apagados += n
			if n == 0 {
				break
			}
		}
	}
	if err := m.desligarDaConta(ctx, e); err != nil {
		return err
	}
	chaves, err := m.chavesDaEmpresa(ctx, e)
	if err != nil {
		return err
	}
	for inicio := 0; inicio < len(chaves); inicio += loteDaExclusao {
		fim := min(inicio+loteDaExclusao, len(chaves))
		itens := make([]types.TransactWriteItem, 0, fim-inicio)
		for _, k := range chaves[inicio:fim] {
			itens = append(itens, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: k}})
		}
		if _, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens}); err != nil {
			return err
		}
		apagados += len(itens)
	}
	// Por fim o cadastro (e com ele o CNPJ e o domínio, que ficam livres).
	// Empresa sem CNPJ (cadastro do teste grátis que não chegou a informá-lo) não tem o CNPJ# para apagar.
	var finais []types.TransactWriteItem
	if e.Cnpj != "" {
		finais = append(finais, types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela),
			Key: chave(dynamo.Global("CNPJ", e.Cnpj), "META")}})
	}
	finais = append(finais,
		types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chave(dynamo.Global("DOMINIO", e.Dominio), "META")}},
		types.TransactWriteItem{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chaveDaEmpresa(id),
			ConditionExpression:       aws.String("situacao = :s"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":s": texto(EmpresaExcluindo)}}})
	if _, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: finais}); err != nil && indiceRecusado(err) < 0 {
		return err
	}
	slog.InfoContext(ctx, "empresa excluída definitivamente", "empresa", e.ID, "itens", apagados+len(finais))
	return nil
}

// chavesDaEmpresa são os itens da plataforma ligados à empresa, menos o cadastro: os usuários (com o e-mail único),
// os itens da partição da empresa (convite, pedidos) e os apontadores deles (link do convite, pedido pendente).
func (m *Modulo) chavesDaEmpresa(ctx context.Context, e Empresa) ([]map[string]types.AttributeValue, error) {
	id := idDaEmpresa(e.ID)
	var chaves []map[string]types.AttributeValue
	usuarios, err := m.usuarios.daEmpresa(ctx, id)
	if err != nil {
		return nil, err
	}
	for _, u := range usuarios {
		if u.DeOutraEmpresa() {
			continue // o vínculo (MEMBRO#) sai com a partição; a pessoa é de outra empresa
		}
		// Quem nasceu aqui e entrava noutras empresas da conta sai delas também.
		for _, outra := range u.OutrasEmpresas {
			if outra != e.ID {
				chaves = append(chaves, chaveDoVinculo(idDaEmpresa(outra), u.ID))
			}
		}
		chaves = append(chaves, chaveDoUsuario(u.ID))
		if u.Email != "" {
			chaves = append(chaves, chaveDoEmail(u.Email))
		}
		if u.Login != "" {
			chaves = append(chaves, chaveDoLogin(u.Login))
		}
	}
	var inicio map[string]types.AttributeValue
	for {
		out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
			TableName:                 aws.String(m.tabela),
			KeyConditionExpression:    aws.String("PK = :pk"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":pk": texto(dynamo.DaEmpresa(id))},
			ExclusiveStartKey:         inicio, ConsistentRead: aws.Bool(true),
		})
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			var lido struct {
				SK        string `dynamodbav:"SK"`
				TokenHash string `dynamodbav:"tokenHash"`
				Email     string `dynamodbav:"email"`
				Situacao  string `dynamodbav:"situacao"`
			}
			if err := attributevalue.UnmarshalMap(item, &lido); err != nil {
				return nil, err
			}
			switch {
			case lido.SK == "META":
				continue
			case lido.SK == "CONVITE":
				chaves = append(chaves, chaveDoLinkDoConvite(lido.TokenHash))
			case lido.Situacao == situacaoPendente:
				chaves = append(chaves, chaveDoPedidoPendente(lido.Email, e.ID))
			}
			chaves = append(chaves, map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]})
		}
		if out.LastEvaluatedKey == nil {
			return chaves, nil
		}
		inicio = out.LastEvaluatedKey
	}
}

// desligarDaConta tira a empresa em exclusão da conta: da lista de secundárias da titular e da lista de empresas das
// pessoas de outras empresas que tinham vínculo com ela. Pode rodar de novo (DELETE de um conjunto é idempotente).
func (m *Modulo) desligarDaConta(ctx context.Context, e Empresa) error {
	conjunto := &types.AttributeValueMemberSS{Value: []string{e.ID}}
	tirar := func(chave map[string]types.AttributeValue, atributo string) error {
		_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
			TableName: aws.String(m.tabela), Key: chave,
			UpdateExpression:          aws.String("DELETE " + atributo + " :e ADD versao :um"),
			ConditionExpression:       aws.String("attribute_exists(PK)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":e": conjunto, ":um": numero(1)},
		})
		if dynamo.CondicaoFalhou(err) {
			return nil
		}
		return err
	}
	if !e.Titular() {
		if err := tirar(chaveDaEmpresa(idDaEmpresa(e.TitularID)), "secundarias"); err != nil {
			return err
		}
	}
	usuarios, err := m.usuarios.daEmpresa(ctx, idDaEmpresa(e.ID))
	if err != nil {
		return err
	}
	for _, u := range usuarios {
		if u.DeOutraEmpresa() {
			if err := tirar(chaveDoUsuario(u.ID), "outrasEmpresas"); err != nil {
				return err
			}
		}
	}
	return nil
}
