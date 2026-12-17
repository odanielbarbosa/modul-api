package financeiro

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Situações da conta.
const (
	Pendente  = "PENDENTE"
	Pago      = "PAGO"
	Cancelado = "CANCELADO"
)

// Conta é uma conta a pagar ou a receber. Guarda o id e uma cópia do nome da categoria, do centro de custo e do
// fornecedor ou cliente (a lista mostra os nomes sem buscar nada); renomear troca as cópias pela fila.
type Conta struct {
	ID                      string   `dynamodbav:"id"`
	Numero                  int64    `dynamodbav:"numero"`
	Tipo                    string   `dynamodbav:"tipo"`
	Valor                   Dinheiro `dynamodbav:"valor"`
	Descricao               string   `dynamodbav:"descricao"`
	CategoriaID             string   `dynamodbav:"categoriaId"`
	Categoria               string   `dynamodbav:"categoria"`
	Situacao                string   `dynamodbav:"situacao"`
	DataVencimento          string   `dynamodbav:"dataVencimento"`
	DataPagamento           string   `dynamodbav:"dataPagamento,omitempty"`
	CriadoEm                int64    `dynamodbav:"criadoEm"`
	RecorrenteID            string   `dynamodbav:"recorrenteId,omitempty"`
	CentroDeCustoID         string   `dynamodbav:"centroDeCustoId,omitempty"`
	CentroDeCustoNome       string   `dynamodbav:"centroDeCustoNome,omitempty"`
	FornecedorOuClienteID   string   `dynamodbav:"fornecedorOuClienteId,omitempty"`
	FornecedorOuClienteNome string   `dynamodbav:"fornecedorOuClienteNome,omitempty"`
	ParcelamentoID          string   `dynamodbav:"parcelamentoId,omitempty"`
	Parcela                 int      `dynamodbav:"parcela,omitempty"`
	Parcelas                int      `dynamodbav:"parcelas,omitempty"`
	QuantidadeDeAnexos      int64    `dynamodbav:"quantidadeDeAnexos"`
	// ContratoID é o contrato (Contratos) que gerou a conta; vazio = lançada à mão.
	ContratoID string `dynamodbav:"contratoId,omitempty"`
	// EntradaEstoqueID é a entrada de material (Estoque) que gerou a conta; vazio = não veio do estoque.
	EntradaEstoqueID string `dynamodbav:"entradaEstoqueId,omitempty"`
	// ContaBancariaID é o caixa ou banco de onde saiu (despesa) ou onde entrou (receita) o dinheiro, informado ao
	// pagar; vazio = não informado (não mexe em saldo nenhum).
	ContaBancariaID string `dynamodbav:"contaBancariaId,omitempty"`
	// Competencia é o mês de competência ("2026-12"); vazio = o mês do vencimento (complementos.go).
	Competencia string `dynamodbav:"competencia,omitempty"`
	// Desconto e Acrescimo (juros, multa) ajustam o Valor (o bruto): o líquido entra nos totais.
	Desconto  Dinheiro `dynamodbav:"desconto,omitempty"`
	Acrescimo Dinheiro `dynamodbav:"acrescimo,omitempty"`
	// FormaDePagamento é PIX, BOLETO...; vazio = não informada.
	FormaDePagamento string   `dynamodbav:"formaDePagamento,omitempty"`
	Etiquetas        []string `dynamodbav:"etiquetas,omitempty"`
	// Cartão de crédito (cartoes.go): CartaoID na compra; FaturaDe na conta da fatura; Fatura ("AAAA-MM") nas duas.
	CartaoID string `dynamodbav:"cartaoId,omitempty"`
	FaturaDe string `dynamodbav:"faturaDe,omitempty"`
	Fatura   string `dynamodbav:"fatura,omitempty"`
	// Rateio entre centros de custo (rateio.go); vazio = a conta inteira no CentroDeCustoID.
	Rateio []ParteDoRateio `dynamodbav:"rateio,omitempty"`
	// SemRegua: a conta a receber desligou a régua de cobrança (regua.go).
	SemRegua bool  `dynamodbav:"semRegua,omitempty"`
	Versao   int64 `dynamodbav:"versao"`
	// Ocorrencia é a data original da ocorrência da regra (RecorrenteID) que a conta efetivou; o vencimento pode
	// mudar depois. Vazia na conta de antes do campo: vale o vencimento (ocorrencias.go).
	Ocorrencia string `dynamodbav:"ocorrencia,omitempty"`
	// AntesDaBaixa é o que a baixa pode ter trocado, para o estorno devolver (estorno.go); só na conta paga.
	AntesDaBaixa *Baixa `dynamodbav:"antesDaBaixa,omitempty"`

	// projetada = ocorrência em aberto de uma regra recorrente, montada na leitura (não existe no banco).
	projetada bool
}

