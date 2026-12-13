package financeiro

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Contas bancárias ("Caixa e bancos" na tela): onde o dinheiro da empresa está. O saldo atual é o saldo inicial mais
// o que entrou e menos o que saiu, e o que entrou e saiu fica no item de resumo RESUMO#CONTABANCARIA#<id>, somado na
// mesma transação de cada movimento:
//
//   - a conta a pagar ou a receber marcada como paga numa conta bancária (a conta guarda contaBancariaId);
//   - a transferência entre duas contas bancárias (TRANSF#<id>), que não é receita nem despesa.
//
//	SK = CONTABANCARIA#<id>, CONTABANCARIANOME#<nome minúsculo>   a conta bancária e o nome único
//	SK = RESUMO#CONTABANCARIA#<id>                                 entradas, saídas e quantidade de movimentos
//	SK = TRANSF#<id>                                               a transferência
//
// A conta a pagar ou a receber guarda só o id da conta bancária (a lista de contas bancárias é pequena e o front já
// a tem): renomear não mexe nas contas.

// Tipos de conta bancária.
const (
	Caixa         = "CAIXA"
	ContaCorrente = "CONTA_CORRENTE"
	Poupanca      = "POUPANCA"
	OutraConta    = "OUTRA"
)

// ContaBancaria é um caixa ou uma conta num banco. Nome único na empresa, sem diferenciar maiúsculas; inativa some
// das escolhas, mas o saldo e o histórico ficam.
type ContaBancaria struct {
	ID           string   `dynamodbav:"id"`
	Nome         string   `dynamodbav:"nome"`
	Tipo         string   `dynamodbav:"tipo"`
	Banco        string   `dynamodbav:"banco,omitempty"`
	SaldoInicial Dinheiro `dynamodbav:"saldoInicial"`
	// DiaFechamento e DiaVencimento da fatura, só no cartão de crédito (cartoes.go); 1 a 31 (mês curto = o último).
	DiaFechamento int   `dynamodbav:"diaFechamento,omitempty"`
	DiaVencimento int   `dynamodbav:"diaVencimento,omitempty"`
	Ativa         bool  `dynamodbav:"ativa"`
	CriadoEm      int64 `dynamodbav:"criadoEm"`
	Versao        int64 `dynamodbav:"versao"`
}

// Transferencia leva dinheiro de uma conta bancária para outra (ex.: do banco para o caixa). Não entra no resultado.
type Transferencia struct {
	ID        string   `dynamodbav:"id"`
	OrigemID  string   `dynamodbav:"origemId"`
	DestinoID string   `dynamodbav:"destinoId"`
	Valor     Dinheiro `dynamodbav:"valor"`
	Data      string   `dynamodbav:"data"`
	Descricao string   `dynamodbav:"descricao,omitempty"`
	CriadoEm  int64    `dynamodbav:"criadoEm"`
}

func skContaBancaria(id string) string         { return "CONTABANCARIA#" + id }
func skNomeDaContaBancaria(nome string) string { return "CONTABANCARIANOME#" + chaveDeNome(nome) }
func skResumoDaContaBancaria(id string) string { return "RESUMO#CONTABANCARIA#" + id }
func skTransferencia(id string) string         { return "TRANSF#" + id }

// Campos do resumo da conta bancária.
const (
	campoEntradas = "entradas"
	campoSaidas   = "saidas"
)

// SaldoDaConta é o resumo de uma conta bancária.
type SaldoDaConta struct {
	Entradas   Dinheiro `dynamodbav:"entradas"`
	Saidas     Dinheiro `dynamodbav:"saidas"`
	Quantidade int64    `dynamodbav:"quantidade"`
}

// somarTransferencia põe (sinal = 1) ou tira (sinal = -1) a transferência dos saldos das duas contas.
func (d deltas) somarTransferencia(t Transferencia, sinal int64) {
	valor := int64(t.Valor) * sinal
	o := d.em(skResumoDaContaBancaria(t.OrigemID))
	o.campos[campoSaidas] += valor
	o.campos[campoQuantidade] += sinal
	de := d.em(skResumoDaContaBancaria(t.DestinoID))
	de.campos[campoEntradas] += valor
	de.campos[campoQuantidade] += sinal
}

func erroContaBancariaNaoEncontrada(id string) error {
	return naoEncontrado("CONTA_BANCARIA_NAO_ENCONTRADA", "Caixa ou banco não encontrado: "+id)
}

func erroContaBancariaJaExiste(nome string) error {
	return conflito("CONTA_BANCARIA_JA_EXISTE", "Já existe um caixa ou banco com o nome "+nome+".")
}

