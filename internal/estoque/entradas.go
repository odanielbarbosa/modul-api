package estoque

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// Entrada com nota: vários materiais chegam a um local de uma vez, com o nº da nota, o fornecedor, o custo de cada
// item, o frete, outras despesas e o desconto (rateados pelo valor dos itens no custo efetivo de cada um, que muda o
// custo médio do material). Cada item vira um movimento ENTRADA (que se cancela como os outros), e tudo é gravado numa
// transação só: os movimentos, os saldos, o custo dos materiais e o item ENTRADA#<id>.
//
// Gerar conta a pagar (opcional): as parcelas são lançadas no Financeiro ANTES da gravação do estoque (a porta é
// idempotente pela entrada); se a gravação do estoque falhar de vez, as contas lançadas são canceladas. A entrada
// guarda os ids das contas e cada conta guarda o id da entrada. Cancelar a entrada inteira: entradas_cancelar.go.

// maximoDeItensNaEntrada cabe numa transação: 4 itens por material (custo, uso, saldo, movimento) + local, uso do
// local e a entrada.
const maximoDeItensNaEntrada = 24

// maximoDeParcelasDaEntrada que a conta a pagar de uma entrada aceita.
const maximoDeParcelasDaEntrada = 60

// categoriaDaEntrada é a categoria padrão da conta a pagar gerada pela entrada.
const categoriaDaEntrada = "Material"

// Entrada é o item SK = ENTRADA#<id>. Valores em centavos, quantidades em milésimos.
type Entrada struct {
	ID                  string          `dynamodbav:"id"`
	LocalID             string          `dynamodbav:"localId"`
	Data                string          `dynamodbav:"data"`
	NumeroNota          string          `dynamodbav:"numeroNota,omitempty"`
	FornecedorNome      string          `dynamodbav:"fornecedorNome,omitempty"`
	FornecedorDocumento string          `dynamodbav:"fornecedorDocumento,omitempty"`
	Frete               int64           `dynamodbav:"frete"`
	OutrasDespesas      int64           `dynamodbav:"outrasDespesas"`
	Desconto            int64           `dynamodbav:"desconto"`
	ValorDosItens       int64           `dynamodbav:"valorDosItens"`
	ValorTotal          int64           `dynamodbav:"valorTotal"`
	Observacao          string          `dynamodbav:"observacao,omitempty"`
	Itens               []ItemDaEntrada `dynamodbav:"itens"`
	ContaIDs            []string        `dynamodbav:"contaIds,omitempty"`
	CentroDeCustoID     string          `dynamodbav:"centroDeCustoId,omitempty"`
	CriadoEm            int64           `dynamodbav:"criadoEm"`
	// CanceladoEm de quem cancelou a entrada inteira (entradas_cancelar.go); cancelar item por item não o grava.
	CanceladoEm int64 `dynamodbav:"canceladoEm,omitempty"`
}

// ItemDaEntrada é um material da entrada (o movimento que ele gerou).
type ItemDaEntrada struct {
	MovimentoID   string `dynamodbav:"movimentoId"`
	MaterialID    string `dynamodbav:"materialId"`
	Quantidade    int64  `dynamodbav:"quantidade"`
	CustoUnitario *int64 `dynamodbav:"custoUnitario,omitempty"`
	CustoEfetivo  *int64 `dynamodbav:"custoEfetivo,omitempty"`
}

func skEntrada(id string) string { return "ENTRADA#" + id }

// ---------------------------------------------------------------------------------------------------------------
// Corpo e resposta

type corpoDoItemDaEntrada struct {
	MaterialID    *idJSON  `json:"materialId"`
	Quantidade    *decimal `json:"quantidade"`
	CustoUnitario *decimal `json:"custoUnitario"`
}

type corpoDaParcela struct {
	Vencimento Data     `json:"vencimento"`
	Valor      *decimal `json:"valor"`
}