func skConta(vencimento, id string) string { return "CONTA#" + vencimento + "#" + id }
func skPonteiro(id string) string          { return "CONTAID#" + id }
func skParcelamento(id string) string      { return "PARCELAMENTO#" + id }

const skSequencia = "SEQ#CONTA"

func pkPendentes(e tenant.EmpresaID) string { return dynamo.DaEmpresa(e, "PENDENTE") }

// ponteiro diz onde está a conta (a SK tem o vencimento, que o front não manda).
type ponteiro struct {
	Onde string `dynamodbav:"onde"`
}

func erroContaNaoEncontrada(id string) error {
	return naoEncontrado("CONTA_NAO_ENCONTRADA", "Lançamento não encontrado: "+id)
}

func situacaoDaConta(texto string) (string, error) {
	switch t := strings.ToUpper(strings.TrimSpace(texto)); t {
	case Pendente, Pago, Cancelado:
		return t, nil
	}
	return "", dadosInvalidos("Situação inválida. Use PENDENTE, PAGO ou CANCELADO.")
}

// idJSON é um UUID no corpo; inválido → 400 (como o Jackson).
type idJSON string

func (i *idJSON) UnmarshalJSON(b []byte) error {
	var texto string
	if err := json.Unmarshal(b, &texto); err != nil {
		return err
	}
	id, err := uuid.Parse(texto)
	if err != nil || len(texto) != 36 {
		return fmt.Errorf("uuid inválido: %q", texto)
	}
	*i = idJSON(id.String())
	return nil
}

func (i *idJSON) texto() string {
	if i == nil {
		return ""
	}
	return string(*i)
}

// ---------------------------------------------------------------------------------------------------------------
// Store

func (m *Modulo) conta(ctx context.Context, e tenant.EmpresaID, id string) (Conta, bool, error) {
	var p ponteiro
	ok, err := m.obter(ctx, e, skPonteiro(id), &p)
	if err != nil || !ok {
		return Conta{}, false, err
	}
	var l Conta
	ok, err = m.obter(ctx, e, p.Onde, &l)
	return l, ok, err
}

// indicesDaConta são os atributos dos GSIs: centro de custo (1), fornecedor ou cliente (2), pendentes por vencimento
// (3, só os PENDENTE) e categoria (4). Atributo vazio não é gravado (índice esparso).
func indicesDaConta(e tenant.EmpresaID, sk string, l Conta) map[string]string {
	x := map[string]string{}
	por := func(i int, pk, skDoIndice string) {
		_, a, b := dynamo.Indice(i)
		x[a], x[b] = pk, skDoIndice
	}
	if l.CentroDeCustoID != "" {
		por(1, pkPorCentroDeCusto(e, l.CentroDeCustoID), sk)
	}
	if l.FornecedorOuClienteID != "" {
		por(2, pkPorFornecedorOuCliente(e, l.FornecedorOuClienteID), sk)
	}
	if l.Situacao == Pendente {
		por(3, pkPendentes(e), l.DataVencimento+"#"+fmt.Sprintf("%012d", l.Numero)+"#"+l.ID)
	}
	por(4, pkPorCategoria(e, l.CategoriaID), sk)
	return x
}

// trocarConta põe na transação a gravação da conta (nova, ou a atual virando a nova), o ponteiro, os totais dos resumos
// e o registro da trilha de auditoria (CRIOU ou ALTEROU). A condição sobre o atual inclui a quantidade de anexos, que
// muda sem subir a versão.
func (m *Modulo) trocarConta(ctx context.Context, t *transacao, e tenant.EmpresaID, atual *Conta, novo Conta) error {
	sk := skConta(novo.DataVencimento, novo.ID)
	item, err := m.item(e, sk, novo, indicesDaConta(e, sk, novo))
	if err != nil {
		return err
	}
	d := deltas{}
	if atual == nil {
		t.gravar(item, naoExiste, nil)
		p, err := m.item(e, skPonteiro(novo.ID), ponteiro{Onde: sk}, nil)
		if err != nil {
			return err
		}
		t.gravar(p, naoExiste, nil)
	} else {
		d.somar(*atual, -1)
		cond := "versao = :versaoLida AND quantidadeDeAnexos = :anexosLidos"
		valores := map[string]types.AttributeValue{":versaoLida": n(atual.Versao), ":anexosLidos": n(atual.QuantidadeDeAnexos)}
		skAtual := skConta(atual.DataVencimento, atual.ID)
		if skAtual == sk {
			t.gravar(item, cond, valores)
		} else {
			t.excluirComValores(m.chave(e, skAtual), cond, valores)
			t.gravar(item, naoExiste, nil)
			p, err := m.item(e, skPonteiro(novo.ID), ponteiro{Onde: sk}, nil)
			if err != nil {
				return err
			}
			t.gravar(p, "", nil)
		}
	}
	d.somar(novo, 1)
	if err := m.marcarOcorrencia(t, e, atual, novo); err != nil {
		return err
	}
	if err := m.trocarPonteirosDoRateio(t, e, atual, novo, sk); err != nil {
		return err
	}
	t.somarResumos(e, d)
	t.somarEtiquetas(e, novo.Etiquetas)
	var antes campos
	if atual != nil {
		antes = camposDaConta(*atual)
	}
	return m.auditar(ctx, t, e, entConta, novo.ID, antes, camposDaConta(novo))
}

