package contratos

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// categoriaPadrao das contas lançadas de um contrato.
const categoriaPadrao = "Contratos"

// maximoDeParcelas que uma conta aceita.
const maximoDeParcelas = 120

// valorDasContas é o BigDecimal da soma do financeiro: 0 sem contas (o COALESCE do Java), senão com 2 casas.
type valorDasContas struct {
	centavos   int64
	quantidade int64
}

func (v valorDasContas) MarshalJSON() ([]byte, error) {
	if v.quantidade == 0 {
		return []byte("0"), nil
	}
	return Dinheiro(v.centavos).MarshalJSON()
}

// respostaDasContas é o ContasDoContratoResponse do Java.
type respostaDasContas struct {
	Quantidade        int64          `json:"quantidade"`
	Pendentes         int64          `json:"pendentes"`
	ValorPendente     valorDasContas `json:"valorPendente"`
	Pagas             int64          `json:"pagas"`
	ValorPago         valorDasContas `json:"valorPago"`
	ProximoVencimento Data           `json:"proximoVencimento"`
}

func deContas(c financeiroapi.ContasDoContrato) respostaDasContas {
	return respostaDasContas{
		Quantidade: c.Quantidade, Pendentes: c.Pendentes,
		ValorPendente: valorDasContas{c.ValorPendente, c.Pendentes}, Pagas: c.Pagas,
		ValorPago: valorDasContas{c.ValorPago, c.Pagas}, ProximoVencimento: dataGravada(c.ProximoVencimento),
	}
}

// contas são as contas do contrato no Financeiro (sem a licença dela: nenhuma).
func (m *Modulo) contas(w http.ResponseWriter, r *http.Request) error {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	ok, err := m.temFinanceiro(ctx, e)
	if err != nil {
		return err
	}
	var contas financeiroapi.ContasDoContrato
	if ok {
		if contas, err = m.financeiro.ContasDoContrato(ctx, e, c.ID); err != nil {
			return err
		}
	}
	return web.JSON(w, http.StatusOK, deContas(contas))
}

type corpoDaConta struct {
	Tipo               *string `json:"tipo"`
	PrimeiroVencimento Data    `json:"primeiroVencimento"`
	Quantidade         *int    `json:"quantidade" validate:"omitempty,min=1,max=120" msg:"min,max:informe de 1 a 120 parcelas"`
	Categoria          *string `json:"categoria" validate:"omitempty,max=100" msg:"max:categoria deve ter no máximo 100 caracteres"`
}

// lancar lança as parcelas do contrato como contas pendentes no financeiro (201): cada parcela com o valor que valia
// no vencimento dela. Continua da parcela seguinte à última já lançada e não repete vencimento (422
// CONTRATOS.PARCELA_JA_LANCADA). Dois "lançar" do mesmo contrato passam um de cada vez (trava), e o segundo vê as
// contas do primeiro (422 CONTRATOS.CONTAS_JA_LANCADAS).
func (m *Modulo) lancar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "contratoId")
	if err != nil {
		return err
	}
	var corpo corpoDaConta
	if err := lerCorpo(r, &corpo, true, nil); err != nil {
		return err
	}
	if err := dataAceita(corpo.PrimeiroVencimento); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	nome := "contratos.lancar#" + e.String() + "#" + id
	soltar, err := m.travar(ctx, nome)
	if err != nil {
		return err
	}
	defer soltar()
	c, err := m.contratoExistente(ctx, e, id)
	if err != nil {
		return err
	}
	if err := m.exigirFinanceiro(ctx, e); err != nil {
		return err
	}
	receita, err := receitaDoContrato(c.Tipo, corpo.Tipo)
	if err != nil {
		return err
	}
	historico, err := m.historico(ctx, e, c.ID)
	if err != nil {
		return err
	}
	jaLancadas, err := m.contasVivas(ctx, e, c.ID)
	if err != nil {
		return err
	}
	parcelas, err := parcelasALancar(c, historico, jaLancadas, corpo.PrimeiroVencimento, corpo.Quantidade)
	if err != nil {
		return err
	}
	categoria := categoriaPadrao
	if !vazio(corpo.Categoria) {
		categoria = strings.TrimSpace(*corpo.Categoria)
	}
	contas, err := m.financeiro.LancarParcelasDoContrato(ctx, e, financeiroapi.ParcelasDoContrato{
		ContratoID: c.ID, Receita: receita, Descricao: "Contrato nº " + strconv.FormatInt(c.Numero, 10) + " — " + c.Titulo,
		Categoria: categoria, CentroDeCustoID: c.CentroDeCustoID, ParteNome: c.ParteNome, ParteDocumento: c.ParteDocumento,
		Parcelas: parcelas,
	})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, deContas(contas))
}

