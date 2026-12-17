package contratos

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// Medição (boletim de medição): no contrato que cobra por medição, cada medição registra o que foi executado num
// período (em % do valor atual do contrato ou em reais), com a retenção (caução) do contrato. Aprovada, fica
// congelada e vira UMA conta no Financeiro (a receber do cliente ou a pagar ao fornecedor) com o líquido.
//
// Modelagem (partição da empresa):
//
//	SK = MEDICAO#<contrato>#<id>    a medição (poucas dezenas por contrato; a lista ordena pelo número na leitura)
//	SK = MEDICOES#<contrato>        resumo do contrato: o último número, quantas em rascunho, o total aprovado
//	                                (bruto, em centavos) e o prazo de pagamento lembrado; somado (ADD) na mesma
//	                                transação de cada mudança de medição

// Situações da medição.
const (
	Rascunho  = "RASCUNHO"
	Aprovada  = "APROVADA"
	Cancelada = "CANCELADA"
)

// Como a medição foi informada.
const (
	PorPercentual = "PERCENTUAL"
	PorValor      = "VALOR"
)

// Tipos de alteração no histórico ligados às medições.
const (
	MedicaoAprovada  = "MEDICAO_APROVADA"
	MedicaoCancelada = "MEDICAO_CANCELADA"
)

const (
	// categoriaDasMedicoes é a categoria da conta da medição no Financeiro.
	categoriaDasMedicoes = "Medição"
	// prazoPadraoDaMedicao em dias entre a data da medição e o vencimento da conta.
	prazoPadraoDaMedicao = 30
	maximoPrazoDaMedicao = 365
	entidadeMedicao      = "medicao"
	cemPorCento          = Percentual(1_000_000)
)

// Medicao é o item gravado.
type Medicao struct {
	ID            string `dynamodbav:"id"`
	ContratoID    string `dynamodbav:"contratoId"`
	Numero        int64  `dynamodbav:"numero"`
	PeriodoInicio string `dynamodbav:"periodoInicio"`
	PeriodoFim    string `dynamodbav:"periodoFim"`
	Data          string `dynamodbav:"data"`
	Descricao     string `dynamodbav:"descricao,omitempty"`
	// InformadaPor é PERCENTUAL ou VALOR (o que a pessoa digitou; o outro foi calculado).
	InformadaPor string     `dynamodbav:"informadaPor"`
	Percentual   Percentual `dynamodbav:"percentual"`
	Bruto        Dinheiro   `dynamodbav:"bruto"`
	// RetencaoPercentual é a do contrato quando a medição foi gravada.
	RetencaoPercentual Percentual `dynamodbav:"retencaoPercentual"`
	Retencao           Dinheiro   `dynamodbav:"retencao"`
	Liquido            Dinheiro   `dynamodbav:"liquido"`
	Situacao           string     `dynamodbav:"situacao"`
	PrazoDias          int        `dynamodbav:"prazoDias"`
	// Vencimento da conta (data + prazo), fixado na aprovação.
	Vencimento string `dynamodbav:"vencimento,omitempty"`
	// ContaID é a conta no Financeiro (vazio = aprovada sem o Financeiro).
	ContaID     string `dynamodbav:"contaId,omitempty"`
	AprovadaEm  int64  `dynamodbav:"aprovadaEm,omitempty"`
	AprovadaPor string `dynamodbav:"aprovadaPor,omitempty"`
	CanceladaEm int64  `dynamodbav:"canceladaEm,omitempty"`
	CriadoEm    int64  `dynamodbav:"criadoEm"`
	Versao      int64  `dynamodbav:"versao"`
}

func skMedicao(contrato, id string) string { return "MEDICAO#" + contrato + "#" + id }
func skResumoDasMedicoes(contrato string) string {
	return "MEDICOES#" + contrato
}

// resumoDasMedicoes é o item MEDICOES#<contrato>.
type resumoDasMedicoes struct {
	ContratoID   string `dynamodbav:"contratoId"`
	UltimoNumero int64  `dynamodbav:"ultimoNumero"`
	Rascunhos    int64  `dynamodbav:"rascunhos"`
	// Aprovado é a soma do bruto das medições aprovadas, em centavos.
	Aprovado  int64 `dynamodbav:"aprovado"`
	PrazoDias int   `dynamodbav:"prazoDias"`
}

func (r resumoDasMedicoes) prazo() int {
	if r.UltimoNumero == 0 && r.PrazoDias == 0 {
		return prazoPadraoDaMedicao
	}
	return r.PrazoDias
}