type sequencia struct {
	Ultimo int64 `dynamodbav:"ultimo"`
}

// numerar reserva quantos números a operação precisa e põe na transação a troca do contador, condicionada ao
// valor lido: duas gravações ao mesmo tempo não repetem número (a que perde tenta de novo).
func (m *Modulo) numerar(ctx context.Context, e tenant.EmpresaID, t *transacao, quantos int64) (int64, error) {
	var seq sequencia
	ok, err := m.obter(ctx, e, skSequencia, &seq)
	if err != nil {
		return 0, err
	}
	valores := map[string]types.AttributeValue{":novo": n(seq.Ultimo + quantos)}
	cond := naoExiste
	if ok {
		cond = "ultimo = :anterior"
		valores[":anterior"] = n(seq.Ultimo)
	}
	t.atualizar(m.chave(e, skSequencia), "SET ultimo = :novo", cond, nil, valores)
	return seq.Ultimo + 1, nil
}

const tentativas = 5

// gravarNovos grava contas novas com números em sequência, tentando de novo se outro pegou o número.
func (m *Modulo) gravarNovos(ctx context.Context, e tenant.EmpresaID, novos []Conta, extra func(*transacao) error) error {
	for tentativa := 1; ; tentativa++ {
		t := m.novaTransacao()
		primeiro, err := m.numerar(ctx, e, t, int64(len(novos)))
		if err != nil {
			return err
		}
		for i := range novos {
			novos[i].Numero = primeiro + int64(i)
			if err := m.trocarConta(ctx, t, e, nil, novos[i]); err != nil {
				return err
			}
		}
		if extra != nil {
			if err := extra(t); err != nil {
				return err
			}
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			continue
		}
		return err
	}
}

// alterarConta lê, muda e grava uma conta. Se outra gravação chegou no meio, lê de novo e reaplica a
// mudança (que confere de novo a versão informada e a situação); sem gravar = devolve o lido.
func (m *Modulo) alterarConta(ctx context.Context, e tenant.EmpresaID, id string,
	mudar func(atual Conta) (Conta, bool, error)) (Conta, error) {
	return m.alterarContaCom(ctx, e, id, mudar, nil)
}

