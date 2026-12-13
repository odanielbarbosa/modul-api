package licencas

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Empresas extras (multiempresa): a conta pode ter as empresas do plano da titular mais as empresas extras que o
// operador libera, do mesmo jeito que os pacotes extras da Lia (internal/lia, PACOTE#<id>): cada liberação é um item
// na partição da TITULAR, com a quantidade, a validade (sem ela, 12 meses), o valor combinado (nulo = cortesia), a
// observação, quem lançou e quando. Só as vigentes contam no limite. Sem cobrança automática: como o pacote da Lia, a
// liberação é manual (o preço de referência é o PrecoDaEmpresaExtra do plano). Vai para a trilha de auditoria da
// titular (entidade empresa_extra). O operador também REVOGA uma liberação (lançada por engano, combinado desfeito): o
// item fica, marcado com quando, quem e o motivo, para o histórico, e deixa de contar no limite na hora. As empresas
// que a conta já tem continuam; só não dá para criar outra além do limite novo.
//
//	EMPRESA#<titular> / EMPRESA_EXTRA#<id>
const (
	prefixoDaEmpresaExtra   = "EMPRESA_EXTRA#"
	maximoDeEmpresasExtras  = 99
	observacaoMaximaDaExtra = 300
	mesesDeValidadeDaExtra  = 12
)

// empresaExtra é o item EMPRESA_EXTRA#<id>. Valor em centavos (nil = cortesia); ValidoAte AAAA-MM-DD, inclusive.
type empresaExtra struct {
	ID         string  `dynamodbav:"id"`
	Quantidade int     `dynamodbav:"quantidade"`
	ValidoAte  string  `dynamodbav:"validoAte"`
	Valor      *int64  `dynamodbav:"valor,omitempty"`
	Cortesia   bool    `dynamodbav:"cortesia"`
	Observacao *string `dynamodbav:"observacao,omitempty"`
	LancadoPor string  `dynamodbav:"lancadoPor,omitempty"`
	CriadoEm   int64   `dynamodbav:"criadoEm"`
	// RevogadaEm (epoch ms; 0 = não revogada), RevogadaPor e MotivoDaRevogacao: a revogação pelo operador.
	RevogadaEm        int64   `dynamodbav:"revogadaEm,omitempty"`
	RevogadaPor       string  `dynamodbav:"revogadaPor,omitempty"`
	MotivoDaRevogacao *string `dynamodbav:"motivoDaRevogacao,omitempty"`
}

func (x empresaExtra) revogada() bool { return x.RevogadaEm != 0 }

func (x empresaExtra) valeEm(hoje string) bool { return !x.revogada() && x.ValidoAte >= hoje }

// extrasVigentes soma as quantidades das liberações que valem hoje.
func extrasVigentes(lista []empresaExtra, hoje string) int {
	total := 0
	for _, x := range lista {
		if x.valeEm(hoje) {
			total += x.Quantidade
		}
	}
	return total
}

// empresasExtras da titular, da mais nova à mais antiga.
func (s store) empresasExtras(ctx context.Context, titular tenant.EmpresaID) ([]empresaExtra, error) {
	in := &dynamodb.QueryInput{
		TableName:              aws.String(s.tabela),
		KeyConditionExpression: aws.String("PK = :pk AND begins_with(SK, :p)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": texto(dynamo.DaEmpresa(titular)), ":p": texto(prefixoDaEmpresaExtra),
		},
	}
	var lista []empresaExtra
	for {
		out, err := s.c.API.Query(ctx, in)
		if err != nil {
			return nil, err
		}
		for _, item := range out.Items {
			var x empresaExtra
			if err := attributevalue.UnmarshalMap(item, &x); err != nil {
				return nil, err
			}
			lista = append(lista, x)
		}
		if len(out.LastEvaluatedKey) == 0 {
			break
		}
		in.ExclusiveStartKey = out.LastEvaluatedKey
	}
	sort.SliceStable(lista, func(i, j int) bool {
		if lista[i].CriadoEm != lista[j].CriadoEm {
			return lista[i].CriadoEm > lista[j].CriadoEm
		}
		return lista[i].ID > lista[j].ID
	})
	return lista, nil
}

// empresaExtraAuditada são os campos da liberação na trilha.
func empresaExtraAuditada(x empresaExtra) map[string]any {
	campos := map[string]any{"quantidade": x.Quantidade, "validoAte": x.ValidoAte, "cortesia": x.Cortesia}
	if x.Valor != nil {
		campos["valor"] = *x.Valor
	}
	if x.Observacao != nil {
		campos["observacao"] = *x.Observacao
	}
	if x.revogada() {
		campos["revogada"] = true
		if x.MotivoDaRevogacao != nil {
			campos["motivoDaRevogacao"] = *x.MotivoDaRevogacao
		}
	}
	return campos
}

