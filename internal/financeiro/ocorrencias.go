package financeiro

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Ocorrência de uma regra recorrente: cada data em que a regra vence. Enquanto ninguém a lança, aparece projetada na
// leitura, inclusive a vencida, que fica como atrasada até ser paga ou dispensada. Lançar (POST /contas com
// recorrenteId) ou dispensar grava a conta com a data ORIGINAL (Conta.Ocorrencia) e, na mesma transação, a marca
//
//	SK = OCORRENCIA#<data original>#<regra>   a ocorrência já virou conta (contaId)
//
// que a tira das projeções mesmo que o vencimento da conta mude depois para fora do período lido. A conta de antes
// da marca vale pela data de vencimento; ao ser editada, guarda a original e ganha a marca.

func skOcorrencia(data, regra string) string { return "OCORRENCIA#" + data + "#" + regra }

// marcaDaOcorrencia é o item OCORRENCIA#.
type marcaDaOcorrencia struct {
	RegraID string `dynamodbav:"regraId"`
	Data    string `dynamodbav:"data"`
	ContaID string `dynamodbav:"contaId"`
}

func chaveDaOcorrencia(regra, data string) string { return regra + "@" + data }

// ocorrencia é a data original da ocorrência que a conta efetivou; na conta de antes do campo, o vencimento.
func (l Conta) ocorrencia() string {
	if l.Ocorrencia != "" {
		return l.Ocorrencia
	}
	return l.DataVencimento
}

// lembrarOcorrencia guarda na conta editada a data original da ocorrência, se ela ainda não a tem.
func lembrarOcorrencia(atual Conta, novo *Conta) {
	if atual.RecorrenteID != "" {
		novo.Ocorrencia = atual.ocorrencia()
	}
}

// marcarOcorrencia põe na transação a marca da conta que efetiva uma ocorrência. Na conta nova, exige que a
// ocorrência ainda esteja livre; na antiga que acabou de guardar a data, só grava.
func (m *Modulo) marcarOcorrencia(t *transacao, e tenant.EmpresaID, atual *Conta, novo Conta) error {
	if novo.RecorrenteID == "" || novo.Ocorrencia == "" || (atual != nil && atual.Ocorrencia != "") {
		return nil
	}
	item, err := m.item(e, skOcorrencia(novo.Ocorrencia, novo.RecorrenteID),
		marcaDaOcorrencia{RegraID: novo.RecorrenteID, Data: novo.Ocorrencia, ContaID: novo.ID}, nil)
	if err != nil {
		return err
	}
	cond := ""
	if atual == nil {
		cond = naoExiste
	}
	t.gravar(item, cond, nil)
	return nil
}

func erroOcorrenciaJaLancada() error {
	return conflito("OCORRENCIA_JA_LANCADA", "Esta ocorrência da conta recorrente já foi lançada ou dispensada.")
}

func erroOcorrenciaInvalida() error {
	return regra("OCORRENCIA_INVALIDA", "A conta recorrente não vence nesta data.")
}

// inicioDaProjecao é a primeira data em que a regra pode ter ocorrência em aberto: a vigência ou, se for depois, o
// dia 1 do mês em que a regra foi criada (criada hoje com vigência antiga, não inventa meses atrasados).
func inicioDaProjecao(r Recorrente, hoje Data) Data {
	criada := hoje
	if r.CriadoEm > 0 {
		criada = hojeEm(time.UnixMilli(r.CriadoEm))
	}
	inicio := criada.PrimeiroDoMes()
	if v := dataGravada(r.VigenciaInicio); v.Depois(inicio) {
		return v
	}
	return inicio
}

// venceEm diz se a data é mesmo um vencimento da regra, dentro da vigência.
func (r Recorrente) venceEm(data Data) bool {
	if data.Zero() || data.Antes(dataGravada(r.VigenciaInicio)) {
		return false
	}
	if fim := dataGravada(r.VigenciaFim); !fim.Zero() && data.Depois(fim) {
		return false
	}
	return len(datasProjetadas(r, data, data)) == 1
}

// contaDaOcorrencia é a conta que a regra gera na data.
func contaDaOcorrencia(r Recorrente, data Data) Conta {
	return Conta{
		Tipo: r.Tipo, Valor: r.Valor, Descricao: r.Descricao, CategoriaID: r.CategoriaID,
		Categoria: r.Categoria, Situacao: Pendente, DataVencimento: data.String(), CriadoEm: r.CriadoEm,
		RecorrenteID: r.ID, CentroDeCustoID: r.CentroDeCustoID, CentroDeCustoNome: r.CentroDeCustoNome,
		FornecedorOuClienteID: r.FornecedorOuClienteID, FornecedorOuClienteNome: r.FornecedorOuClienteNome,
	}
}