// medicoes é a porta das contas das medições no Financeiro (nil = sem conta: a aprovação só congela).
func (m *Modulo) portaDasMedicoes(ctx context.Context, e tenant.EmpresaID) (financeiroapi.ContasDasMedicoes, error) {
	if m.medicoes == nil {
		return nil, nil
	}
	ok, err := m.temFinanceiro(ctx, e)
	if err != nil || !ok {
		return nil, err
	}
	return m.medicoes, nil
}

func erroMedicaoNaoEncontrada(id string) error {
	return naoEncontrado("MEDICAO_NAO_ENCONTRADA", "Medição "+id+" não existe.")
}

// ---------------------------------------------------------------------------------------------------------------
// Cálculos

// percentualDoValor é quanto o valor é do total, com 4 casas (meio para cima).
func percentualDoValor(valor, total Dinheiro) Percentual {
	if total <= 0 {
		return 0
	}
	num := new(big.Int).Mul(big.NewInt(int64(valor)), big.NewInt(int64(cemPorCento)))
	return Percentual(arredondarMeioParaCima(num, big.NewInt(int64(total))).Int64())
}

// parteDoValor é p% do valor, em centavos (meio para cima).
func parteDoValor(valor Dinheiro, p Percentual) Dinheiro {
	num := new(big.Int).Mul(big.NewInt(int64(valor)), big.NewInt(int64(p)))
	return Dinheiro(arredondarMeioParaCima(num, big.NewInt(int64(cemPorCento))).Int64())
}

// exigirMedivel: contrato aberto, por medição e com valor.
func (c Contrato) exigirMedivel() error {
	if err := c.exigirAberto(); err != nil {
		return err
	}
	if !c.porMedicao() {
		return regra("CONTRATO_POR_PARCELAS", "O contrato "+strconv.FormatInt(c.Numero, 10)+
			" cobra por parcelas. Para registrar medições, mude \"Como cobra\" para Medição.")
	}
	if !c.temValor() {
		return regra("SEM_VALOR", "O contrato "+strconv.FormatInt(c.Numero, 10)+
			" não tem valor: informe o valor antes de medir.")
	}
	return nil
}

// exigirDentroDoContrato: o aprovado mais esta medição não passa do valor atual do contrato.
func exigirDentroDoContrato(c Contrato, aprovado int64, bruto Dinheiro) error {
	total := Dinheiro(aprovado) + bruto
	if total > *c.Valor {
		return regra("MEDICAO_ACIMA_DO_CONTRATO", "Com esta medição, o medido ("+total.reais()+
			") passaria do valor do contrato ("+c.Valor.reais()+"). Reduza a medição ou faça um aditivo de valor antes.")
	}
	return nil
}

// exigirValorDoMedido: no contrato por medição, o valor novo não fica abaixo do que já foi medido e aprovado. Valor
// que não mudou passa (contrato de antes desta regra continua editável).
func exigirValorDoMedido(antes, depois Contrato, aprovado int64) error {
	if !depois.porMedicao() || !depois.temValor() || (antes.temValor() && *antes.Valor == *depois.Valor) ||
		int64(*depois.Valor) >= aprovado {
		return nil
	}
	return regra("VALOR_ABAIXO_DO_MEDIDO", "O contrato já tem "+Dinheiro(aprovado).reais()+" medidos e aprovados: o valor "+
		"não pode ficar em "+depois.Valor.reais()+". Informe um valor a partir do medido ou cancele medições antes.")
}

// conferirMedido aplica exigirValorDoMedido e devolve a conferência para a transação que grava o contrato: nenhuma
// medição foi aprovada depois da leitura.
func (m *Modulo) conferirMedido(ctx context.Context, e tenant.EmpresaID, antes, depois Contrato) (func(*transacao) error, error) {
	nada := func(*transacao) error { return nil }
	if !depois.porMedicao() || !depois.temValor() || (antes.temValor() && *antes.Valor == *depois.Valor) {
		return nada, nil
	}
	resumo, existe, err := m.resumoDasMedicoes(ctx, e, depois.ID)
	if err != nil {
		return nil, err
	}
	if err := exigirValorDoMedido(antes, depois, resumo.Aprovado); err != nil {
		return nil, err
	}
	return func(t *transacao) error {
		cond, valores := naoExiste, map[string]types.AttributeValue(nil)
		if existe {
			cond, valores = "aprovado = :aprovadoLido", map[string]types.AttributeValue{":aprovadoLido": n(resumo.Aprovado)}
		}
		t.conferir(m.chave(e, skResumoDasMedicoes(depois.ID)), cond, valores)
		return nil
	}, nil
}