// alterarContaCom é o alterarConta que põe algo mais na transação (junto, com a conta como foi lida na tentativa).
func (m *Modulo) alterarContaCom(ctx context.Context, e tenant.EmpresaID, id string,
	mudar func(atual Conta) (Conta, bool, error), junto func(t *transacao, atual Conta) error) (Conta, error) {
	for tentativa := 1; ; tentativa++ {
		atual, ok, err := m.conta(ctx, e, id)
		if err != nil {
			return Conta{}, err
		}
		if !ok {
			return Conta{}, erroContaNaoEncontrada(id)
		}
		novo, gravar, err := mudar(atual)
		if err != nil || !gravar {
			return novo, err
		}
		novo.Versao = atual.Versao + 1
		t := m.novaTransacao()
		if err := m.trocarConta(ctx, t, e, &atual, novo); err != nil {
			return Conta{}, err
		}
		if junto != nil {
			if err := junto(t, atual); err != nil {
				return Conta{}, err
			}
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) {
			if tentativa < tentativas {
				continue
			}
			return Conta{}, erros.VersaoDesatualizada
		}
		return novo, err
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Vínculos

// vinculos confere o centro de custo e o fornecedor ou cliente informados (404 se não são da empresa) e copia os nomes.
func (m *Modulo) vincular(ctx context.Context, e tenant.EmpresaID, l *Conta, centroDeCustoID, fornecedorOuClienteID string) error {
	l.CentroDeCustoID, l.CentroDeCustoNome, l.FornecedorOuClienteID, l.FornecedorOuClienteNome = "", "", "", ""
	if centroDeCustoID != "" {
		o, ok, err := m.centroDeCusto(ctx, e, centroDeCustoID)
		if err != nil {
			return err
		}
		if !ok {
			return erroCentroDeCustoNaoEncontrado(centroDeCustoID)
		}
		l.CentroDeCustoID, l.CentroDeCustoNome = o.ID, o.Nome
	}
	if fornecedorOuClienteID != "" {
		c, ok, err := m.fornecedorOuCliente(ctx, e, fornecedorOuClienteID)
		if err != nil {
			return err
		}
		if !ok {
			return erroFornecedorOuClienteNaoEncontrado(fornecedorOuClienteID)
		}
		l.FornecedorOuClienteID, l.FornecedorOuClienteNome = c.ID, c.Nome
	}
	return nil
}

func valorPositivo(v valorInformado) error {
	if err := valorGrande(v); err != nil {
		return err
	}
	if v.centavos <= 0 {
		return regra("VALOR_INVALIDO", "Valor deve ser maior que zero.")
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP

type respostaDaConta struct {
	ID                      string            `json:"id"`
	Numero                  *int64            `json:"numero"`
	EmpresaID               string            `json:"empresaId"`
	Tipo                    string            `json:"tipo"`
	Valor                   Dinheiro          `json:"valor"`
	Descricao               string            `json:"descricao"`
	Categoria               string            `json:"categoria"`
	Situacao                string            `json:"situacao"`
	DataVencimento          Data              `json:"dataVencimento"`
	DataPagamento           Data              `json:"dataPagamento"`
	CriadoEm                Instante          `json:"criadoEm"`
	Recorrente              bool              `json:"recorrente"`
	Versao                  *int64            `json:"versao"`
	CentroDeCustoID         *string           `json:"centroDeCustoId"`
	CentroDeCustoNome       *string           `json:"centroDeCustoNome"`
	FornecedorOuClienteID   *string           `json:"fornecedorOuClienteId"`
	FornecedorOuClienteNome *string           `json:"fornecedorOuClienteNome"`
	ParcelamentoID          *string           `json:"parcelamentoId"`
	Parcela                 *int              `json:"parcela"`
	Parcelas                *int              `json:"parcelas"`
	QuantidadeDeAnexos      int64             `json:"quantidadeDeAnexos"`
	ContratoID              *string           `json:"contratoId"`
	ContaBancariaID         *string           `json:"contaBancariaId"`
	Competencia             *string           `json:"competencia"`
	Desconto                Dinheiro          `json:"desconto"`
	Acrescimo               Dinheiro          `json:"acrescimo"`
	ValorLiquido            Dinheiro          `json:"valorLiquido"`
	FormaDePagamento        *string           `json:"formaDePagamento"`
	Etiquetas               []string          `json:"etiquetas"`
	CartaoID                *string           `json:"cartaoId"`
	FaturaDoCartaoID        *string           `json:"faturaDoCartaoId"`
	Fatura                  *string           `json:"fatura"`
	Rateio                  []respostaDaParte `json:"rateio"`
	SemReguaDeCobranca      bool              `json:"semReguaDeCobranca"`
}

type respostaDaParte struct {
	CentroDeCustoID   string   `json:"centroDeCustoId"`
	CentroDeCustoNome string   `json:"centroDeCustoNome"`
	Valor             Dinheiro `json:"valor"`
	Percentual        Dinheiro `json:"percentual"`
}

func deConta(e tenant.EmpresaID, l Conta) respostaDaConta {
	r := respostaDaConta{
		ID: l.ID, EmpresaID: e.String(), Tipo: l.Tipo, Valor: l.Valor, Descricao: l.Descricao, Categoria: l.Categoria,
		Situacao: l.Situacao, DataVencimento: dataGravada(l.DataVencimento), DataPagamento: dataGravada(l.DataPagamento),
		CriadoEm: Instante(l.CriadoEm), Recorrente: l.projetada, CentroDeCustoID: nulo(l.CentroDeCustoID), CentroDeCustoNome: nulo(l.CentroDeCustoNome),
		FornecedorOuClienteID: nulo(l.FornecedorOuClienteID), FornecedorOuClienteNome: nulo(l.FornecedorOuClienteNome),
		ParcelamentoID: nulo(l.ParcelamentoID), QuantidadeDeAnexos: l.QuantidadeDeAnexos,
		ContratoID: nulo(l.ContratoID), ContaBancariaID: nulo(l.ContaBancariaID),
		Competencia: nulo(l.Competencia), Desconto: l.Desconto, Acrescimo: l.Acrescimo, ValorLiquido: l.liquido(),
		FormaDePagamento: nulo(l.FormaDePagamento), Etiquetas: append([]string{}, l.Etiquetas...),
		CartaoID: nulo(l.CartaoID), FaturaDoCartaoID: nulo(l.FaturaDe), Fatura: nulo(l.Fatura),
		SemReguaDeCobranca: l.SemRegua,
	}
	if partes := l.partesDoRateio(); len(partes) > 0 {
		total := int64(l.liquido())
		for _, p := range partes {
			pct := Dinheiro(0)
			if total > 0 {
				pct = Dinheiro((int64(p.Valor)*10000 + total/2) / total)
			}
			r.Rateio = append(r.Rateio, respostaDaParte{CentroDeCustoID: p.CentroDeCustoID,
				CentroDeCustoNome: p.CentroDeCustoNome, Valor: p.Valor, Percentual: pct})
		}
	}
	if l.projetada {
		r.ID = l.RecorrenteID + "@" + l.DataVencimento
	} else {
		numero, versao := l.Numero, l.Versao
		r.Numero, r.Versao = &numero, &versao
	}
	if l.ParcelamentoID != "" {
		parcela, parcelas := l.Parcela, l.Parcelas
		r.Parcela, r.Parcelas = &parcela, &parcelas
	}
	return r
}

// pedidoDeConta é o RegistrarContaCommand (as mensagens próprias dele).
type pedidoDeConta struct {
	Tipo                  string          `json:"tipo" validate:"naovazio" msg:"naovazio:tipo é obrigatório (RECEITA ou DESPESA)"`
	Valor                 valorInformado  `json:"valor"`
	Descricao             string          `json:"descricao" validate:"naovazio" msg:"naovazio:descrição é obrigatória"`
	Categoria             string          `json:"categoria" validate:"naovazio" msg:"naovazio:categoria é obrigatória"`
	DataVencimento        Data            `json:"dataVencimento"`
	RecorrenteID          *idJSON         `json:"recorrenteId"`
	CentroDeCustoID       *idJSON         `json:"centroDeCustoId"`
	FornecedorOuClienteID *idJSON         `json:"fornecedorOuClienteId"`
	Rateio                []pedidoDeParte `json:"rateio"`
	// DataDaOcorrencia é o vencimento original da ocorrência (com recorrenteId), quando a conta é lançada com outro
	// vencimento; ausente = o próprio vencimento.
	DataDaOcorrencia Data `json:"dataDaOcorrencia"`
	complementosDoPedido
}

func (p *pedidoDeConta) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "valor é obrigatório",
		msgSinal: "valor deve ser maior que zero"}.conferir(p.Valor)
	campos = append(campos, regrasDoAjuste(p.Desconto, p.Acrescimo)...)
	if p.DataVencimento.Zero() {
		campos = append(campos, erros.CampoInvalido{Campo: "dataVencimento", Mensagem: "data de vencimento é obrigatória"})
	}
	return campos
}

// registrarConta é a conta avulsa, ou a efetivação de uma ocorrência de recorrente (recorrenteId; sem
// centro de custo e fornecedor ou cliente, herda as da regra).
func (m *Modulo) registrarConta(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeConta
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	tipo, err := tipoDeConta(p.Tipo)
	if err != nil {
		return err
	}
	if _, err := nomeDeCategoria(p.Categoria); err != nil {
		return err
	}
	l := Conta{ID: uuid.NewString(), Tipo: tipo, Valor: p.Valor.centavos, Descricao: strings.TrimSpace(p.Descricao),
		Situacao: Pendente, DataVencimento: p.DataVencimento.String(), CriadoEm: m.agora().UnixMilli()}
	if err := m.vincular(ctx, e, &l, p.CentroDeCustoID.texto(), p.FornecedorOuClienteID.texto()); err != nil {
		return err
	}
	if id := p.RecorrenteID.texto(); id != "" {
		regra, ok, err := m.recorrente(ctx, e, id)
		if err != nil {
			return err
		}
		if !ok {
			return erroRecorrenteNaoEncontrado(id)
		}
		l.RecorrenteID, l.Ocorrencia = id, l.DataVencimento
		if !p.DataDaOcorrencia.Zero() {
			if !regra.venceEm(p.DataDaOcorrencia) {
				return erroOcorrenciaInvalida()
			}
			l.Ocorrencia = p.DataDaOcorrencia.String()
		}
		if l.CentroDeCustoID == "" {
			l.CentroDeCustoID, l.CentroDeCustoNome = regra.CentroDeCustoID, regra.CentroDeCustoNome
		}
		if l.FornecedorOuClienteID == "" {
			l.FornecedorOuClienteID, l.FornecedorOuClienteNome = regra.FornecedorOuClienteID, regra.FornecedorOuClienteNome
		}
	}
	c, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, tipo)
	if err != nil {
		return err
	}
	l.CategoriaID, l.Categoria = c.ID, c.Nome
	if err := valorPositivo(p.Valor); err != nil {
		return err
	}
	if err := p.aplicar(&l); err != nil {
		return err
	}
	if err := m.aplicarRateio(ctx, e, &l, p.Rateio); err != nil {
		return err
	}
	if l.RecorrenteID != "" {
		err = m.gravarOcorrencia(ctx, e, &l)
	} else {
		novos := []Conta{l}
		err = m.gravarNovos(ctx, e, novos, nil)
		l = novos[0]
	}
	if err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/contas/"+l.ID)
	return web.JSON(w, http.StatusCreated, deConta(e, l))
}

// pedidoDeEdicao é o EditarContaCommand (sem mensagens próprias: as padrão do Bean Validation).
type pedidoDeEdicao struct {
	Tipo                  string          `json:"tipo" validate:"naovazio"`
	Valor                 valorInformado  `json:"valor"`
	Descricao             string          `json:"descricao" validate:"naovazio"`
	Categoria             string          `json:"categoria" validate:"naovazio"`
	DataVencimento        Data            `json:"dataVencimento"`
	Versao                *int64          `json:"versao"`
	CentroDeCustoID       *idJSON         `json:"centroDeCustoId"`
	FornecedorOuClienteID *idJSON         `json:"fornecedorOuClienteId"`
	Rateio                []pedidoDeParte `json:"rateio"`
	complementosDoPedido
}

func (p *pedidoDeEdicao) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "não deve ser nulo",
		msgSinal: "deve ser maior que 0"}.conferir(p.Valor)
	campos = append(campos, regrasDoAjuste(p.Desconto, p.Acrescimo)...)
	if p.DataVencimento.Zero() {
		campos = append(campos, erros.CampoInvalido{Campo: "dataVencimento", Mensagem: "não deve ser nulo"})
	}
	return campos
}