func erroTransferenciaNaoEncontrada(id string) error {
	return naoEncontrado("TRANSFERENCIA_NAO_ENCONTRADA", "Transferência não encontrada: "+id)
}

func tipoDeContaBancaria(texto string) (string, error) {
	switch t := strings.ToUpper(strings.TrimSpace(texto)); t {
	case "":
		return ContaCorrente, nil
	case Caixa, ContaCorrente, Poupanca, OutraConta, TipoCartao:
		return t, nil
	}
	return "", dadosInvalidos("Tipo inválido. Use CAIXA, CONTA_CORRENTE, POUPANCA, OUTRA ou CARTAO_CREDITO.")
}

// ---------------------------------------------------------------------------------------------------------------
// Store

func (m *Modulo) contaBancaria(ctx context.Context, e tenant.EmpresaID, id string) (ContaBancaria, bool, error) {
	var c ContaBancaria
	ok, err := m.obter(ctx, e, skContaBancaria(id), &c)
	return c, ok, err
}

func (m *Modulo) contaBancariaPorNome(ctx context.Context, e tenant.EmpresaID, nome string) (string, bool, error) {
	var u nomeUnico
	ok, err := m.obter(ctx, e, skNomeDaContaBancaria(nome), &u)
	return u.ID, ok, err
}

func (m *Modulo) saldoDaConta(ctx context.Context, e tenant.EmpresaID, id string) (SaldoDaConta, error) {
	var s SaldoDaConta
	_, err := m.obter(ctx, e, skResumoDaContaBancaria(id), &s)
	return s, err
}

// contaParaMovimento confere que a conta existe e está ativa (movimento novo só em conta ativa).
func (m *Modulo) contaParaMovimento(ctx context.Context, e tenant.EmpresaID, id string) (ContaBancaria, error) {
	c, ok, err := m.contaBancaria(ctx, e, id)
	if err != nil {
		return c, err
	}
	if !ok {
		return c, erroContaBancariaNaoEncontrada(id)
	}
	if !c.Ativa {
		return c, regra("CONTA_BANCARIA_INATIVA", "O caixa ou banco "+c.Nome+" está desativado.")
	}
	return c, nil
}