// aceitaRegra diz se as ocorrências da regra passam nos filtros que não dependem da data.
func (f filtro) aceitaRegra(r Recorrente) bool {
	return (f.tipo == "" || r.Tipo == f.tipo) && f.aceitaCentroDeCusto(r.CentroDeCustoID) &&
		(f.fornecedorOuCliente == "" || r.FornecedorOuClienteID == f.fornecedorOuCliente) &&
		(f.categoria == "" || strings.EqualFold(f.categoria, r.Categoria)) &&
		f.contrato == "" && f.formaDePagamento == "" && f.etiqueta == ""
}

// ocorrenciasDasRegras são as ocorrências das regras ativas no período do filtro, lançadas ou não: desde o
// inicioDaProjecao de cada regra até o fim pedido (sem fim: um ano; nunca além do horizonte).
func ocorrenciasDasRegras(regras []Recorrente, f filtro, hoje Data) []Conta {
	inicio, fim := f.inicio, hoje.MaisMeses(12)
	if !f.fim.Zero() {
		fim = f.fim
	}
	if h := horizonteDaProjecao(hoje); fim.Depois(h) {
		fim = h
	}
	// a projeção tem a competência do vencimento: a faixa de competência também limita as datas
	if d, ok := lerData(f.competenciaInicio + "-01"); ok && inicio.Antes(d) {
		inicio = d
	}
	if d, ok := lerData(f.competenciaFim + "-01"); ok && fim.Depois(d.UltimoDoMes()) {
		fim = d.UltimoDoMes()
	}
	var ativas []Recorrente
	for _, r := range regras {
		if r.Ativo && f.aceitaRegra(r) {
			ativas = append(ativas, r)
		}
	}
	sort.Slice(ativas, func(i, j int) bool { return ativas[i].ID < ativas[j].ID })
	var lista []Conta
	for _, r := range ativas {
		de, ate := inicioDaProjecao(r, hoje), fim
		if de.Antes(inicio) {
			de = inicio
		}
		if vf := dataGravada(r.VigenciaFim); !vf.Zero() && ate.Depois(vf) {
			ate = vf
		}
		if de.Depois(ate) {
			continue
		}
		for _, data := range datasProjetadas(r, de, ate) {
			c := contaDaOcorrencia(r, data)
			c.ID, c.projetada = idSintetico(chaveDaOcorrencia(r.ID, data.String())), true
			lista = append(lista, c)
		}
	}
	return lista
}

// semAsLancadas tira as ocorrências que já viraram conta.
func semAsLancadas(ocorrencias []Conta, lancadas map[string]bool) []Conta {
	var livres []Conta
	for _, c := range ocorrencias {
		if !lancadas[chaveDaOcorrencia(c.RecorrenteID, c.DataVencimento)] {
			livres = append(livres, c)
		}
	}
	return livres
}

// faixaDasOcorrencias são a primeira e a última data da lista.
func faixaDasOcorrencias(lista []Conta) (de, ate string) {
	for _, c := range lista {
		if de == "" || c.DataVencimento < de {
			de = c.DataVencimento
		}
		ate = max(ate, c.DataVencimento)
	}
	return de, ate
}

// itensEntre lê os itens <prefixo><data>#... entre as datas, só os que passam na condição (vazia = todos; ela roda no
// banco).
func (m *Modulo) itensEntre(ctx context.Context, e tenant.EmpresaID, prefixo, de, ate, condicao string) ([]map[string]types.AttributeValue, error) {
	in := &dynamodb.QueryInput{
		KeyConditionExpression: aws.String("PK = :pk AND SK BETWEEN :de AND :ate"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(dynamo.DaEmpresa(e)), ":de": s(prefixo + de), ":ate": s(prefixo + ate + "#~"),
		},
		ConsistentRead: aws.Bool(true),
	}
	if condicao != "" {
		in.FilterExpression = aws.String(condicao)
	}
	return m.consultar(ctx, in)
}

// ocorrenciasLancadas lê as ocorrências entre as datas que já viraram conta: pelas marcas e, para as contas de antes
// delas, pelas contas de recorrente com vencimento no período.
func (m *Modulo) ocorrenciasLancadas(ctx context.Context, e tenant.EmpresaID, de, ate string) (map[string]bool, error) {
	itens, err := m.itensEntre(ctx, e, "OCORRENCIA#", de, ate, "")
	if err != nil {
		return nil, err
	}
	var marcas []marcaDaOcorrencia
	if err := attributevalue.UnmarshalListOfMaps(itens, &marcas); err != nil {
		return nil, err
	}
	if itens, err = m.itensEntre(ctx, e, "CONTA#", de, ate, "attribute_exists(recorrenteId)"); err != nil {
		return nil, err
	}
	var contas []Conta
	if err := attributevalue.UnmarshalListOfMaps(itens, &contas); err != nil {
		return nil, err
	}
	return jaLancadas(marcas, contas), nil
}

