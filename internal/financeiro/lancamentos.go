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

// Situações do lançamento.
const (
	Pendente  = "PENDENTE"
	Pago      = "PAGO"
	Cancelado = "CANCELADO"
)

// Lancamento é uma conta a pagar ou a receber. Guarda o id e uma cópia do nome da categoria, da obra e da
// contraparte (a lista mostra os nomes sem buscar nada); renomear troca as cópias pela fila.
type Lancamento struct {
	ID                 string   `dynamodbav:"id"`
	Numero             int64    `dynamodbav:"numero"`
	Tipo               string   `dynamodbav:"tipo"`
	Valor              Dinheiro `dynamodbav:"valor"`
	Descricao          string   `dynamodbav:"descricao"`
	CategoriaID        string   `dynamodbav:"categoriaId"`
	Categoria          string   `dynamodbav:"categoria"`
	Situacao           string   `dynamodbav:"situacao"`
	DataVencimento     string   `dynamodbav:"dataVencimento"`
	DataPagamento      string   `dynamodbav:"dataPagamento,omitempty"`
	CriadoEm           int64    `dynamodbav:"criadoEm"`
	RecorrenteID       string   `dynamodbav:"recorrenteId,omitempty"`
	ObraID             string   `dynamodbav:"obraId,omitempty"`
	ObraNome           string   `dynamodbav:"obraNome,omitempty"`
	ContraparteID      string   `dynamodbav:"contraparteId,omitempty"`
	ContraparteNome    string   `dynamodbav:"contraparteNome,omitempty"`
	ParcelamentoID     string   `dynamodbav:"parcelamentoId,omitempty"`
	Parcela            int      `dynamodbav:"parcela,omitempty"`
	Parcelas           int      `dynamodbav:"parcelas,omitempty"`
	QuantidadeDeAnexos int64    `dynamodbav:"quantidadeDeAnexos"`
	// ContratoID é o contrato (Gestão de Contratos) que gerou a conta; vazio = lançada à mão.
	ContratoID string `dynamodbav:"contratoId,omitempty"`
	// ContaBancariaID é o caixa ou banco de onde saiu (despesa) ou onde entrou (receita) o dinheiro, informado ao
	// pagar; vazio = não informado (não mexe em saldo nenhum).
	ContaBancariaID string `dynamodbav:"contaBancariaId,omitempty"`
	Versao          int64  `dynamodbav:"versao"`

	// projetada = ocorrência futura de uma regra recorrente, montada na leitura (não existe no banco).
	projetada bool
}

func skLancamento(vencimento, id string) string { return "LANC#" + vencimento + "#" + id }
func skPonteiro(id string) string               { return "LANCID#" + id }
func skParcelamento(id string) string           { return "PARCELAMENTO#" + id }

const skSequencia = "SEQ#LANC"

func pkPendentes(e tenant.EmpresaID) string { return dynamo.DaEmpresa(e, "PENDENTE") }

// ponteiro diz onde está o lançamento (a SK tem o vencimento, que o front não manda).
type ponteiro struct {
	Onde string `dynamodbav:"onde"`
}

func erroLancamentoNaoEncontrado(id string) error {
	return naoEncontrado("LANCAMENTO_NAO_ENCONTRADO", "Lançamento não encontrado: "+id)
}