type corpoDaContaDaEntrada struct {
	CentroDeCustoID *idJSON          `json:"centroDeCustoId"`
	Categoria       *string          `json:"categoria"`
	Parcelas        []corpoDaParcela `json:"parcelas"`
}

type corpoDaEntradaComNota struct {
	LocalID             *idJSON                `json:"localId" validate:"required" msg:"required:localId é obrigatório"`
	Data                Data                   `json:"data"`
	NumeroNota          *string                `json:"numeroNota"`
	FornecedorNome      *string                `json:"fornecedorNome"`
	FornecedorDocumento *string                `json:"fornecedorDocumento"`
	Frete               *decimal               `json:"frete"`
	OutrasDespesas      *decimal               `json:"outrasDespesas"`
	Desconto            *decimal               `json:"desconto"`
	Observacao          *string                `json:"observacao"`
	Itens               []corpoDoItemDaEntrada `json:"itens"`
	Conta               *corpoDaContaDaEntrada `json:"conta"`
}

type respostaDoItemDaEntrada struct {
	MovimentoID   string     `json:"movimentoId"`
	MaterialID    string     `json:"materialId"`
	MaterialNome  string     `json:"materialNome"`
	Unidade       string     `json:"unidade"`
	Quantidade    Quantidade `json:"quantidade"`
	CustoUnitario *Dinheiro  `json:"custoUnitario"`
	CustoEfetivo  *Dinheiro  `json:"custoEfetivo"`
}

type respostaDaEntrada struct {
	ID                  string                    `json:"id"`
	LocalID             string                    `json:"localId"`
	LocalNome           string                    `json:"localNome"`
	Data                Data                      `json:"data"`
	NumeroNota          *string                   `json:"numeroNota"`
	FornecedorNome      *string                   `json:"fornecedorNome"`
	FornecedorDocumento *string                   `json:"fornecedorDocumento"`
	Frete               Dinheiro                  `json:"frete"`
	OutrasDespesas      Dinheiro                  `json:"outrasDespesas"`
	Desconto            Dinheiro                  `json:"desconto"`
	ValorDosItens       Dinheiro                  `json:"valorDosItens"`
	ValorTotal          Dinheiro                  `json:"valorTotal"`
	Observacao          *string                   `json:"observacao"`
	Itens               []respostaDoItemDaEntrada `json:"itens"`
	ContaIDs            []string                  `json:"contaIds"`
	CentroDeCustoID     *string                   `json:"centroDeCustoId"`
	CriadoEm            Instante                  `json:"criadoEm"`
	CanceladoEm         *Instante                 `json:"canceladoEm"`
	// Contas a pagar vivas que a nota gerou (só na leitura e no cancelamento; null = não gerou nenhuma).
	Contas *respostaDasContasDaEntrada `json:"contas"`
}

type respostaDasContasDaEntrada struct {
	Pendentes int `json:"pendentes"`
	Pagas     int `json:"pagas"`
}

func (c cadastrosLidos) entrada(en Entrada) respostaDaEntrada {
	r := respostaDaEntrada{ID: en.ID, LocalID: en.LocalID, Data: dataGravada(en.Data), NumeroNota: nulo(en.NumeroNota),
		FornecedorNome: nulo(en.FornecedorNome), FornecedorDocumento: nulo(en.FornecedorDocumento),
		Frete: Dinheiro(en.Frete), OutrasDespesas: Dinheiro(en.OutrasDespesas), Desconto: Dinheiro(en.Desconto),
		ValorDosItens: Dinheiro(en.ValorDosItens), ValorTotal: Dinheiro(en.ValorTotal), Observacao: nulo(en.Observacao),
		Itens: make([]respostaDoItemDaEntrada, 0, len(en.Itens)), ContaIDs: en.ContaIDs,
		CentroDeCustoID: nulo(en.CentroDeCustoID), CriadoEm: Instante(en.CriadoEm)}
	if r.ContaIDs == nil {
		r.ContaIDs = []string{}
	}
	if en.CanceladoEm != 0 {
		quando := Instante(en.CanceladoEm)
		r.CanceladoEm = &quando
	}
	if l, ok := c.locais[en.LocalID]; ok {
		r.LocalNome = l.Nome
	}
	for _, it := range en.Itens {
		mat := c.materiais[it.MaterialID]
		r.Itens = append(r.Itens, respostaDoItemDaEntrada{MovimentoID: it.MovimentoID, MaterialID: it.MaterialID,
			MaterialNome: mat.Nome, Unidade: mat.Unidade, Quantidade: Quantidade(it.Quantidade),
			CustoUnitario: dinheiroOuNulo(it.CustoUnitario), CustoEfetivo: dinheiroOuNulo(it.CustoEfetivo)})
	}
	return r
}