func (m *Modulo) editarConta(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeEdicao
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	l, err := m.alterarConta(ctx, e, id, func(atual Conta) (Conta, bool, error) {
		if atual.CartaoID != "" || atual.ehFatura() {
			return atual, false, erroDoCartao()
		}
		if err := exigirVersao(p.Versao, atual.Versao); err != nil {
			return atual, false, err
		}
		tipo, err := tipoDeConta(p.Tipo)
		if err != nil {
			return atual, false, err
		}
		if _, err := nomeDeCategoria(p.Categoria); err != nil {
			return atual, false, err
		}
		c, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, tipo)
		if err != nil {
			return atual, false, err
		}
		novo := atual
		if err := m.vincular(ctx, e, &novo, p.CentroDeCustoID.texto(), p.FornecedorOuClienteID.texto()); err != nil {
			return atual, false, err
		}
		if atual.Situacao != Pendente {
			return atual, false, regra("CONTA_NAO_PENDENTE", "Só é possível editar um lançamento PENDENTE.")
		}
		if err := valorPositivo(p.Valor); err != nil {
			return atual, false, err
		}
		novo.Tipo, novo.Valor, novo.Descricao = tipo, p.Valor.centavos, strings.TrimSpace(p.Descricao)
		novo.CategoriaID, novo.Categoria = c.ID, c.Nome
		novo.DataVencimento = p.DataVencimento.String()
		lembrarOcorrencia(atual, &novo)
		if err := p.aplicar(&novo); err != nil {
			return atual, false, err
		}
		if err := m.aplicarRateio(ctx, e, &novo, p.Rateio); err != nil {
			return atual, false, err
		}
		return novo, true, nil
	})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deConta(e, l))
}