func (m *Modulo) transferencias(ctx context.Context, e tenant.EmpresaID) ([]Transferencia, error) {
	itens, err := m.doTipo(ctx, e, "TRANSF#")
	if err != nil {
		return nil, err
	}
	var todas []Transferencia
	return todas, attributevalue.UnmarshalListOfMaps(itens, &todas)
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP: contas bancárias

type pedidoDeContaBancaria struct {
	Nome         string         `json:"nome" validate:"naovazio,max=100" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 100 caracteres"`
	Tipo         string         `json:"tipo"`
	Banco        *string        `json:"banco" validate:"omitempty,max=100" msg:"max:banco deve ter no máximo 100 caracteres"`
	SaldoInicial valorInformado `json:"saldoInicial"`
	// DiaFechamento e DiaVencimento: obrigatórios no cartão de crédito, ignorados nos outros tipos.
	DiaFechamento *int   `json:"diaFechamento"`
	DiaVencimento *int   `json:"diaVencimento"`
	Ativa         *bool  `json:"ativa"`
	Versao        *int64 `json:"versao"`
}

func (p pedidoDeContaBancaria) dados(c *ContaBancaria) error {
	tipo, err := tipoDeContaBancaria(p.Tipo)
	if err != nil {
		return err
	}
	if err := valorGrande(p.SaldoInicial); err != nil {
		return err
	}
	c.Nome, c.Tipo, c.SaldoInicial = espacosUnicos(p.Nome), tipo, p.SaldoInicial.centavos
	c.DiaFechamento, c.DiaVencimento = 0, 0
	if tipo == TipoCartao {
		dia := func(v *int) int {
			if v == nil || *v < 1 || *v > 31 {
				return 0
			}
			return *v
		}
		c.DiaFechamento, c.DiaVencimento = dia(p.DiaFechamento), dia(p.DiaVencimento)
		if c.DiaFechamento == 0 || c.DiaVencimento == 0 {
			return dadosInvalidos("No cartão de crédito, informe o dia de fechamento e o dia de vencimento (1 a 31).")
		}
	}
	if tamanho(c.Nome) > 100 {
		return dadosInvalidos("Nome deve ter no máximo 100 caracteres.")
	}
	c.Banco = ""
	if b := vazioNulo(p.Banco); b != nil {
		c.Banco = *b
	}
	return nil
}

type respostaDaContaBancaria struct {
	ID            string   `json:"id"`
	Nome          string   `json:"nome"`
	Tipo          string   `json:"tipo"`
	Banco         *string  `json:"banco"`
	SaldoInicial  Dinheiro `json:"saldoInicial"`
	Entradas      Dinheiro `json:"entradas"`
	Saidas        Dinheiro `json:"saidas"`
	SaldoAtual    Dinheiro `json:"saldoAtual"`
	Movimentos    int64    `json:"movimentos"`
	DiaFechamento *int     `json:"diaFechamento"`
	DiaVencimento *int     `json:"diaVencimento"`
	Ativa         bool     `json:"ativa"`
	Versao        int64    `json:"versao"`
}

func deContaBancaria(c ContaBancaria, s SaldoDaConta) respostaDaContaBancaria {
	r := respostaDaContaBancaria{
		ID: c.ID, Nome: c.Nome, Tipo: c.Tipo, Banco: nulo(c.Banco), SaldoInicial: c.SaldoInicial, Entradas: s.Entradas,
		Saidas: s.Saidas, SaldoAtual: c.SaldoInicial + s.Entradas - s.Saidas, Movimentos: s.Quantidade, Ativa: c.Ativa,
		Versao: c.Versao,
	}
	if c.Tipo == TipoCartao {
		f, v := c.DiaFechamento, c.DiaVencimento
		r.DiaFechamento, r.DiaVencimento = &f, &v
	}
	return r
}

// listarContasBancarias devolve todas (a lista é pequena), com o saldo de cada uma, em ordem de nome. ativas=true
// só as ativas.
func (m *Modulo) listarContasBancarias(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	ativas := q.booleano("ativas")
	if q.err != nil {
		return q.err
	}
	e := empresa(r)
	ctx := r.Context()
	itens, err := m.doTipo(ctx, e, "CONTABANCARIA#")
	if err != nil {
		return err
	}
	var contas []ContaBancaria
	if err := attributevalue.UnmarshalListOfMaps(itens, &contas); err != nil {
		return err
	}
	saldos, err := m.doTipo(ctx, e, "RESUMO#CONTABANCARIA#")
	if err != nil {
		return err
	}
	porConta := map[string]SaldoDaConta{}
	for _, item := range saldos {
		var x struct {
			SK string `dynamodbav:"SK"`
			SaldoDaConta
		}
		if err := attributevalue.UnmarshalMap(item, &x); err != nil {
			return err
		}
		porConta[strings.TrimPrefix(x.SK, "RESUMO#CONTABANCARIA#")] = x.SaldoDaConta
	}
	sort.SliceStable(contas, func(i, j int) bool {
		if c := compararTexto(contas[i].Nome, contas[j].Nome); c != 0 {
			return c < 0
		}
		return contas[i].ID < contas[j].ID
	})
	resposta := make([]respostaDaContaBancaria, 0, len(contas))
	for _, c := range contas {
		if ativas != nil && *ativas && !c.Ativa {
			continue
		}
		resposta = append(resposta, deContaBancaria(c, porConta[c.ID]))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func (m *Modulo) buscarContaBancaria(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	c, ok, err := m.contaBancaria(r.Context(), e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroContaBancariaNaoEncontrada(id)
	}
	s, err := m.saldoDaConta(r.Context(), e, id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deContaBancaria(c, s))
}

func (m *Modulo) criarContaBancaria(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeContaBancaria
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	c := ContaBancaria{ID: uuid.NewString(), Ativa: true, CriadoEm: m.agora().UnixMilli()}
	if err := p.dados(&c); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	if _, existe, err := m.contaBancariaPorNome(ctx, e, c.Nome); err != nil || existe {
		if err != nil {
			return err
		}
		return erroContaBancariaJaExiste(c.Nome)
	}
	item, err := m.item(e, skContaBancaria(c.ID), c, nil)
	if err != nil {
		return err
	}
	nome, err := m.item(e, skNomeDaContaBancaria(c.Nome), nomeUnico{ID: c.ID}, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	t.gravar(nome, naoExiste, nil)
	if err := m.auditar(ctx, t, e, entContaBancaria, c.ID, nil, camposDaContaBancaria(c)); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroContaBancariaJaExiste(c.Nome)
		}
		return err
	}
	w.Header().Set("Location", raiz+"/contas-bancarias/"+c.ID)
	return web.JSON(w, http.StatusCreated, deContaBancaria(c, SaldoDaConta{}))
}

func (m *Modulo) editarContaBancaria(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeContaBancaria
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	atual, ok, err := m.contaBancaria(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroContaBancariaNaoEncontrada(id)
	}
	if err := exigirVersao(p.Versao, atual.Versao); err != nil {
		return err
	}
	nova := atual
	if err := p.dados(&nova); err != nil {
		return err
	}
	if p.Ativa != nil {
		nova.Ativa = *p.Ativa
	}
	if outra, existe, err := m.contaBancariaPorNome(ctx, e, nova.Nome); err != nil || (existe && outra != id) {
		if err != nil {
			return err
		}
		return erroContaBancariaJaExiste(nova.Nome)
	}
	nova.Versao++
	item, err := m.item(e, skContaBancaria(id), nova, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	cond, valores := versaoIgual(atual.Versao)
	t.gravar(item, cond, valores)
	if chaveDeNome(nova.Nome) != chaveDeNome(atual.Nome) {
		t.excluir(m.chave(e, skNomeDaContaBancaria(atual.Nome)), "")
		nome, err := m.item(e, skNomeDaContaBancaria(nova.Nome), nomeUnico{ID: id}, nil)
		if err != nil {
			return err
		}
		t.gravar(nome, naoExiste, nil)
	}
	if err := m.auditar(ctx, t, e, entContaBancaria, id, camposDaContaBancaria(atual), camposDaContaBancaria(nova)); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return m.conflitoDeVersaoOuNome(ctx, e, skContaBancaria(id), atual.Versao, erroContaBancariaJaExiste(nova.Nome))
		}
		return err
	}
	s, err := m.saldoDaConta(ctx, e, id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deContaBancaria(nova, s))
}

// excluirContaBancaria só exclui a conta sem movimentos (contas pagas nela ou transferências).
func (m *Modulo) excluirContaBancaria(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	c, ok, err := m.contaBancaria(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroContaBancariaNaoEncontrada(id)
	}
	s, err := m.saldoDaConta(ctx, e, id)
	if err != nil {
		return err
	}
	if s.Quantidade > 0 {
		return conflito("CONTA_BANCARIA_EM_USO", "O caixa ou banco tem movimentos e não pode ser excluído. "+
			"Para tirá-lo das escolhas, desative-o.")
	}
	// as linhas pendentes do extrato do caixa ou banco excluído saem do contador "A conciliar"
	linhas, err := m.linhasDoExtrato(ctx, e, id)
	if err != nil {
		return err
	}
	var pendentes int64
	for _, l := range linhas {
		if l.Situacao == LinhaPendente {
			pendentes--
		}
	}
	t := m.novaTransacao()
	m.somarPendentes(t, e, pendentes)
	t.excluir(m.chave(e, skContaBancaria(id)), "")
	t.excluir(m.chave(e, skNomeDaContaBancaria(c.Nome)), "")
	// o resumo só some se continuar sem movimentos (um pagamento pode ter chegado no meio)
	t.excluir(m.chave(e, skResumoDaContaBancaria(id)), "attribute_not_exists(PK) OR quantidade = :zero")
	t.itens[len(t.itens)-1].Delete.ExpressionAttributeValues = map[string]types.AttributeValue{":zero": n(0)}
	if err := m.auditar(ctx, t, e, entContaBancaria, id, camposDaContaBancaria(c), nil); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return conflito("CONTA_BANCARIA_EM_USO", "O caixa ou banco tem movimentos e não pode ser excluído. "+
				"Para tirá-lo das escolhas, desative-o.")
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP: transferências

type pedidoDeTransferencia struct {
	OrigemID  *idJSON        `json:"origemId"`
	DestinoID *idJSON        `json:"destinoId"`
	Valor     valorInformado `json:"valor"`
	Data      Data           `json:"data"`
	Descricao *string        `json:"descricao" validate:"omitempty,max=200" msg:"max:descrição deve ter no máximo 200 caracteres"`
}

func (p *pedidoDeTransferencia) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "valor é obrigatório",
		msgSinal: "valor deve ser maior que zero"}.conferir(p.Valor)
	if p.OrigemID.texto() == "" {
		campos = append(campos, erros.CampoInvalido{Campo: "origemId", Mensagem: "de onde sai é obrigatório"})
	}
	if p.DestinoID.texto() == "" {
		campos = append(campos, erros.CampoInvalido{Campo: "destinoId", Mensagem: "para onde vai é obrigatório"})
	}
	return campos
}