// jaLancadas são as chaves (regra@data original) das ocorrências com marca ou com conta.
func jaLancadas(marcas []marcaDaOcorrencia, contas []Conta) map[string]bool {
	lancadas := map[string]bool{}
	for _, x := range marcas {
		lancadas[chaveDaOcorrencia(x.RegraID, x.Data)] = true
	}
	for _, c := range contas {
		if c.RecorrenteID != "" {
			lancadas[chaveDaOcorrencia(c.RecorrenteID, c.ocorrencia())] = true
		}
	}
	return lancadas
}

// projetar monta as ocorrências em aberto das regras ativas no período do filtro: as que ninguém lançou nem
// dispensou, vencidas ou por vencer. Só quando o filtro aceita PENDENTE.
func (m *Modulo) projetar(ctx context.Context, e tenant.EmpresaID, f filtro) ([]Conta, error) {
	if f.situacao != "" && f.situacao != Pendente {
		return nil, nil
	}
	regras, err := m.recorrentes(ctx, e)
	if err != nil {
		return nil, err
	}
	ocorrencias := ocorrenciasDasRegras(regras, f, m.hoje())
	if len(ocorrencias) == 0 {
		return nil, nil
	}
	de, ate := faixaDasOcorrencias(ocorrencias)
	lancadas, err := m.ocorrenciasLancadas(ctx, e, de, ate)
	if err != nil {
		return nil, err
	}
	return semAsLancadas(ocorrencias, lancadas), nil
}

// juntarPorVencimento mistura as contas gravadas com as projetadas, as mais antigas primeiro, até o limite.
func juntarPorVencimento(gravadas, projetadas []Conta, limite int) []Conta {
	todas := make([]Conta, 0, len(gravadas)+len(projetadas))
	todas = append(append(todas, gravadas...), projetadas...)
	sort.SliceStable(todas, func(i, j int) bool { return todas[i].DataVencimento < todas[j].DataVencimento })
	return todas[:min(len(todas), limite)]
}

// emAbertoAte são as contas pendentes até a data, com as ocorrências de recorrentes ainda não lançadas, as mais
// antigas primeiro (o aviso e os relatórios por e-mail).
func (m *Modulo) emAbertoAte(ctx context.Context, e tenant.EmpresaID, ate Data, limite int32) ([]Conta, error) {
	gravadas, err := m.pendentesAte(ctx, e, ate, limite)
	if err != nil {
		return nil, err
	}
	projetadas, err := m.projetar(ctx, e, filtro{situacao: Pendente, fim: ate})
	if err != nil {
		return nil, err
	}
	return juntarPorVencimento(gravadas, projetadas, int(limite)), nil
}

// gravarOcorrencia grava a conta que efetiva (ou dispensa) uma ocorrência: 409 se ela já foi lançada, também pela
// conta de antes da marca ou por outra pessoa no mesmo instante (a transação falha, e a nova tentativa acha a marca).
func (m *Modulo) gravarOcorrencia(ctx context.Context, e tenant.EmpresaID, l *Conta) error {
	novos := []Conta{*l}
	err := m.gravarNovos(ctx, e, novos, func(*transacao) error {
		lancadas, err := m.ocorrenciasLancadas(ctx, e, l.Ocorrencia, l.Ocorrencia)
		if err == nil && lancadas[chaveDaOcorrencia(l.RecorrenteID, l.Ocorrencia)] {
			err = erroOcorrenciaJaLancada()
		}
		return err
	})
	*l = novos[0]
	return err
}

type pedidoDeDispensa struct {
	Data Data `json:"data"`
}

func (p *pedidoDeDispensa) camposManuais() []erros.CampoInvalido {
	if p.Data.Zero() {
		return []erros.CampoInvalido{{Campo: "data", Mensagem: "data da ocorrência é obrigatória"}}
	}
	return nil
}

// dispensarOcorrencia tira UMA ocorrência da regra (o mês que não vai ser pago): grava a conta dela já CANCELADO, que
// não entra em total nenhum, e as outras continuam.
func (m *Modulo) dispensarOcorrencia(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeDispensa
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	rec, ok, err := m.recorrente(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroRecorrenteNaoEncontrado(id)
	}
	if !rec.Ativo {
		return regra("RECORRENTE_DESATIVADO", "Esta conta recorrente já foi desativada.")
	}
	hoje := m.hoje()
	if !rec.venceEm(p.Data) || p.Data.Antes(inicioDaProjecao(rec, hoje)) || p.Data.Depois(horizonteDaProjecao(hoje)) {
		return erroOcorrenciaInvalida()
	}
	l := contaDaOcorrencia(rec, p.Data)
	l.ID, l.Situacao, l.Ocorrencia, l.CriadoEm = uuid.NewString(), Cancelado, p.Data.String(), m.agora().UnixMilli()
	if err := m.gravarOcorrencia(ctx, e, &l); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deConta(e, l))
}