// salvarEmpresaExtra grava a liberação e o registro da trilha numa transação.
func (m *Modulo) salvarEmpresaExtra(ctx context.Context, titular tenant.EmpresaID, x empresaExtra) error {
	item, err := attributevalue.MarshalMap(x)
	if err != nil {
		return err
	}
	for k, v := range chave(dynamo.DaEmpresa(titular), prefixoDaEmpresaExtra+x.ID) {
		item[k] = v
	}
	itens := []types.TransactWriteItem{{Put: &types.Put{
		TableName: aws.String(m.s.tabela), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)"),
	}}}
	trilha, err := m.itensDeAuditoria(m.registro(ctx, titular, "empresa_extra", x.ID, nil, empresaExtraAuditada(x)))
	if err != nil {
		return err
	}
	_, err = m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: append(itens, trilha...)})
	return err
}

// pedidoDeEmpresaExtra é o corpo do POST, nos moldes do LancarPacoteDaLiaCommand.
type pedidoDeEmpresaExtra struct {
	Quantidade *int `json:"quantidade" validate:"required,min=1,max=99" msg:"required:quantidade é obrigatória|min:quantidade deve ser ao menos 1|max:quantidade deve ser no máximo 99"`
	// ValidoAte AAAA-MM-DD; vazio = 12 meses a partir de hoje.
	ValidoAte *string `json:"validoAte"`
	// Valor combinado (em reais); nulo = sem valor.
	Valor      *Centavos `json:"valor"`
	Cortesia   *bool     `json:"cortesia"`
	Observacao *string   `json:"observacao" validate:"omitempty,max=300" msg:"max:observação deve ter no máximo 300 caracteres"`
}

// empresaExtraResposta é a liberação no JSON. Valor nulo = cortesia ou sem valor; vencida = passou da validade.
type empresaExtraResposta struct {
	ID         string    `json:"id"`
	Quantidade int       `json:"quantidade"`
	ValidoAte  string    `json:"validoAte"`
	Valor      *Centavos `json:"valor"`
	Cortesia   bool      `json:"cortesia"`
	Observacao *string   `json:"observacao"`
	CriadoEm   string    `json:"criadoEm"`
	// Vencida: passou da validade. Revogada: o operador revogou (RevogadaEm e MotivoDaRevogacao dizem quando e por quê).
	Vencida           bool    `json:"vencida"`
	Revogada          bool    `json:"revogada"`
	RevogadaEm        *string `json:"revogadaEm"`
	MotivoDaRevogacao *string `json:"motivoDaRevogacao"`
}

func empresaExtraDe(x empresaExtra, hoje string) empresaExtraResposta {
	r := empresaExtraResposta{ID: x.ID, Quantidade: x.Quantidade, ValidoAte: x.ValidoAte, Valor: deCentavos(x.Valor),
		Cortesia: x.Cortesia, Observacao: x.Observacao, CriadoEm: time.UnixMilli(x.CriadoEm).UTC().Format(time.RFC3339),
		Vencida: x.ValidoAte < hoje, Revogada: x.revogada(), MotivoDaRevogacao: x.MotivoDaRevogacao}
	if x.revogada() {
		em := time.UnixMilli(x.RevogadaEm).UTC().Format(time.RFC3339)
		r.RevogadaEm = &em
	}
	return r
}

// empresasExtrasDaConta é o GET: o limite da conta e as liberações.
type empresasExtrasDaConta struct {
	EmpresaID string `json:"empresaId"`
	// TitularID: a titular da conta, onde as extras ficam (igual a empresaId quando ela é a titular).
	TitularID string `json:"titularId"`
	// DoPlano: as empresas do plano da titular; Extras: as extras vigentes; Limite = DoPlano + Extras.
	DoPlano int `json:"doPlano"`
	Extras  int `json:"extras"`
	Limite  int `json:"limite"`
	// PrecoDaEmpresaExtra: o preço de referência do plano da titular; nulo = o plano não vende empresa extra.
	PrecoDaEmpresaExtra *Centavos              `json:"precoDaEmpresaExtra"`
	Liberacoes          []empresaExtraResposta `json:"liberacoes"`
}