type respostaDaTransferencia struct {
	ID        string   `json:"id"`
	OrigemID  string   `json:"origemId"`
	DestinoID string   `json:"destinoId"`
	Valor     Dinheiro `json:"valor"`
	Data      Data     `json:"data"`
	Descricao *string  `json:"descricao"`
	CriadoEm  Instante `json:"criadoEm"`
}

func deTransferencia(t Transferencia) respostaDaTransferencia {
	return respostaDaTransferencia{ID: t.ID, OrigemID: t.OrigemID, DestinoID: t.DestinoID, Valor: t.Valor,
		Data: dataGravada(t.Data), Descricao: nulo(t.Descricao), CriadoEm: Instante(t.CriadoEm)}
}

// listarTransferencias devolve as transferências (todas, ou as de uma conta: contaBancariaId), da mais recente à
// mais antiga.
func (m *Modulo) listarTransferencias(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	conta := q.uuid("contaBancariaId")
	if q.err != nil {
		return q.err
	}
	todas, err := m.transferencias(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	sort.SliceStable(todas, func(i, j int) bool {
		if todas[i].Data != todas[j].Data {
			return todas[i].Data > todas[j].Data
		}
		return todas[i].CriadoEm > todas[j].CriadoEm
	})
	resposta := make([]respostaDaTransferencia, 0, len(todas))
	for _, t := range todas {
		if conta != "" && t.OrigemID != conta && t.DestinoID != conta {
			continue
		}
		resposta = append(resposta, deTransferencia(t))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func (m *Modulo) registrarTransferencia(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeTransferencia
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	if err := valorPositivo(p.Valor); err != nil {
		return err
	}
	origem, destino := p.OrigemID.texto(), p.DestinoID.texto()
	if origem == destino {
		return regra("TRANSFERENCIA_MESMA_CONTA", "Escolha caixas ou bancos diferentes para a origem e o destino.")
	}
	e := empresa(r)
	ctx := r.Context()
	if _, err := m.contaParaPagar(ctx, e, origem); err != nil {
		return err
	}
	if _, err := m.contaParaPagar(ctx, e, destino); err != nil {
		return err
	}
	data := p.Data
	if data.Zero() {
		data = m.hoje()
	}
	tr := Transferencia{ID: uuid.NewString(), OrigemID: origem, DestinoID: destino, Valor: p.Valor.centavos,
		Data: data.String(), CriadoEm: m.agora().UnixMilli()}
	if d := vazioNulo(p.Descricao); d != nil {
		tr.Descricao = *d
	}
	item, err := m.item(e, skTransferencia(tr.ID), tr, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	// as duas contas ainda existem e estão ativas
	t.conferir(m.chave(e, skContaBancaria(origem)), "ativa = :sim")
	t.itens[len(t.itens)-1].ConditionCheck.ExpressionAttributeValues = map[string]types.AttributeValue{":sim": verdadeiro}
	t.conferir(m.chave(e, skContaBancaria(destino)), "ativa = :sim")
	t.itens[len(t.itens)-1].ConditionCheck.ExpressionAttributeValues = map[string]types.AttributeValue{":sim": verdadeiro}
	d := deltas{}
	d.somarTransferencia(tr, 1)
	t.somarResumos(e, d)
	if err := m.auditar(ctx, t, e, entTransferencia, tr.ID, nil, camposDaTransferencia(tr)); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return regra("CONTA_BANCARIA_INATIVA", "Um dos caixas ou bancos foi desativado ou excluído. Atualize e tente de novo.")
		}
		return err
	}
	w.Header().Set("Location", raiz+"/transferencias/"+tr.ID)
	return web.JSON(w, http.StatusCreated, deTransferencia(tr))
}

// excluirTransferencia desfaz a transferência nos saldos das duas contas.
func (m *Modulo) excluirTransferencia(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	var tr Transferencia
	ok, err := m.obter(ctx, e, skTransferencia(id), &tr)
	if err != nil {
		return err
	}
	if !ok {
		return erroTransferenciaNaoEncontrada(id)
	}
	t := m.novaTransacao()
	t.excluir(m.chave(e, skTransferencia(id)), "attribute_exists(PK)")
	d := deltas{}
	d.somarTransferencia(tr, -1)
	t.somarResumos(e, d)
	if err := m.auditar(ctx, t, e, entTransferencia, id, camposDaTransferencia(tr), nil); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroTransferenciaNaoEncontrada(id)
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// verdadeiro é o true do DynamoDB (condição "ativa = :sim").
var verdadeiro types.AttributeValue = &types.AttributeValueMemberBOOL{Value: true}