type pedidoDePagamento struct {
	DataPagamento   Data    `json:"dataPagamento"`
	ContaBancariaID *idJSON `json:"contaBancariaId"`
	// Desconto e Acrescimo (juros, multa) informados na baixa trocam os da conta; ausentes = mantém.
	Desconto         valorInformado `json:"desconto"`
	Acrescimo        valorInformado `json:"acrescimo"`
	FormaDePagamento *string        `json:"formaDePagamento"`
}

func (p *pedidoDePagamento) camposManuais() []erros.CampoInvalido {
	return regrasDoAjuste(p.Desconto, p.Acrescimo)
}

// pagarConta marca como PAGO; sem corpo ou sem data, pago hoje (no fuso de São Paulo). Com contaBancariaId, o
// valor líquido (com o desconto e o acréscimo da baixa) entra no saldo do caixa ou banco (receita) ou sai dele
// (despesa).
func (m *Modulo) pagarConta(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDePagamento
	if err := lerCorpo(r, &p, true, p.camposManuais); err != nil {
		return err
	}
	forma, err := formaDePagamento(p.FormaDePagamento)
	if err != nil {
		return err
	}
	data := p.DataPagamento
	if data.Zero() {
		data = m.hoje()
	}
	e := empresa(r)
	conta := p.ContaBancariaID.texto()
	if conta != "" {
		if _, err := m.contaParaPagar(r.Context(), e, conta); err != nil {
			return err
		}
	}
	l, err := m.alterarConta(r.Context(), e, id, func(atual Conta) (Conta, bool, error) {
		switch atual.Situacao {
		case Cancelado:
			return atual, false, regra("CONTA_CANCELADA", "Não é possível pagar um lançamento cancelado.")
		case Pago:
			return atual, false, regra("CONTA_JA_PAGA", "Lançamento já está pago.")
		}
		novo := darBaixa(atual, data.String(), conta)
		desconto, acrescimo := p.Desconto, p.Acrescimo
		if !desconto.presente {
			desconto = valorInformado{presente: true, centavos: atual.Desconto}
		}
		if !acrescimo.presente {
			acrescimo = valorInformado{presente: true, centavos: atual.Acrescimo}
		}
		if err := ajustar(&novo, desconto, acrescimo); err != nil {
			return atual, false, err
		}
		if forma != "" {
			novo.FormaDePagamento = forma
		}
		return novo, true, nil
	})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deConta(e, l))
}