// travar espera a trava do contrato (o SELECT ... FOR UPDATE do Java), até 10 s.
func (m *Modulo) travar(ctx context.Context, nome string) (func(), error) {
	conflito := erros.Novo(erros.Conflito, "COMUM.CONFLITO", "O contrato está sendo lançado no financeiro agora. Tente de novo.")
	limite, cancelar := context.WithTimeout(ctx, 10*time.Second)
	defer cancelar()
	soltarLocal, ok := m.locais.pegar(limite, nome)
	if !ok {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, conflito
	}
	for {
		ok, err := m.travas.Pegar(ctx, nome, time.Minute)
		if err != nil {
			soltarLocal()
			return nil, err
		}
		if ok {
			return func() {
				_ = m.travas.Soltar(context.WithoutCancel(ctx), nome)
				soltarLocal()
			}, nil
		}
		select {
		case <-limite.Done():
			soltarLocal()
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, conflito
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// travasLocais: uma fila por nome, só enquanto alguém está com ela (o mapa não cresce com os contratos).
type travasLocais struct {
	mu    sync.Mutex
	nomes map[string]chan struct{}
}

func (t *travasLocais) pegar(ctx context.Context, nome string) (func(), bool) {
	for {
		t.mu.Lock()
		if t.nomes == nil {
			t.nomes = map[string]chan struct{}{}
		}
		ocupada, existe := t.nomes[nome]
		if !existe {
			livre := make(chan struct{})
			t.nomes[nome] = livre
			t.mu.Unlock()
			return func() {
				t.mu.Lock()
				delete(t.nomes, nome)
				t.mu.Unlock()
				close(livre)
			}, true
		}
		t.mu.Unlock()
		select {
		case <-ocupada:
		case <-ctx.Done():
			return nil, false
		}
	}
}

// receitaDoContrato: RECEITA ou DESPESA informado; sem, CLIENTE = a receber e FORNECEDOR = a pagar.
func receitaDoContrato(tipoDoContrato string, informado *string) (bool, error) {
	if !vazio(informado) {
		switch strings.ToUpper(strings.TrimSpace(*informado)) {
		case "RECEITA":
			return true, nil
		case "DESPESA":
			return false, nil
		}
		return false, dadosInvalidos("Tipo inválido. Use RECEITA ou DESPESA.")
	}
	switch tipoDoContrato {
	case Cliente:
		return true, nil
	case Fornecedor:
		return false, nil
	}
	return false, regra("TIPO_OBRIGATORIO", "Informe se as contas do contrato são a receber (RECEITA) ou a pagar (DESPESA).")
}

// mesesDoPeriodo entre duas parcelas; o valor ÚNICO dividido vira parcelas mensais.
func mesesDoPeriodo(periodicidade string) int {
	switch periodicidade {
	case Trimestral:
		return 3
	case Semestral:
		return 6
	case Anual:
		return 12
	}
	return 1
}

// parcelasALancar é o cronograma do que falta, conferido contra o que o contrato já tem no Financeiro.
func parcelasALancar(c Contrato, historico []Alteracao, l lancadas, primeiro Data, quantidade *int) ([]financeiroapi.Parcela, error) {
	parcelas, err := cronograma(c, historico, l, primeiro, quantidade)
	if err == nil && len(parcelas) > 0 {
		err = l.exigirSemRepetir(parcelas, l.proximoVencimento(c.inicio(), mesesDoPeriodo(c.Periodicidade)))
	}
	if err != nil {
		return nil, err
	}
	if len(l) > l.pagas() && !l.podeComPendentes(c, parcelas) {
		return nil, regra("CONTAS_JA_LANCADAS", "O contrato "+strconv.FormatInt(c.Numero, 10)+
			" já tem contas pendentes no financeiro. Cancele-as lá para lançar de novo.")
	}
	if len(parcelas) == 0 {
		return nil, erroTudoLancado()
	}
	return parcelas, nil
}

// cronograma é o CronogramaDoContrato do Java: os vencimentos (a partir do primeiro, de período em período) e o
// valor de cada parcela (o ÚNICO rateado; os outros, o valor que valia no vencimento, pelo histórico). Com contas já
// lançadas, começa depois da última e vai até o fim do contrato; no ÚNICO, rateia o que falta do valor. Vazio = não
// falta nada.
func cronograma(c Contrato, historico []Alteracao, l lancadas, primeiro Data, quantidade *int) ([]financeiroapi.Parcela, error) {
	if err := c.exigirLancavel(); err != nil {
		return nil, err
	}
	passo := mesesDoPeriodo(c.Periodicidade)
	if primeiro.Zero() {
		primeiro = l.proximoVencimento(c.inicio(), passo)
	}
	falta := quantidadeQueFalta(c, l, primeiro, passo)
	if falta == 0 && (quantidade == nil || c.Periodicidade == Unico) {
		return nil, nil
	}
	total := falta
	if quantidade != nil {
		total = *quantidade
	}
	if total < 1 || total > maximoDeParcelas {
		return nil, regra("PARCELAS_INVALIDAS", "Informe de 1 a "+strconv.Itoa(maximoDeParcelas)+" parcelas.")
	}
	vencimentos := make([]Data, total)
	for i := range vencimentos {
		vencimentos[i] = primeiro.MaisMeses(i * passo)
	}
	valores := make([]Dinheiro, total)
	if c.Periodicidade == Unico {
		valores = ratear(*c.Valor-l.total(), total)
	} else {
		mudancas := mudancasDeValor(historico)
		for i, v := range vencimentos {
			valores[i] = valorEm(v, *c.Valor, mudancas)
		}
	}
	parcelas := make([]financeiroapi.Parcela, total)
	for i := range parcelas {
		if valores[i] <= 0 {
			return nil, regra("PARCELAS_INVALIDAS", "O valor do contrato não dá um centavo por parcela.")
		}
		parcelas[i] = financeiroapi.Parcela{Vencimento: vencimentos[i].String(), Centavos: int64(valores[i])}
	}
	return parcelas, nil
}

func quantidadePadrao(c Contrato, primeira Data, passo int) int {
	if c.Periodicidade == Unico {
		return 1
	}
	if c.DataFim == "" {
		return max(1, 12/passo)
	}
	total := 0
	for total < maximoDeParcelas && !primeira.MaisMeses(total*passo).Depois(c.fim()) {
		total++
	}
	return max(1, total)
}

// ratear divide em partes iguais, o resto em centavos nas primeiras (o Dinheiro.ratear do Java).
func ratear(valor Dinheiro, partes int) []Dinheiro {
	base, resto := int64(valor)/int64(partes), int64(valor)%int64(partes)
	lista := make([]Dinheiro, partes)
	for i := range lista {
		lista[i] = Dinheiro(base)
		if int64(i) < resto {
			lista[i]++
		}
	}
	return lista
}

// mudancasDeValor são as alterações que mudaram o valor, da que vale antes para a que vale depois (empate: a
// registrada antes).
func mudancasDeValor(historico []Alteracao) []Alteracao {
	var lista []Alteracao
	for _, a := range historico {
		if a.ValorAnterior != nil && a.ValorNovo != nil && *a.ValorAnterior != *a.ValorNovo {
			lista = append(lista, a)
		}
	}
	sort.SliceStable(lista, func(i, j int) bool {
		if lista[i].Data != lista[j].Data {
			return lista[i].Data < lista[j].Data
		}
		return lista[i].CriadoEm < lista[j].CriadoEm
	})
	return lista
}

// valorEm é o valor no vencimento: o de antes da primeira mudança que só vale depois dele; nenhuma = o atual. A
// mudança vale no próprio dia.
func valorEm(vencimento Data, atual Dinheiro, mudancas []Alteracao) Dinheiro {
	for _, m := range mudancas {
		if dataGravada(m.Data).Depois(vencimento) {
			return *m.ValorAnterior
		}
	}
	return atual
}