// ---------------------------------------------------------------------------------------------------------------
// Validação e cálculo

// dinheiroNaoNegativo lê um valor opcional em reais (ausente = 0), até 2 casas e não negativo.
func dinheiroNaoNegativo(d *decimal, campo string) (int64, error) {
	if d == nil {
		return 0, nil
	}
	v, err := d.dinheiroExato()
	if err != nil {
		return 0, err
	}
	if v < 0 {
		return 0, dadosInvalidos(campo + " não pode ser negativo.")
	}
	return int64(v), nil
}

func reais(centavos int64) string {
	s := casasFixas(centavos, 2)
	inteiro, frac, _ := strings.Cut(s, ".")
	sinal := ""
	if strings.HasPrefix(inteiro, "-") {
		sinal, inteiro = "-", inteiro[1:]
	}
	var b strings.Builder
	for i, c := range inteiro {
		if i > 0 && (len(inteiro)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(c)
	}
	return sinal + "R$ " + b.String() + "," + frac
}

// entradaPreparada é a entrada já validada e calculada, com o que a transação precisa.
type entradaPreparada struct {
	entrada   Entrada
	local     Local
	materiais map[string]Material
	custos    map[string]*mudancaDoCusto
	movs      []Movimento
	conta     *financeiroapi.ContasDaEntrada
}

// prepararEntrada valida o corpo, lê o local e os materiais (ativos) e calcula valores, rateio e custo médio.
func (m *Modulo) prepararEntrada(ctx context.Context, e tenant.EmpresaID, id string, corpo corpoDaEntradaComNota) (*entradaPreparada, error) {
	en := Entrada{ID: id, CriadoEm: m.agora().UnixMilli()}
	var err error
	if en.NumeroNota, err = textoOpcional(corpo.NumeroNota, "Número da nota", 60); err != nil {
		return nil, err
	}
	if en.FornecedorNome, err = textoOpcional(corpo.FornecedorNome, "Fornecedor", 150); err != nil {
		return nil, err
	}
	if en.FornecedorDocumento, err = textoOpcional(corpo.FornecedorDocumento, "CNPJ ou CPF do fornecedor", 18); err != nil {
		return nil, err
	}
	if en.Frete, err = dinheiroNaoNegativo(corpo.Frete, "Frete"); err != nil {
		return nil, err
	}
	if en.OutrasDespesas, err = dinheiroNaoNegativo(corpo.OutrasDespesas, "Outras despesas"); err != nil {
		return nil, err
	}
	if en.Desconto, err = dinheiroNaoNegativo(corpo.Desconto, "Desconto"); err != nil {
		return nil, err
	}
	if len(corpo.Itens) == 0 {
		return nil, dadosInvalidos("Informe ao menos um material na entrada.")
	}
	if len(corpo.Itens) > maximoDeItensNaEntrada {
		return nil, dadosInvalidos("Uma entrada tem no máximo " + strconv.Itoa(maximoDeItensNaEntrada) +
			" materiais. Divida a nota em duas entradas.")
	}
	mv := Movimento{}
	if err := m.comum(&mv, corpo.Data, corpo.Observacao); err != nil {
		return nil, err
	}
	en.Data, en.Observacao = mv.Data, mv.Observacao
	l, err := m.localAtivo(ctx, e, string(*corpo.LocalID))
	if err != nil {
		return nil, err
	}
	en.LocalID = l.ID
	p := &entradaPreparada{local: l, materiais: map[string]Material{}, custos: map[string]*mudancaDoCusto{}}
	totais, err := m.totaisPorMaterial(ctx, e)
	if err != nil {
		return nil, err
	}
	var comCusto []int // posições dos itens com custo
	var pesos []int64
	for i, it := range corpo.Itens {
		rotulo := "Item " + strconv.Itoa(i+1)
		if it.MaterialID == nil {
			return nil, dadosInvalidos(rotulo + ": escolha o material.")
		}
		mat, err := m.materialAtivo(ctx, e, string(*it.MaterialID))
		if err != nil {
			return nil, err
		}
		if _, repetido := p.materiais[mat.ID]; repetido {
			return nil, dadosInvalidos("O material \"" + mat.Nome + "\" aparece mais de uma vez: junte as quantidades numa linha só.")
		}
		p.materiais[mat.ID] = mat
		q, err := quantidadePositiva(it.Quantidade, rotulo+": quantidade")
		if err != nil {
			return nil, err
		}
		item := ItemDaEntrada{MovimentoID: uuid.NewString(), MaterialID: mat.ID, Quantidade: int64(q)}
		if it.CustoUnitario != nil {
			c, err := it.CustoUnitario.dinheiroExato()
			if err != nil {
				return nil, err
			}
			if c < 0 {
				return nil, dadosInvalidos(rotulo + ": o custo unitário não pode ser negativo.")
			}
			v := int64(c)
			item.CustoUnitario = &v
			valor := valorDe(q, v)
			en.ValorDosItens += valor
			comCusto, pesos = append(comCusto, i), append(pesos, valor)
		}
		en.Itens = append(en.Itens, item)
	}
	adicional := en.Frete + en.OutrasDespesas - en.Desconto
	if en.ValorDosItens+en.Frete+en.OutrasDespesas < en.Desconto {
		return nil, regra("DESCONTO_MAIOR_QUE_O_TOTAL", "O desconto ("+reais(en.Desconto)+
			") é maior que o valor dos itens com frete e despesas.")
	}
	if adicional != 0 && len(comCusto) == 0 {
		return nil, dadosInvalidos("Informe o custo dos itens para ratear o frete, as despesas e o desconto.")
	}
	en.ValorTotal = en.ValorDosItens + adicional
	partes := ratear(adicional, pesos)
	for k, i := range comCusto {
		it := &en.Itens[i]
		efetivo := custoPorUnidade(valorDe(Quantidade(it.Quantidade), *it.CustoUnitario)+partes[k], Quantidade(it.Quantidade))
		it.CustoEfetivo = &efetivo
		c := calcularCusto(p.materiais[it.MaterialID], totais[it.MaterialID], Quantidade(it.Quantidade), efetivo)
		p.custos[it.MaterialID] = &c
	}
	for _, it := range en.Itens {
		p.movs = append(p.movs, Movimento{ID: it.MovimentoID, Tipo: TipoEntrada, MaterialID: it.MaterialID,
			LocalDestinoID: l.ID, Quantidade: it.Quantidade, CustoUnitario: it.CustoUnitario, CustoEfetivo: it.CustoEfetivo,
			Data: en.Data, Observacao: en.Observacao, CriadoEm: en.CriadoEm, EntradaID: en.ID, NumeroNota: en.NumeroNota,
			FornecedorNome: en.FornecedorNome})
	}
	if corpo.Conta != nil {
		if p.conta, err = m.prepararConta(ctx, e, &en, *corpo.Conta, len(comCusto) == len(en.Itens)); err != nil {
			return nil, err
		}
	}
	p.entrada = en
	return p, nil
}

// prepararConta confere o pedido de conta a pagar: Financeiro licenciado, todos os itens com custo, centro de custo
// da empresa e parcelas que somam o total da nota.
func (m *Modulo) prepararConta(ctx context.Context, e tenant.EmpresaID, en *Entrada, c corpoDaContaDaEntrada,
	todosComCusto bool) (*financeiroapi.ContasDaEntrada, error) {
	if m.financeiro == nil {
		return nil, regra("FINANCEIRO_INDISPONIVEL", "Gerar conta a pagar exige o módulo Financeiro.")
	}
	ok, err := m.licencas.Vigente(ctx, e, ModuloFinanceiro)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, regra("FINANCEIRO_INDISPONIVEL", "Gerar conta a pagar exige o módulo Financeiro.")
	}
	if !todosComCusto {
		return nil, dadosInvalidos("Para gerar a conta a pagar, informe o custo de todos os itens.")
	}
	if en.ValorTotal <= 0 {
		return nil, dadosInvalidos("O total da nota precisa ser maior que zero para gerar a conta a pagar.")
	}
	if c.CentroDeCustoID != nil {
		_, achou, err := m.financeiro.NomeDoCentroDeCusto(ctx, e, string(*c.CentroDeCustoID))
		if err != nil {
			return nil, err
		}
		if !achou {
			return nil, naoEncontrado("CENTRO_DE_CUSTO_NAO_ENCONTRADO", "Centro de custo "+string(*c.CentroDeCustoID)+" não existe.")
		}
		en.CentroDeCustoID = string(*c.CentroDeCustoID)
	}
	categoria, err := textoOpcional(c.Categoria, "Categoria", 100)
	if err != nil {
		return nil, err
	}
	if categoria == "" {
		categoria = categoriaDaEntrada
	}
	if len(c.Parcelas) == 0 || len(c.Parcelas) > maximoDeParcelasDaEntrada {
		return nil, dadosInvalidos("Informe de 1 a " + strconv.Itoa(maximoDeParcelasDaEntrada) + " parcelas.")
	}
	var soma int64
	parcelas := make([]financeiroapi.Parcela, 0, len(c.Parcelas))
	for i, p := range c.Parcelas {
		rotulo := "Parcela " + strconv.Itoa(i+1)
		if p.Vencimento.Zero() {
			return nil, dadosInvalidos(rotulo + ": informe o vencimento.")
		}
		if err := dataAceita(p.Vencimento); err != nil {
			return nil, err
		}
		if p.Valor == nil {
			return nil, dadosInvalidos(rotulo + ": informe o valor.")
		}
		v, err := p.Valor.dinheiroExato()
		if err != nil {
			return nil, err
		}
		if v <= 0 {
			return nil, dadosInvalidos(rotulo + ": o valor deve ser maior que zero.")
		}
		soma += int64(v)
		parcelas = append(parcelas, financeiroapi.Parcela{Vencimento: p.Vencimento.String(), Centavos: int64(v)})
	}
	if soma != en.ValorTotal {
		return nil, regra("PARCELAS_NAO_FECHAM", "A soma das parcelas ("+reais(soma)+") é diferente do total da nota ("+
			reais(en.ValorTotal)+").")
	}
	descricao := "Entrada de material"
	if en.NumeroNota != "" {
		descricao = "Nota " + en.NumeroNota
	}
	if en.FornecedorNome != "" {
		descricao += " — " + en.FornecedorNome
	}
	return &financeiroapi.ContasDaEntrada{EntradaID: en.ID, Descricao: descricao, Categoria: categoria,
		CentroDeCustoID: en.CentroDeCustoID, FornecedorNome: en.FornecedorNome,
		FornecedorDocumento: en.FornecedorDocumento, Parcelas: parcelas}, nil
}