// consultarEmpresasExtras: GET /empresas/{empresaId}/empresas-extras — o limite de empresas da conta e as empresas
// extras liberadas, da mais nova à mais antiga (a empresa pode ser a titular ou uma secundária).
func (m *Modulo) consultarEmpresasExtras(w http.ResponseWriter, r *http.Request) error {
	e, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	titular, err := m.titularDe(ctx, e)
	if err != nil {
		return err
	}
	resposta, err := m.empresasExtrasDaConta(ctx, e, titular)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func (m *Modulo) empresasExtrasDaConta(ctx context.Context, e, titular tenant.EmpresaID) (empresasExtrasDaConta, error) {
	limite, err := m.LimiteDeEmpresas(ctx, titular)
	if err != nil {
		return empresasExtrasDaConta{}, err
	}
	lista, err := m.s.empresasExtras(ctx, titular)
	if err != nil {
		return empresasExtrasDaConta{}, err
	}
	resposta := empresasExtrasDaConta{EmpresaID: e.String(), TitularID: titular.String(), DoPlano: limite.DoPlano,
		Extras: limite.Extras, Limite: limite.Total(), Liberacoes: []empresaExtraResposta{}}
	c, _, err := m.s.lerContratacao(ctx, titular, false)
	if err != nil {
		return resposta, err
	}
	if plano, ok, err := m.planoDa(ctx, c); err != nil {
		return resposta, err
	} else if ok {
		resposta.PrecoDaEmpresaExtra = deCentavos(plano.PrecoDaEmpresaExtra)
	}
	hoje := m.hoje()
	for _, x := range lista {
		resposta.Liberacoes = append(resposta.Liberacoes, empresaExtraDe(x, hoje))
	}
	return resposta, nil
}

func errEmpresaExtraInvalida(mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "CONTRATO_LICENCA.EMPRESA_EXTRA_INVALIDA", mensagem)
}

// liberarEmpresasExtras: POST /empresas/{empresaId}/empresas-extras — 201 com a liberação, gravada na titular da conta
// da empresa. Sem validade, vale 12 meses; cortesia não tem valor. Regra quebrada: 422
// CONTRATO_LICENCA.EMPRESA_EXTRA_INVALIDA; empresa inativa: 422 CONTRATO_LICENCA.EMPRESA_INATIVA.
func (m *Modulo) liberarEmpresasExtras(w http.ResponseWriter, r *http.Request) error {
	e, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	var corpo pedidoDeEmpresaExtra
	if err := web.LerJSON(r, &corpo); err != nil {
		return err
	}
	ctx := r.Context()
	titular, err := m.titularDe(ctx, e)
	if err != nil {
		return err
	}
	if err := m.exigirEmpresaAtiva(ctx, titular); err != nil {
		return err
	}
	x, err := m.novaEmpresaExtra(corpo)
	if err != nil {
		return err
	}
	u, _ := auth.UsuarioDoContexto(ctx)
	x.ID, x.LancadoPor, x.CriadoEm = uuid.NewString(), u.ID.String(), m.relogio.Agora().UnixMilli()
	if err := m.salvarEmpresaExtra(ctx, titular, x); err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, empresaExtraDe(x, m.hoje()))
}

// novaEmpresaExtra aplica as regras do pacote da Lia: 1 a 99 empresas, validade a partir de hoje, valor não negativo,
// observação de até 300 caracteres (em branco = nenhuma).
func (m *Modulo) novaEmpresaExtra(p pedidoDeEmpresaExtra) (empresaExtra, error) {
	if p.Quantidade == nil || *p.Quantidade < 1 || *p.Quantidade > maximoDeEmpresasExtras {
		return empresaExtra{}, errEmpresaExtraInvalida("A quantidade de empresas extras vai de 1 a " +
			strconv.Itoa(maximoDeEmpresasExtras) + ".")
	}
	hoje := m.hoje()
	agora, _ := time.ParseInLocation(time.DateOnly, hoje, fuso)
	validoAte := agora.AddDate(0, mesesDeValidadeDaExtra, 0).Format(time.DateOnly)
	if p.ValidoAte != nil && strings.TrimSpace(*p.ValidoAte) != "" {
		t, err := time.Parse(time.DateOnly, strings.TrimSpace(*p.ValidoAte))
		if err != nil {
			return empresaExtra{}, errEmpresaExtraInvalida("A validade deve ser uma data AAAA-MM-DD.")
		}
		validoAte = t.Format(time.DateOnly)
	}
	if validoAte < hoje {
		return empresaExtra{}, errEmpresaExtraInvalida("A validade das empresas extras não pode ser antes de hoje.")
	}
	if p.Valor != nil && *p.Valor < 0 {
		return empresaExtra{}, errEmpresaExtraInvalida("O valor das empresas extras não pode ser negativo.")
	}
	x := empresaExtra{Quantidade: *p.Quantidade, ValidoAte: validoAte, Cortesia: p.Cortesia != nil && *p.Cortesia}
	if p.Observacao != nil && strings.TrimSpace(*p.Observacao) != "" {
		t := strings.TrimSpace(*p.Observacao)
		if utf8.RuneCountInString(t) > observacaoMaximaDaExtra {
			return empresaExtra{}, errEmpresaExtraInvalida("A observação tem no máximo " +
				strconv.Itoa(observacaoMaximaDaExtra) + " caracteres.")
		}
		x.Observacao = &t
	}
	if p.Valor != nil && !x.Cortesia {
		x.Valor = paraCentavos(p.Valor)
	}
	return x, nil
}