func situacaoDoLancamento(texto string) (string, error) {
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

func (m *Modulo) lancamento(ctx context.Context, e tenant.EmpresaID, id string) (Lancamento, bool, error) {
	var p ponteiro
	ok, err := m.obter(ctx, e, skPonteiro(id), &p)
	if err != nil || !ok {
		return Lancamento{}, false, err
	}
	var l Lancamento
	ok, err = m.obter(ctx, e, p.Onde, &l)
	return l, ok, err
}

// indicesDoLancamento são os atributos dos GSIs: obra (1), contraparte (2), pendentes por vencimento (3, só os
// PENDENTE) e categoria (4). Atributo vazio não é gravado (índice esparso).
func indicesDoLancamento(e tenant.EmpresaID, sk string, l Lancamento) map[string]string {
	x := map[string]string{}
	por := func(i int, pk, skDoIndice string) {
		_, a, b := dynamo.Indice(i)
		x[a], x[b] = pk, skDoIndice
	}
	if l.ObraID != "" {
		por(1, pkPorObra(e, l.ObraID), sk)
	}
	if l.ContraparteID != "" {
		por(2, pkPorContraparte(e, l.ContraparteID), sk)
	}
	if l.Situacao == Pendente {
		por(3, pkPendentes(e), l.DataVencimento+"#"+fmt.Sprintf("%012d", l.Numero)+"#"+l.ID)
	}
	por(4, pkPorCategoria(e, l.CategoriaID), sk)
	return x
}

// trocarLancamento põe na transação a gravação do lançamento (novo, ou o atual virando o novo), o ponteiro, os
// totais dos resumos e o registro da trilha de auditoria (CRIOU ou ALTEROU). A condição sobre o atual inclui a quantidade de anexos, que muda sem subir a versão.
func (m *Modulo) trocarLancamento(ctx context.Context, t *transacao, e tenant.EmpresaID, atual *Lancamento, novo Lancamento) error {
	sk := skLancamento(novo.DataVencimento, novo.ID)
	item, err := m.item(e, sk, novo, indicesDoLancamento(e, sk, novo))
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
		skAtual := skLancamento(atual.DataVencimento, atual.ID)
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
	t.somarResumos(e, d)
	var antes campos
	if atual != nil {
		antes = camposDoLancamento(*atual)
	}
	return m.auditar(ctx, t, e, entLancamento, novo.ID, antes, camposDoLancamento(novo))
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

// gravarNovos grava lançamentos novos com números em sequência, tentando de novo se outro pegou o número.
func (m *Modulo) gravarNovos(ctx context.Context, e tenant.EmpresaID, novos []Lancamento, extra func(*transacao) error) error {
	for tentativa := 1; ; tentativa++ {
		t := m.novaTransacao()
		primeiro, err := m.numerar(ctx, e, t, int64(len(novos)))
		if err != nil {
			return err
		}
		for i := range novos {
			novos[i].Numero = primeiro + int64(i)
			if err := m.trocarLancamento(ctx, t, e, nil, novos[i]); err != nil {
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

// alterarLancamento lê, muda e grava um lançamento. Se outra gravação chegou no meio, lê de novo e reaplica a
// mudança (que confere de novo a versão informada e a situação); sem gravar = devolve o lido.
func (m *Modulo) alterarLancamento(ctx context.Context, e tenant.EmpresaID, id string,
	mudar func(atual Lancamento) (Lancamento, bool, error)) (Lancamento, error) {
	for tentativa := 1; ; tentativa++ {
		atual, ok, err := m.lancamento(ctx, e, id)
		if err != nil {
			return Lancamento{}, err
		}
		if !ok {
			return Lancamento{}, erroLancamentoNaoEncontrado(id)
		}
		novo, gravar, err := mudar(atual)
		if err != nil || !gravar {
			return novo, err
		}
		novo.Versao = atual.Versao + 1
		t := m.novaTransacao()
		if err := m.trocarLancamento(ctx, t, e, &atual, novo); err != nil {
			return Lancamento{}, err
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) {
			if tentativa < tentativas {
				continue
			}
			return Lancamento{}, erros.VersaoDesatualizada
		}
		return novo, err
	}
}

// ---------------------------------------------------------------------------------------------------------------
// Vínculos

// vinculos confere a obra e a contraparte informadas (404 se não são da empresa) e copia os nomes.
func (m *Modulo) vincular(ctx context.Context, e tenant.EmpresaID, l *Lancamento, obraID, contraparteID string) error {
	l.ObraID, l.ObraNome, l.ContraparteID, l.ContraparteNome = "", "", "", ""
	if obraID != "" {
		o, ok, err := m.obra(ctx, e, obraID)
		if err != nil {
			return err
		}
		if !ok {
			return erroObraNaoEncontrada(obraID)
		}
		l.ObraID, l.ObraNome = o.ID, o.Nome
	}
	if contraparteID != "" {
		c, ok, err := m.contraparte(ctx, e, contraparteID)
		if err != nil {
			return err
		}
		if !ok {
			return erroContraparteNaoEncontrada(contraparteID)
		}
		l.ContraparteID, l.ContraparteNome = c.ID, c.Nome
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

type respostaDoLancamento struct {
	ID                 string   `json:"id"`
	Numero             *int64   `json:"numero"`
	EmpresaID          string   `json:"empresaId"`
	Tipo               string   `json:"tipo"`
	Valor              Dinheiro `json:"valor"`
	Descricao          string   `json:"descricao"`
	Categoria          string   `json:"categoria"`
	Situacao           string   `json:"situacao"`
	DataVencimento     Data     `json:"dataVencimento"`
	DataPagamento      Data     `json:"dataPagamento"`
	CriadoEm           Instante `json:"criadoEm"`
	Recorrente         bool     `json:"recorrente"`
	Versao             *int64   `json:"versao"`
	ObraID             *string  `json:"obraId"`
	ObraNome           *string  `json:"obraNome"`
	ContraparteID      *string  `json:"contraparteId"`
	ContraparteNome    *string  `json:"contraparteNome"`
	ParcelamentoID     *string  `json:"parcelamentoId"`
	Parcela            *int     `json:"parcela"`
	Parcelas           *int     `json:"parcelas"`
	QuantidadeDeAnexos int64    `json:"quantidadeDeAnexos"`
	ContratoID         *string  `json:"contratoId"`
	ContaBancariaID    *string  `json:"contaBancariaId"`
}

func deLancamento(e tenant.EmpresaID, l Lancamento) respostaDoLancamento {
	r := respostaDoLancamento{
		ID: l.ID, EmpresaID: e.String(), Tipo: l.Tipo, Valor: l.Valor, Descricao: l.Descricao, Categoria: l.Categoria,
		Situacao: l.Situacao, DataVencimento: dataGravada(l.DataVencimento), DataPagamento: dataGravada(l.DataPagamento),
		CriadoEm: Instante(l.CriadoEm), Recorrente: l.projetada, ObraID: nulo(l.ObraID), ObraNome: nulo(l.ObraNome),
		ContraparteID: nulo(l.ContraparteID), ContraparteNome: nulo(l.ContraparteNome),
		ParcelamentoID: nulo(l.ParcelamentoID), QuantidadeDeAnexos: l.QuantidadeDeAnexos,
		ContratoID: nulo(l.ContratoID), ContaBancariaID: nulo(l.ContaBancariaID),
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

// pedidoDeLancamento é o RegistrarLancamentoCommand (as mensagens próprias dele).
type pedidoDeLancamento struct {
	Tipo           string         `json:"tipo" validate:"naovazio" msg:"naovazio:tipo é obrigatório (RECEITA ou DESPESA)"`
	Valor          valorInformado `json:"valor"`
	Descricao      string         `json:"descricao" validate:"naovazio" msg:"naovazio:descrição é obrigatória"`
	Categoria      string         `json:"categoria" validate:"naovazio" msg:"naovazio:categoria é obrigatória"`
	DataVencimento Data           `json:"dataVencimento"`
	RecorrenteID   *idJSON        `json:"recorrenteId"`
	ObraID         *idJSON        `json:"obraId"`
	ContraparteID  *idJSON        `json:"contraparteId"`
}

func (p *pedidoDeLancamento) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "valor é obrigatório",
		msgSinal: "valor deve ser maior que zero"}.conferir(p.Valor)
	if p.DataVencimento.Zero() {
		campos = append(campos, erros.CampoInvalido{Campo: "dataVencimento", Mensagem: "data de vencimento é obrigatória"})
	}
	return campos
}

// registrarLancamento é o lançamento avulso, ou a efetivação de uma ocorrência de recorrente (recorrenteId; sem
// obra e contraparte, herda as da regra).
func (m *Modulo) registrarLancamento(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeLancamento
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	tipo, err := tipoDeLancamento(p.Tipo)
	if err != nil {
		return err
	}
	if _, err := nomeDeCategoria(p.Categoria); err != nil {
		return err
	}
	l := Lancamento{ID: uuid.NewString(), Tipo: tipo, Valor: p.Valor.centavos, Descricao: strings.TrimSpace(p.Descricao),
		Situacao: Pendente, DataVencimento: p.DataVencimento.String(), CriadoEm: m.agora().UnixMilli()}
	if err := m.vincular(ctx, e, &l, p.ObraID.texto(), p.ContraparteID.texto()); err != nil {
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
		l.RecorrenteID = id
		if l.ObraID == "" {
			l.ObraID, l.ObraNome = regra.ObraID, regra.ObraNome
		}
		if l.ContraparteID == "" {
			l.ContraparteID, l.ContraparteNome = regra.ContraparteID, regra.ContraparteNome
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
	novos := []Lancamento{l}
	if err := m.gravarNovos(ctx, e, novos, nil); err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/lancamentos/"+l.ID)
	return web.JSON(w, http.StatusCreated, deLancamento(e, novos[0]))
}

// pedidoDeEdicao é o EditarLancamentoCommand (sem mensagens próprias: as padrão do Bean Validation).
type pedidoDeEdicao struct {
	Tipo           string         `json:"tipo" validate:"naovazio"`
	Valor          valorInformado `json:"valor"`
	Descricao      string         `json:"descricao" validate:"naovazio"`
	Categoria      string         `json:"categoria" validate:"naovazio"`
	DataVencimento Data           `json:"dataVencimento"`
	Versao         *int64         `json:"versao"`
	ObraID         *idJSON        `json:"obraId"`
	ContraparteID  *idJSON        `json:"contraparteId"`
}

func (p *pedidoDeEdicao) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "não deve ser nulo",
		msgSinal: "deve ser maior que 0"}.conferir(p.Valor)
	if p.DataVencimento.Zero() {
		campos = append(campos, erros.CampoInvalido{Campo: "dataVencimento", Mensagem: "não deve ser nulo"})
	}
	return campos
}

func (m *Modulo) editarLancamento(w http.ResponseWriter, r *http.Request) error {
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
	l, err := m.alterarLancamento(ctx, e, id, func(atual Lancamento) (Lancamento, bool, error) {
		if err := exigirVersao(p.Versao, atual.Versao); err != nil {
			return atual, false, err
		}
		tipo, err := tipoDeLancamento(p.Tipo)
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
		if err := m.vincular(ctx, e, &novo, p.ObraID.texto(), p.ContraparteID.texto()); err != nil {
			return atual, false, err
		}
		if atual.Situacao != Pendente {
			return atual, false, regra("LANCAMENTO_NAO_PENDENTE", "Só é possível editar um lançamento PENDENTE.")
		}
		if err := valorPositivo(p.Valor); err != nil {
			return atual, false, err
		}
		novo.Tipo, novo.Valor, novo.Descricao = tipo, p.Valor.centavos, strings.TrimSpace(p.Descricao)
		novo.CategoriaID, novo.Categoria = c.ID, c.Nome
		novo.DataVencimento = p.DataVencimento.String()
		return novo, true, nil
	})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deLancamento(e, l))
}

type pedidoDePagamento struct {
	DataPagamento   Data    `json:"dataPagamento"`
	ContaBancariaID *idJSON `json:"contaBancariaId"`
}

// pagarLancamento marca como PAGO; sem corpo ou sem data, pago hoje (no fuso de São Paulo). Com contaBancariaId, o
// valor entra no saldo do caixa ou banco (receita) ou sai dele (despesa).
func (m *Modulo) pagarLancamento(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDePagamento
	if err := lerCorpo(r, &p, true, nil); err != nil {
		return err
	}
	data := p.DataPagamento
	if data.Zero() {
		data = m.hoje()
	}
	e := empresa(r)
	conta := p.ContaBancariaID.texto()
	if conta != "" {
		if _, err := m.contaParaMovimento(r.Context(), e, conta); err != nil {
			return err
		}
	}
	l, err := m.alterarLancamento(r.Context(), e, id, func(atual Lancamento) (Lancamento, bool, error) {
		switch atual.Situacao {
		case Cancelado:
			return atual, false, regra("LANCAMENTO_CANCELADO", "Não é possível pagar um lançamento cancelado.")
		case Pago:
			return atual, false, regra("LANCAMENTO_JA_PAGO", "Lançamento já está pago.")
		}
		novo := atual
		novo.Situacao, novo.DataPagamento, novo.ContaBancariaID = Pago, data.String(), conta
		return novo, true, nil
	})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deLancamento(e, l))
}

func cancelar(atual Lancamento) (Lancamento, bool, error) {
	switch atual.Situacao {
	case Pago:
		return atual, false, regra("LANCAMENTO_JA_PAGO", "Não é possível cancelar um lançamento pago.")
	case Cancelado:
		return atual, false, nil
	}
	novo := atual
	novo.Situacao = Cancelado
	return novo, true, nil
}

func (m *Modulo) cancelarLancamento(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	l, err := m.alterarLancamento(r.Context(), e, id, cancelar)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deLancamento(e, l))
}

// ---------------------------------------------------------------------------------------------------------------
// Parcelado

// Parcelamento guarda os ids das parcelas, em ordem.
type Parcelamento struct {
	ID  string   `dynamodbav:"id"`
	IDs []string `dynamodbav:"ids"`
}

type pedidoDeParcelamento struct {
	Tipo               string         `json:"tipo" validate:"naovazio" msg:"naovazio:tipo é obrigatório (RECEITA ou DESPESA)"`
	Valor              valorInformado `json:"valor"`
	ValorEhDaParcela   *bool          `json:"valorEhDaParcela"`
	Parcelas           *int           `json:"parcelas" validate:"required,min=2,max=120" msg:"required:parcelas é obrigatório|min,max:informe de 2 a 120 parcelas"`
	PrimeiroVencimento Data           `json:"primeiroVencimento"`
	Descricao          string         `json:"descricao" validate:"naovazio" msg:"naovazio:descrição é obrigatória"`
	Categoria          string         `json:"categoria" validate:"naovazio" msg:"naovazio:categoria é obrigatória"`
	ObraID             *idJSON        `json:"obraId"`
	ContraparteID      *idJSON        `json:"contraparteId"`
}

func (p *pedidoDeParcelamento) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "valor é obrigatório",
		msgSinal: "valor deve ser maior que zero"}.conferir(p.Valor)
	if p.PrimeiroVencimento.Zero() {
		campos = append(campos, erros.CampoInvalido{Campo: "primeiroVencimento", Mensagem: "primeiro vencimento é obrigatório"})
	}
	return campos
}

// parcelasPorTransacao cabe no limite de 100 itens da transação: 3 por parcela (o lançamento, o ponteiro e o
// registro da trilha de auditoria, que tem de ir na mesma transação da parcela) = 90, mais o contador, o
// parcelamento, a lista do contrato (contratos.go) e até 3 resumos (obra, obra × categoria e contraparte: as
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
	tipo, err := tipoDeLancamento(p.Tipo)
	if err != nil {
		return err
	}
	if _, err := nomeDeCategoria(p.Categoria); err != nil {
		return err
	}
	var vinculos Lancamento
	if err := m.vincular(ctx, e, &vinculos, p.ObraID.texto(), p.ContraparteID.texto()); err != nil {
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
	parcelas := make([]Lancamento, total)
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
	resposta := make([]respostaDoLancamento, 0, total)
	for _, l := range parcelas {
		resposta = append(resposta, deLancamento(e, l))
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
	resposta := []respostaDoLancamento{}
	for _, pid := range parc.IDs {
		cancelou := false
		l, err := m.alterarLancamento(ctx, e, pid, func(atual Lancamento) (Lancamento, bool, error) {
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
			resposta = append(resposta, deLancamento(e, l))
		}
	}
	return web.JSON(w, http.StatusOK, resposta)
}