func cancelar(atual Conta) (Conta, bool, error) {
	if atual.CartaoID != "" || atual.ehFatura() {
		return atual, false, erroDoCartao()
	}
	switch atual.Situacao {
	case Pago:
		return atual, false, regra("CONTA_JA_PAGA", "Não é possível cancelar um lançamento pago.")
	case Cancelado:
		return atual, false, nil
	}
	novo := atual
	novo.Situacao = Cancelado
	return novo, true, nil
}

func (m *Modulo) cancelarConta(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	l, err := m.alterarConta(r.Context(), e, id, cancelar)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deConta(e, l))
}

// ---------------------------------------------------------------------------------------------------------------
// Parcelado

// Parcelamento guarda os ids das parcelas, em ordem.
type Parcelamento struct {
	ID  string   `dynamodbav:"id"`
	IDs []string `dynamodbav:"ids"`
}

type pedidoDeParcelamento struct {
	Tipo                  string         `json:"tipo" validate:"naovazio" msg:"naovazio:tipo é obrigatório (RECEITA ou DESPESA)"`
	Valor                 valorInformado `json:"valor"`
	ValorEhDaParcela      *bool          `json:"valorEhDaParcela"`
	Parcelas              *int           `json:"parcelas" validate:"required,min=2,max=120" msg:"required:parcelas é obrigatório|min,max:informe de 2 a 120 parcelas"`
	PrimeiroVencimento    Data           `json:"primeiroVencimento"`
	Descricao             string         `json:"descricao" validate:"naovazio" msg:"naovazio:descrição é obrigatória"`
	Categoria             string         `json:"categoria" validate:"naovazio" msg:"naovazio:categoria é obrigatória"`
	CentroDeCustoID       *idJSON        `json:"centroDeCustoId"`
	FornecedorOuClienteID *idJSON        `json:"fornecedorOuClienteId"`
	// Competencia, FormaDePagamento e Etiquetas valem para todas as parcelas (sem desconto e acréscimo: esses
	// ficam para a edição ou a baixa de cada parcela).
	Competencia      Mes      `json:"competencia"`
	FormaDePagamento *string  `json:"formaDePagamento"`
	Etiquetas        []string `json:"etiquetas"`
}

func (p *pedidoDeParcelamento) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "valor é obrigatório",
		msgSinal: "valor deve ser maior que zero"}.conferir(p.Valor)
	if p.PrimeiroVencimento.Zero() {
		campos = append(campos, erros.CampoInvalido{Campo: "primeiroVencimento", Mensagem: "primeiro vencimento é obrigatório"})
	}
	return campos
}

// parcelasPorTransacao cabe no limite de 100 itens da transação: 3 por parcela (a conta, o ponteiro e o registro da
// trilha de auditoria, que tem de ir na mesma transação da parcela) = 90, mais o contador, o parcelamento, a lista do
// contrato (contratos.go) e até 3 resumos (centro de custo, centro de custo × categoria e fornecedor ou cliente: as
// parcelas de um bloco têm os mesmos vínculos) = 96. Era 40 antes da trilha (2 por parcela).
const parcelasPorTransacao = 30