// pedidoDeRevogacao é o corpo (opcional) do POST .../revogar.
type pedidoDeRevogacao struct {
	Motivo *string `json:"motivo" validate:"omitempty,max=300" msg:"max:motivo deve ter no máximo 300 caracteres"`
}

var errEmpresaExtraNaoEncontrada = erros.Novo(erros.NaoEncontrado, "CONTRATO_LICENCA.EMPRESA_EXTRA_NAO_ENCONTRADA",
	"Liberação de empresa extra não encontrada.")

// revogarEmpresaExtra: POST /empresas/{empresaId}/empresas-extras/{id}/revogar — 200 com a liberação revogada. Deixa
// de contar no limite na hora; as empresas que a conta já tem continuam. Já revogada: 422
// CONTRATO_LICENCA.EMPRESA_EXTRA_INVALIDA; de outra conta ou inexistente: 404 EMPRESA_EXTRA_NAO_ENCONTRADA.
func (m *Modulo) revogarEmpresaExtra(w http.ResponseWriter, r *http.Request) error {
	e, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return errEmpresaExtraNaoEncontrada
	}
	var corpo pedidoDeRevogacao
	if r.ContentLength != 0 {
		if err := web.LerJSON(r, &corpo); err != nil {
			return err
		}
	}
	ctx := r.Context()
	titular, err := m.titularDe(ctx, e)
	if err != nil {
		return err
	}
	k := chave(dynamo.DaEmpresa(titular), prefixoDaEmpresaExtra+id.String())
	out, err := m.s.c.API.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(m.s.tabela), Key: k, ConsistentRead: aws.Bool(true)})
	if err != nil {
		return err
	}
	if len(out.Item) == 0 {
		return errEmpresaExtraNaoEncontrada
	}
	var antes empresaExtra
	if err := attributevalue.UnmarshalMap(out.Item, &antes); err != nil {
		return err
	}
	if antes.revogada() {
		return errEmpresaExtraInvalida("Esta liberação já foi revogada.")
	}
	depois := antes
	u, _ := auth.UsuarioDoContexto(ctx)
	depois.RevogadaEm, depois.RevogadaPor = m.relogio.Agora().UnixMilli(), u.ID.String()
	valores := map[string]types.AttributeValue{
		":em":  &types.AttributeValueMemberN{Value: strconv.FormatInt(depois.RevogadaEm, 10)},
		":por": texto(depois.RevogadaPor),
	}
	expressao := "SET revogadaEm = :em, revogadaPor = :por"
	if corpo.Motivo != nil && strings.TrimSpace(*corpo.Motivo) != "" {
		t := strings.TrimSpace(*corpo.Motivo)
		if utf8.RuneCountInString(t) > observacaoMaximaDaExtra {
			return errEmpresaExtraInvalida("O motivo tem no máximo " + strconv.Itoa(observacaoMaximaDaExtra) + " caracteres.")
		}
		depois.MotivoDaRevogacao = &t
		valores[":motivo"] = texto(t)
		expressao += ", motivoDaRevogacao = :motivo"
	}
	itens := []types.TransactWriteItem{{Update: &types.Update{
		TableName: aws.String(m.s.tabela), Key: k, UpdateExpression: aws.String(expressao),
		ConditionExpression:       aws.String("attribute_exists(PK) AND attribute_not_exists(revogadaEm)"),
		ExpressionAttributeValues: valores,
	}}}
	trilha, err := m.itensDeAuditoria(m.registro(ctx, titular, "empresa_extra", antes.ID,
		empresaExtraAuditada(antes), empresaExtraAuditada(depois)))
	if err != nil {
		return err
	}
	if _, err := m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: append(itens, trilha...)}); err != nil {
		if indiceRecusado(err) == 0 {
			return errEmpresaExtraInvalida("Esta liberação já foi revogada.")
		}
		return err
	}
	return web.JSON(w, http.StatusOK, empresaExtraDe(depois, m.hoje()))
}