// juntar soma itens extras numa transação do contrato.
func juntar(extras ...func(*transacao) error) func(*transacao) error {
	return func(t *transacao) error {
		for _, extra := range extras {
			if err := extra(t); err != nil {
				return err
			}
		}
		return nil
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Corpo

type corpoDaMedicao struct {
	PeriodoInicio Data    `json:"periodoInicio"`
	PeriodoFim    Data    `json:"periodoFim"`
	Data          Data    `json:"data"`
	Descricao     *string `json:"descricao" validate:"omitempty,max=1000" msg:"max:descrição deve ter no máximo 1000 caracteres"`
	Percentual    decimal `json:"percentual"`
	Valor         decimal `json:"valor"`
	PrazoDias     *int    `json:"prazoDias" validate:"omitempty,min=0,max=365" msg:"min:prazo de pagamento não pode ser negativo|max:prazo de pagamento deve ser no máximo 365 dias"`
	Versao        *int64  `json:"versao"`
}

func (c *corpoDaMedicao) manuais() []erros.CampoInvalido {
	campos := obrigatoria("periodoInicio", c.PeriodoInicio, "início do período é obrigatório")
	campos = append(campos, obrigatoria("periodoFim", c.PeriodoFim, "fim do período é obrigatório")...)
	return append(campos, obrigatoria("data", c.Data, "data da medição é obrigatória")...)
}

// aplicar confere o corpo e calcula os valores da medição contra o valor atual do contrato.
func (c *corpoDaMedicao) aplicar(contrato Contrato, med *Medicao, prazoLembrado int) error {
	if err := dataAceita(c.PeriodoInicio, c.PeriodoFim, c.Data); err != nil {
		return err
	}
	if c.PeriodoFim.Antes(c.PeriodoInicio) {
		return regra("PERIODO_INVALIDO", "O fim do período não pode ser antes do início.")
	}
	descricao := ""
	if c.Descricao != nil {
		descricao = strings.TrimSpace(*c.Descricao)
	}
	if tamanho(descricao) > tamanhoMaximoDaDescricao {
		return dadosInvalidos("Descrição deve ter no máximo 1000 caracteres.")
	}
	total := *contrato.Valor
	switch {
	case c.Valor.presente && c.Percentual.presente:
		return dadosInvalidos("Informe o percentual executado ou o valor da medição, não os dois.")
	case c.Valor.presente:
		v, err := c.Valor.exato()
		if err != nil {
			return err
		}
		if v <= 0 {
			return dadosInvalidos("O valor da medição deve ser maior que zero.")
		}
		med.InformadaPor, med.Bruto, med.Percentual = PorValor, v, percentualDoValor(v, total)
	case c.Percentual.presente:
		if c.Percentual.casas() > 4 {
			return dadosInvalidos("O percentual executado deve ter no máximo 4 casas decimais.")
		}
		p, _ := c.Percentual.escalado(4)
		if !p.IsInt64() || p.Int64() <= 0 || Percentual(p.Int64()) > cemPorCento {
			return dadosInvalidos("O percentual executado deve ser maior que 0% e no máximo 100%.")
		}
		med.InformadaPor, med.Percentual = PorPercentual, Percentual(p.Int64())
		med.Bruto = parteDoValor(total, med.Percentual)
		if med.Bruto <= 0 {
			return dadosInvalidos("O percentual executado não dá um centavo do valor do contrato.")
		}
	default:
		return dadosInvalidos("Informe o percentual executado ou o valor da medição.")
	}
	med.PeriodoInicio, med.PeriodoFim, med.Data = c.PeriodoInicio.String(), c.PeriodoFim.String(), c.Data.String()
	med.Descricao = descricao
	med.RetencaoPercentual = contrato.Retencao
	med.Retencao = parteDoValor(med.Bruto, contrato.Retencao)
	med.Liquido = med.Bruto - med.Retencao
	med.PrazoDias = prazoLembrado
	if c.PrazoDias != nil {
		med.PrazoDias = *c.PrazoDias
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Persistência

func (m *Modulo) resumoDasMedicoes(ctx context.Context, e tenant.EmpresaID, contrato string) (resumoDasMedicoes, bool, error) {
	var r resumoDasMedicoes
	ok, err := m.obter(ctx, e, skResumoDasMedicoes(contrato), &r)
	return r, ok, err
}

func (m *Modulo) medicoesDoContrato(ctx context.Context, e tenant.EmpresaID, contrato string) ([]Medicao, error) {
	itens, err := m.doTipo(ctx, e, "MEDICAO#"+contrato+"#", false)
	if err != nil {
		return nil, err
	}
	var lista []Medicao
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return nil, err
	}
	sort.Slice(lista, func(i, j int) bool { return lista[i].Numero < lista[j].Numero })
	return lista, nil
}

// medicaoDoCaminho lê {contratoId} e {medicaoId}: o contrato e a medição dele (404 se não existem).
func (m *Modulo) medicaoDoCaminho(r *http.Request) (Contrato, Medicao, error) {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return Contrato{}, Medicao{}, err
	}
	id, err := idDoCaminho(r, "medicaoId")
	if err != nil {
		return Contrato{}, Medicao{}, err
	}
	var med Medicao
	ok, err := m.obter(r.Context(), empresa(r), skMedicao(c.ID, id), &med)
	if err != nil {
		return Contrato{}, Medicao{}, err
	}
	if !ok {
		return Contrato{}, Medicao{}, erroMedicaoNaoEncontrada(id)
	}
	return c, med, nil
}

// exigirSemMedicoes: o contrato que deixa de cobrar por medição não pode ter medição em rascunho nem aprovada.
func (m *Modulo) exigirSemMedicoes(ctx context.Context, e tenant.EmpresaID, c Contrato) error {
	r, _, err := m.resumoDasMedicoes(ctx, e, c.ID)
	if err != nil {
		return err
	}
	if r.Rascunhos > 0 || r.Aprovado > 0 {
		return regra("CONTRATO_COM_MEDICOES", "O contrato "+strconv.FormatInt(c.Numero, 10)+
			" tem medições. Exclua as em rascunho e cancele as aprovadas antes de mudar a forma de cobrar.")
	}
	return nil
}

// gravarMedicao põe a medição na transação, com o controle de versão (anterior nil = nova).
func (m *Modulo) gravarMedicao(ctx context.Context, t *transacao, e tenant.EmpresaID, anterior *Medicao, med Medicao) error {
	item, err := m.item(e, skMedicao(med.ContratoID, med.ID), med, nil)
	if err != nil {
		return err
	}
	if anterior == nil {
		t.gravar(item, naoExiste, nil)
		return m.auditar(ctx, t, e, entidadeMedicao, med.ID, auditoriaapi.Criou, auditoriaapi.Criacao(med.naTrilha()))
	}
	cond, valores := versaoIgual(anterior.Versao)
	t.gravar(item, cond, valores)
	return m.auditar(ctx, t, e, entidadeMedicao, med.ID, auditoriaapi.Alterou,
		auditoriaapi.Diferenca(anterior.naTrilha(), med.naTrilha()))
}

// naTrilha é a medição na trilha de auditoria.
func (med Medicao) naTrilha() map[string]any {
	return map[string]any{
		"contratoId": med.ContratoID, "numero": med.Numero, "periodoInicio": med.PeriodoInicio,
		"periodoFim": med.PeriodoFim, "data": med.Data, "descricao": opcional(med.Descricao),
		"percentual": med.Percentual, "bruto": med.Bruto, "retencao": med.Retencao, "liquido": med.Liquido,
		"situacao": med.Situacao, "prazoDias": med.PrazoDias, "vencimento": opcional(med.Vencimento),
		"contaId": opcional(med.ContaID),
	}
}

// alteracaoDaMedicao é a entrada do histórico do contrato (sem mudança de valor nem de fim).
func (m *Modulo) alteracaoDaMedicao(c Contrato, tipo string, med Medicao, a autor) Alteracao {
	descricao := "Medição " + strconv.FormatInt(med.Numero, 10) + " aprovada: " + med.Bruto.reais()
	if med.Retencao > 0 {
		descricao += " (líquido " + med.Liquido.reais() + ")"
	}
	data := dataGravada(med.Data)
	if tipo == MedicaoCancelada {
		descricao = "Medição " + strconv.FormatInt(med.Numero, 10) + " cancelada: " + med.Bruto.reais()
		data = m.hoje()
	}
	return Alteracao{
		ID: uuid.NewString(), ContratoID: c.ID, Tipo: tipo, Data: data.String(), Descricao: descricao,
		UsuarioID: a.id, UsuarioNome: a.nome, CriadoEm: m.agora().UnixMilli(),
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Resposta

type respostaDaMedicao struct {
	ID                 string     `json:"id"`
	Numero             int64      `json:"numero"`
	PeriodoInicio      Data       `json:"periodoInicio"`
	PeriodoFim         Data       `json:"periodoFim"`
	Data               Data       `json:"data"`
	Descricao          *string    `json:"descricao"`
	InformadaPor       string     `json:"informadaPor"`
	Percentual         Percentual `json:"percentual"`
	ValorBruto         Dinheiro   `json:"valorBruto"`
	RetencaoPercentual Percentual `json:"retencaoPercentual"`
	Retencao           Dinheiro   `json:"retencao"`
	ValorLiquido       Dinheiro   `json:"valorLiquido"`
	Situacao           string     `json:"situacao"`
	PrazoDias          int        `json:"prazoDias"`
	Vencimento         Data       `json:"vencimento"`
	ContaID            *string    `json:"contaId"`
	SituacaoDaConta    *string    `json:"situacaoDaConta"`
	AprovadaEm         *Instante  `json:"aprovadaEm"`
	AprovadaPor        *string    `json:"aprovadaPor"`
	CanceladaEm        *Instante  `json:"canceladaEm"`
	CriadoEm           Instante   `json:"criadoEm"`
	Versao             int64      `json:"versao"`
}

func instanteOuNulo(ms int64) *Instante {
	if ms == 0 {
		return nil
	}
	i := Instante(ms)
	return &i
}

func deMedicao(med Medicao, situacaoDaConta string) respostaDaMedicao {
	return respostaDaMedicao{
		ID: med.ID, Numero: med.Numero, PeriodoInicio: dataGravada(med.PeriodoInicio),
		PeriodoFim: dataGravada(med.PeriodoFim), Data: dataGravada(med.Data), Descricao: nulo(med.Descricao),
		InformadaPor: med.InformadaPor, Percentual: med.Percentual, ValorBruto: med.Bruto,
		RetencaoPercentual: med.RetencaoPercentual, Retencao: med.Retencao, ValorLiquido: med.Liquido,
		Situacao: med.Situacao, PrazoDias: med.PrazoDias, Vencimento: dataGravada(med.Vencimento),
		ContaID: nulo(med.ContaID), SituacaoDaConta: nulo(situacaoDaConta), AprovadaEm: instanteOuNulo(med.AprovadaEm),
		AprovadaPor: nulo(med.AprovadaPor), CanceladaEm: instanteOuNulo(med.CanceladaEm),
		CriadoEm: Instante(med.CriadoEm), Versao: med.Versao,
	}
}

// respostaDoResumo é o cabeçalho do card: o valor atual do contrato, o medido (aprovadas) e o saldo.
type respostaDoResumo struct {
	ValorDoContrato    Dinheiro   `json:"valorDoContrato"`
	MedidoAcumulado    Dinheiro   `json:"medidoAcumulado"`
	PercentualMedido   Percentual `json:"percentualMedido"`
	SaldoAMedir        Dinheiro   `json:"saldoAMedir"`
	RetencaoPercentual Percentual `json:"retencaoPercentual"`
	PrazoDaMedicaoDias int        `json:"prazoDaMedicaoDias"`
	Rascunhos          int64      `json:"rascunhos"`
}

type respostaDasMedicoes struct {
	Resumo respostaDoResumo    `json:"resumo"`
	Itens  []respostaDaMedicao `json:"itens"`
}

func deResumo(c Contrato, r resumoDasMedicoes) respostaDoResumo {
	var valor Dinheiro
	if c.Valor != nil {
		valor = *c.Valor
	}
	return respostaDoResumo{
		ValorDoContrato: valor, MedidoAcumulado: Dinheiro(r.Aprovado), PercentualMedido: percentualDoValor(Dinheiro(r.Aprovado), valor),
		SaldoAMedir: valor - Dinheiro(r.Aprovado), RetencaoPercentual: c.Retencao, PrazoDaMedicaoDias: r.prazo(),
		Rascunhos: r.Rascunhos,
	}
}

// respostaDaMedicaoNoBoletim é a medição com o acumulado (o que o boletim impresso mostra).
type respostaDaMedicaoNoBoletim struct {
	respostaDaMedicao
	// MedidoAntes é a soma do bruto das aprovadas com número menor.
	MedidoAntes Dinheiro `json:"medidoAntes"`
	// MedidoAcumulado é o de antes mais esta (se não está cancelada).
	MedidoAcumulado Dinheiro `json:"medidoAcumulado"`
	ValorDoContrato Dinheiro `json:"valorDoContrato"`
	// Empresa é o cabeçalho do boletim (Minha empresa).
	Empresa respostaDaEmpresa `json:"empresa"`
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP

// situacoesDasContas lê no Financeiro a situação das contas das medições (sem o Financeiro: nenhuma).
func (m *Modulo) situacoesDasContas(ctx context.Context, e tenant.EmpresaID, lista []Medicao) (map[string]string, error) {
	porta, err := m.portaDasMedicoes(ctx, e)
	if err != nil || porta == nil {
		return map[string]string{}, err
	}
	var ids []string
	for _, med := range lista {
		if med.ContaID != "" {
			ids = append(ids, med.ContaID)
		}
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	return porta.SituacoesDasContas(ctx, e, ids)
}

// listarMedicoes: o resumo e as medições do contrato, em ordem de número.
func (m *Modulo) listarMedicoes(w http.ResponseWriter, r *http.Request) error {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	resumo, _, err := m.resumoDasMedicoes(ctx, e, c.ID)
	if err != nil {
		return err
	}
	lista, err := m.medicoesDoContrato(ctx, e, c.ID)
	if err != nil {
		return err
	}
	situacoes, err := m.situacoesDasContas(ctx, e, lista)
	if err != nil {
		return err
	}
	resposta := respostaDasMedicoes{Resumo: deResumo(c, resumo), Itens: make([]respostaDaMedicao, 0, len(lista))}
	for _, med := range lista {
		resposta.Itens = append(resposta.Itens, deMedicao(med, situacoes[med.ContaID]))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// buscarMedicao é a medição com o acumulado (o boletim).
func (m *Modulo) buscarMedicao(w http.ResponseWriter, r *http.Request) error {
	c, med, err := m.medicaoDoCaminho(r)
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	lista, err := m.medicoesDoContrato(ctx, e, c.ID)
	if err != nil {
		return err
	}
	situacoes, err := m.situacoesDasContas(ctx, e, []Medicao{med})
	if err != nil {
		return err
	}
	resposta := respostaDaMedicaoNoBoletim{respostaDaMedicao: deMedicao(med, situacoes[med.ContaID])}
	for _, outra := range lista {
		if outra.Situacao == Aprovada && outra.Numero < med.Numero {
			resposta.MedidoAntes += outra.Bruto
		}
	}
	resposta.MedidoAcumulado = resposta.MedidoAntes
	if med.Situacao != Cancelada {
		resposta.MedidoAcumulado += med.Bruto
	}
	if c.Valor != nil {
		resposta.ValorDoContrato = *c.Valor
	}
	if resposta.Empresa, err = m.empresaDoBoletim(ctx, e); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// criarMedicao grava a medição em rascunho com o próximo número do contrato (201).
func (m *Modulo) criarMedicao(w http.ResponseWriter, r *http.Request) error {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return err
	}
	var corpo corpoDaMedicao
	if err := lerCorpo(r, &corpo, false, corpo.manuais); err != nil {
		return err
	}
	if err := c.exigirMedivel(); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	for tentativa := 1; ; tentativa++ {
		resumo, temResumo, err := m.resumoDasMedicoes(ctx, e, c.ID)
		if err != nil {
			return err
		}
		med := Medicao{ID: uuid.NewString(), ContratoID: c.ID, Situacao: Rascunho, CriadoEm: m.agora().UnixMilli()}
		if err := corpo.aplicar(c, &med, resumo.prazo()); err != nil {
			return err
		}
		if err := exigirDentroDoContrato(c, resumo.Aprovado, med.Bruto); err != nil {
			return err
		}
		med.Numero = resumo.UltimoNumero + 1
		t := m.novaTransacao()
		cond := naoExiste
		valores := map[string]types.AttributeValue{
			":novo": n(med.Numero), ":prazo": n(int64(med.PrazoDias)), ":contrato": s(c.ID), ":um": n(1), ":zero": n(0),
		}
		if temResumo {
			cond = "ultimoNumero = :anterior"
			valores[":anterior"] = n(resumo.UltimoNumero)
		}
		t.atualizar(m.chave(e, skResumoDasMedicoes(c.ID)),
			"SET ultimoNumero = :novo, prazoDias = :prazo, contratoId = :contrato ADD rascunhos :um, aprovado :zero",
			cond, valores)
		// o contrato não pode ter sido excluído no meio
		t.conferir(m.chave(e, skContrato(c.ID)), existe, nil)
		if err := m.gravarMedicao(ctx, t, e, nil, med); err != nil {
			return err
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			continue
		}
		if err != nil {
			return err
		}
		w.Header().Set("Location", raiz+"/"+c.ID+"/medicoes/"+med.ID)
		return web.JSON(w, http.StatusCreated, deMedicao(med, ""))
	}
}

// exigirRascunho: só a medição em rascunho muda ou sai.
func (med Medicao) exigirRascunho() error {
	if med.Situacao != Rascunho {
		return regra("MEDICAO_NAO_EDITAVEL", "A medição "+strconv.FormatInt(med.Numero, 10)+
			" não está em rascunho: só o rascunho pode ser alterado ou excluído.")
	}
	return nil
}

// editarMedicao troca os dados do rascunho.
func (m *Modulo) editarMedicao(w http.ResponseWriter, r *http.Request) error {
	c, antes, err := m.medicaoDoCaminho(r)
	if err != nil {
		return err
	}
	var corpo corpoDaMedicao
	if err := lerCorpo(r, &corpo, false, corpo.manuais); err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, antes.Versao); err != nil {
		return err
	}
	if err := antes.exigirRascunho(); err != nil {
		return err
	}
	if err := c.exigirMedivel(); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	resumo, _, err := m.resumoDasMedicoes(ctx, e, c.ID)
	if err != nil {
		return err
	}
	depois := antes
	if err := corpo.aplicar(c, &depois, antes.PrazoDias); err != nil {
		return err
	}
	if err := exigirDentroDoContrato(c, resumo.Aprovado, depois.Bruto); err != nil {
		return err
	}
	depois.Versao = antes.Versao + 1
	t := m.novaTransacao()
	if err := m.gravarMedicao(ctx, t, e, &antes, depois); err != nil {
		return err
	}
	t.atualizar(m.chave(e, skResumoDasMedicoes(c.ID)), "SET prazoDias = :prazo", existe,
		map[string]types.AttributeValue{":prazo": n(int64(depois.PrazoDias))})
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deMedicao(depois, ""))
}

// excluirMedicao apaga o rascunho (204).
func (m *Modulo) excluirMedicao(w http.ResponseWriter, r *http.Request) error {
	c, med, err := m.medicaoDoCaminho(r)
	if err != nil {
		return err
	}
	if err := med.exigirRascunho(); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	t := m.novaTransacao()
	cond, valores := versaoIgual(med.Versao)
	t.excluirSe(m.chave(e, skMedicao(c.ID, med.ID)), cond, valores)
	t.atualizar(m.chave(e, skResumoDasMedicoes(c.ID)), "ADD rascunhos :menos", existe,
		map[string]types.AttributeValue{":menos": n(-1)})
	if err := m.auditar(ctx, t, e, entidadeMedicao, med.ID, auditoriaapi.Excluiu,
		auditoriaapi.Exclusao(med.naTrilha())); err != nil {
		return err
	}
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type corpoDaAprovacao struct {
	// Tipo da conta (RECEITA ou DESPESA) para o contrato que não é com cliente nem com fornecedor.
	Tipo   *string `json:"tipo"`
	Versao *int64  `json:"versao"`
}

// aprovarMedicao congela a medição e, com o Financeiro, lança a conta do líquido (vencimento = data + prazo). As
// aprovações do mesmo contrato passam uma de cada vez (trava), para o acumulado não passar do valor. Aprovar de novo
// a aprovada devolve como está (a conta é a mesma: o id dela sai da medição).
func (m *Modulo) aprovarMedicao(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDaAprovacao
	if err := lerCorpo(r, &corpo, true, nil); err != nil {
		return err
	}
	c, med, soltar, err := m.medicaoTravada(r)
	if err != nil {
		return err
	}
	defer soltar()
	ctx, e := r.Context(), empresa(r)
	if med.Situacao == Aprovada {
		return m.responderMedicao(ctx, w, e, med)
	}
	if err := exigirVersao(corpo.Versao, med.Versao); err != nil {
		return err
	}
	if err := med.exigirRascunho(); err != nil {
		return err
	}
	if err := c.exigirMedivel(); err != nil {
		return err
	}
	resumo, _, err := m.resumoDasMedicoes(ctx, e, c.ID)
	if err != nil {
		return err
	}
	if err := exigirDentroDoContrato(c, resumo.Aprovado, med.Bruto); err != nil {
		return err
	}
	depois := med
	depois.Vencimento = dataGravada(med.Data).MaisDias(med.PrazoDias).String()
	porta, err := m.portaDasMedicoes(ctx, e)
	if err != nil {
		return err
	}
	if porta != nil && med.Liquido > 0 {
		receita, err := receitaDoContrato(c.Tipo, corpo.Tipo)
		if err != nil {
			return err
		}
		depois.ContaID, err = porta.LancarContaDaMedicao(ctx, e, financeiroapi.ContaDaMedicao{
			MedicaoID: med.ID, ContratoID: c.ID, Receita: receita,
			Descricao: "Medição " + strconv.FormatInt(med.Numero, 10) + " — " + c.Titulo, Categoria: categoriaDasMedicoes,
			CentroDeCustoID: c.CentroDeCustoID, ParteNome: c.ParteNome, ParteDocumento: c.ParteDocumento,
			Vencimento: depois.Vencimento, Centavos: int64(med.Liquido),
		})
		if err != nil {
			return err
		}
	}
	a, err := m.autor(ctx, usuarioDaRequisicao(r))
	if err != nil {
		return err
	}
	depois.Situacao, depois.AprovadaEm, depois.AprovadaPor = Aprovada, m.agora().UnixMilli(), a.nome
	depois.Versao = med.Versao + 1
	t := m.novaTransacao()
	if err := m.gravarMedicao(ctx, t, e, &med, depois); err != nil {
		return err
	}
	t.atualizar(m.chave(e, skResumoDasMedicoes(c.ID)), "ADD aprovado :bruto, rascunhos :menos", "aprovado = :lido",
		map[string]types.AttributeValue{":bruto": n(int64(med.Bruto)), ":menos": n(-1), ":lido": n(resumo.Aprovado)})
	// o valor do contrato ainda é o que foi conferido (um aditivo ou a edição pode ter reduzido no meio)
	cond, valores := versaoIgual(c.Versao)
	t.conferir(m.chave(e, skContrato(c.ID)), cond, valores)
	if err := m.gravarAlteracao(ctx, e, m.alteracaoDaMedicao(c, MedicaoAprovada, depois, a))(t); err != nil {
		return err
	}
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	return m.responderMedicao(ctx, w, e, depois)
}

type corpoDoCancelamento struct {
	Versao *int64 `json:"versao"`
}

// cancelarMedicao desfaz a aprovação: cancela a conta no Financeiro se ainda está pendente (paga → 422
// CONTRATOS.MEDICAO_PAGA) e tira a medição do acumulado. Cancelar a cancelada devolve como está.
func (m *Modulo) cancelarMedicao(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoCancelamento
	if err := lerCorpo(r, &corpo, true, nil); err != nil {
		return err
	}
	c, med, soltar, err := m.medicaoTravada(r)
	if err != nil {
		return err
	}
	defer soltar()
	ctx, e := r.Context(), empresa(r)
	if med.Situacao == Cancelada {
		return m.responderMedicao(ctx, w, e, med)
	}
	if err := exigirVersao(corpo.Versao, med.Versao); err != nil {
		return err
	}
	if med.Situacao != Aprovada {
		return regra("MEDICAO_NAO_APROVADA", "A medição "+strconv.FormatInt(med.Numero, 10)+
			" ainda está em rascunho: para desistir dela, exclua.")
	}
	if med.ContaID != "" && m.medicoes != nil {
		paga, err := m.medicoes.CancelarContaDaMedicao(ctx, e, med.ContaID)
		if err != nil {
			return err
		}
		if paga {
			return regra("MEDICAO_PAGA", "A conta da medição "+strconv.FormatInt(med.Numero, 10)+
				" já foi paga no Financeiro, então a medição não pode mais ser cancelada. Para corrigir o valor, "+
				"registre a diferença na próxima medição.")
		}
	}
	a, err := m.autor(ctx, usuarioDaRequisicao(r))
	if err != nil {
		return err
	}
	depois := med
	depois.Situacao, depois.CanceladaEm, depois.Versao = Cancelada, m.agora().UnixMilli(), med.Versao+1
	t := m.novaTransacao()
	if err := m.gravarMedicao(ctx, t, e, &med, depois); err != nil {
		return err
	}
	t.atualizar(m.chave(e, skResumoDasMedicoes(c.ID)), "ADD aprovado :menos", existe,
		map[string]types.AttributeValue{":menos": n(-int64(med.Bruto))})
	if err := m.gravarAlteracao(ctx, e, m.alteracaoDaMedicao(c, MedicaoCancelada, depois, a))(t); err != nil {
		return err
	}
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	return m.responderMedicao(ctx, w, e, depois)
}

// excluirSe apaga o item com uma condição que usa valores.
func (t *transacao) excluirSe(chave map[string]types.AttributeValue, condicao string, valores map[string]types.AttributeValue) {
	t.itens = append(t.itens, types.TransactWriteItem{Delete: &types.Delete{
		TableName: &t.tabela, Key: chave, ConditionExpression: &condicao, ExpressionAttributeValues: valores,
	}})
}

// medicaoTravada pega a trava das medições do contrato e lê o contrato e a medição já com ela.
func (m *Modulo) medicaoTravada(r *http.Request) (Contrato, Medicao, func(), error) {
	contrato, err := idDoCaminho(r, "contratoId")
	if err != nil {
		return Contrato{}, Medicao{}, nil, err
	}
	if _, err := idDoCaminho(r, "medicaoId"); err != nil {
		return Contrato{}, Medicao{}, nil, err
	}
	soltar, err := m.travar(r.Context(), fmt.Sprintf("contratos.medicoes#%s#%s", empresa(r), contrato))
	if err != nil {
		return Contrato{}, Medicao{}, nil, err
	}
	c, med, err := m.medicaoDoCaminho(r)
	if err != nil {
		soltar()
		return Contrato{}, Medicao{}, nil, err
	}
	return c, med, soltar, nil
}

func (m *Modulo) responderMedicao(ctx context.Context, w http.ResponseWriter, e tenant.EmpresaID, med Medicao) error {
	situacoes, err := m.situacoesDasContas(ctx, e, []Medicao{med})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deMedicao(med, situacoes[med.ContaID]))
}