// ratear divide sem perder centavo: a sobra vai para as primeiras parcelas.
func ratear(total Dinheiro, partes int) []Dinheiro {
	base, sobra := int64(total)/int64(partes), int64(total)%int64(partes)
	valores := make([]Dinheiro, partes)
	for i := range valores {
		valores[i] = Dinheiro(base)
		if int64(i) < sobra {
			valores[i]++
		}
	}
	return valores
}

// registrarParcelamento cria as N parcelas: "descrição (k/N)", vencendo no mesmo dia dos meses seguintes (no mês
// sem o dia, o último). Até 30 parcelas vão numa transação só; acima disso, em blocos de 30
// (parcelasPorTransacao), cada bloco com a trilha das parcelas dele.
func (m *Modulo) registrarParcelamento(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeParcelamento
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	tipo, err := tipoDeConta(p.Tipo)
	if err != nil {
		return err
	}
	if _, err := nomeDeCategoria(p.Categoria); err != nil {
		return err
	}
	var vinculos Conta
	if err := m.vincular(ctx, e, &vinculos, p.CentroDeCustoID.texto(), p.FornecedorOuClienteID.texto()); err != nil {
		return err
	}
	complementos := complementosDoPedido{Competencia: p.Competencia, FormaDePagamento: p.FormaDePagamento, Etiquetas: p.Etiquetas}
	if err := complementos.aplicar(&vinculos); err != nil {
		return err
	}
	c, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, tipo)
	if err != nil {
		return err
	}
	total := *p.Parcelas
	if err := valorPositivo(p.Valor); err != nil {
		return err
	}
	valores := ratear(p.Valor.centavos, total)
	if p.ValorEhDaParcela != nil && *p.ValorEhDaParcela {
		for i := range valores {
			valores[i] = p.Valor.centavos
		}
	}
	for _, v := range valores {
		if v <= 0 {
			return regra("VALOR_INVALIDO", "O valor não dá um centavo por parcela.")
		}
	}
	parc := Parcelamento{ID: uuid.NewString()}
	agora := m.agora().UnixMilli()
	base := strings.TrimSpace(p.Descricao)
	parcelas := make([]Conta, total)
	for i := range parcelas {
		l := vinculos
		l.ID, l.Tipo, l.Valor = uuid.NewString(), tipo, valores[i]
		l.Descricao = base + " (" + strconv.Itoa(i+1) + "/" + strconv.Itoa(total) + ")"
		l.CategoriaID, l.Categoria, l.Situacao = c.ID, c.Nome, Pendente
		l.DataVencimento = p.PrimeiroVencimento.MaisMeses(i).String()
		l.CriadoEm, l.ParcelamentoID, l.Parcela, l.Parcelas = agora, parc.ID, i+1, total
		parcelas[i] = l
		parc.IDs = append(parc.IDs, l.ID)
	}
	item, err := m.item(e, skParcelamento(parc.ID), parc, nil)
	if err != nil {
		return err
	}
	for de := 0; de < total; de += parcelasPorTransacao {
		bloco := parcelas[de:min(de+parcelasPorTransacao, total)]
		var extra func(*transacao) error
		if de == 0 {
			extra = func(t *transacao) error { t.gravar(item, "", nil); return nil }
		}
		if err := m.gravarNovos(ctx, e, bloco, extra); err != nil {
			return err
		}
	}
	resposta := make([]respostaDaConta, 0, total)
	for _, l := range parcelas {
		resposta = append(resposta, deConta(e, l))
	}
	return web.JSON(w, http.StatusCreated, resposta)
}

// cancelarParcelamento cancela as parcelas ainda PENDENTE e devolve as que cancelou. Cada parcela é uma gravação
// (o Java faz tudo numa transação).
func (m *Modulo) cancelarParcelamento(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "parcelamentoId")
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	var parc Parcelamento
	ok, err := m.obter(ctx, e, skParcelamento(id), &parc)
	if err != nil {
		return err
	}
	if !ok || len(parc.IDs) == 0 {
		return naoEncontrado("PARCELAMENTO_NAO_ENCONTRADO", "Parcelamento não encontrado: "+id)
	}
	resposta := []respostaDaConta{}
	for _, pid := range parc.IDs {
		cancelou := false
		l, err := m.alterarConta(ctx, e, pid, func(atual Conta) (Conta, bool, error) {
			if atual.Situacao != Pendente {
				return atual, false, nil
			}
			novo, gravar, err := cancelar(atual)
			cancelou = gravar
			return novo, gravar, err
		})
		if err != nil {
			return err
		}
		if cancelou {
			resposta = append(resposta, deConta(e, l))
		}
	}
	return web.JSON(w, http.StatusOK, resposta)
}