// gravarEntrada grava a entrada preparada numa transação: local (ativo), uso do local, cada material (ativo e, com
// custo, o custo novo), uso, saldo e movimento, e o item da entrada.
func (m *Modulo) gravarEntrada(ctx context.Context, e tenant.EmpresaID, p *entradaPreparada) error {
	t := m.novaTransacao()
	posLocal := t.proximo()
	t.conferir(m.chave(e, skLocal(p.local.ID)), existe+" AND ativo = :ativo",
		map[string]types.AttributeValue{":ativo": verdadeiro()})
	t.gravar(m.chave(e, skUsoLocal(p.local.ID)), "", nil)
	posMaterial := map[int]string{}
	for _, mv := range p.movs {
		posMaterial[t.proximo()] = mv.MaterialID
		m.porMaterial(t, e, mv.MaterialID, p.custos[mv.MaterialID])
		t.gravar(m.chave(e, skUsoMaterial(mv.MaterialID)), "", nil)
		t.atualizar(m.chave(e, skSaldo(mv.MaterialID, p.local.ID)), "ADD quantidade :q SET materialId = :m, localId = :l", "",
			map[string]types.AttributeValue{":q": n(mv.Quantidade), ":m": s(mv.MaterialID), ":l": s(p.local.ID)})
		item, err := m.item(e, skMovimento(mv.ID), mv)
		if err != nil {
			return err
		}
		t.gravar(item, naoExiste, nil)
	}
	item, err := m.item(e, skEntrada(p.entrada.ID), p.entrada)
	if err != nil {
		return err
	}
	t.gravar(item, naoExiste, nil)
	if err := m.executar(ctx, t); err != nil {
		rec := recusados(err)
		if rec[posLocal] {
			_, err := m.localAtivo(ctx, e, p.local.ID)
			return ouOriginal(err)
		}
		for pos, material := range posMaterial {
			if rec[pos] {
				_, err := m.materialAtivo(ctx, e, material)
				return ouOriginal(err) // ativo de novo = o custo mudou no meio: tenta de novo
			}
		}
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Rotas

// registrarEntradaComNota: POST /estoque/entradas (201). Ver o começo do arquivo.
func (m *Modulo) registrarEntradaComNota(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDaEntradaComNota
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	id := uuid.NewString()
	p, err := m.gravarEntradaComNota(r.Context(), empresa(r), id, corpo)
	if err != nil {
		return err
	}
	c := cadastrosLidos{materiais: p.materiais, locais: map[string]Local{p.local.ID: p.local}}
	w.Header().Set("Location", raiz+"/entradas/"+id)
	return web.JSON(w, http.StatusCreated, c.entrada(p.entrada))
}

// gravarEntradaComNota valida, lança as contas a pagar (se pedidas) e grava a entrada com o ID dado. Se o estoque não
// grava, as contas lançadas são canceladas.
func (m *Modulo) gravarEntradaComNota(ctx context.Context, e tenant.EmpresaID, id string, corpo corpoDaEntradaComNota) (*entradaPreparada, error) {
	p, err := m.prepararEntrada(ctx, e, id, corpo)
	if err != nil {
		return nil, err
	}
	var contas []string
	if p.conta != nil {
		if contas, err = m.financeiro.LancarContasDaEntrada(ctx, e, *p.conta); err != nil {
			return nil, err
		}
	}
	_, err = comTentativas(func() (respostaDoMovimento, error) {
		if p, err = m.prepararEntrada(ctx, e, id, corpo); err != nil {
			return respostaDoMovimento{}, err
		}
		p.entrada.ContaIDs = contas
		return respostaDoMovimento{}, m.gravarEntrada(ctx, e, p)
	})
	if err != nil {
		if len(contas) > 0 {
			// o estoque não gravou: as contas lançadas não valem (canceladas; se falhar, ficam no Financeiro)
			_, _ = m.financeiro.CancelarContasDaEntrada(context.WithoutCancel(ctx), e, id)
		}
		return nil, err
	}
	return p, nil
}

// buscarEntrada: GET /estoque/entradas/{id}.
func (m *Modulo) buscarEntrada(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	en, err := m.entradaExistente(ctx, e, id)
	if err != nil {
		return err
	}
	resp, err := m.responderEntrada(ctx, e, en)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resp)
}
