package financeiro

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Cartão de crédito: uma conta de "Caixa e bancos" do tipo CARTAO_CREDITO, com o dia de fechamento e o dia de
// vencimento da fatura.
//
//   - Compra no cartão = conta de despesa já PAGA pelo cartão (contaBancariaId = cartaoId = o cartão), na data da
//     compra, com o mês da fatura em que caiu (`fatura`, "AAAA-MM", o mês do vencimento). É ela que entra no
//     resultado: categoria, centro de custo, fornecedor, competência, fluxo de caixa. O saldo do cartão fica negativo
//     (o que se deve).
//   - Compra parcelada: uma parcela por fatura (a k-ésima na fatura k meses depois), na mesma data dos meses
//     seguintes, como o parcelado comum.
//   - Fatura = UMA conta a pagar por cartão e mês (id fixo: UUID v5 do cartão com o mês), criada com a primeira
//     compra e somada a cada compra na mesma transação; pagar a fatura (POST /contas/{id}/pagar, de um caixa ou
//     banco) quita a fatura: sai do banco e entra no cartão, como uma transferência.
//   - Para não contar duas vezes: a fatura NÃO entra nos totais de resultado (fluxo de caixa, por categoria e os
//     resumos de centro e de fornecedor, que ela nem tem); só mexe nos saldos do banco e do cartão. MODELAGEM.md.
//
// A fatura está ABERTA até o dia do fechamento, FECHADA depois dele e PAGA quando a conta da fatura é paga. Compra
// numa fatura paga é recusada (FATURA_PAGA). A fatura e a compra não se editam nem se cancelam pelas Contas:
// a compra se cancela aqui (todas as parcelas que ainda estão em fatura não paga) e a fatura acompanha.

// TipoCartao é o cartão de crédito em "Caixa e bancos".
const TipoCartao = "CARTAO_CREDITO"

const (
	// parcelasNoCartao: cada parcela pode abrir uma fatura nova (3 itens cada, conta + ponteiro + trilha), e tudo vai
	// numa transação só (limite de 100 itens).
	parcelasNoCartao  = 12
	categoriaDaFatura = "Cartão de crédito"
)

// Situações da fatura.
const (
	FaturaAberta  = "ABERTA"
	FaturaFechada = "FECHADA"
	FaturaPaga    = "PAGA"
)

var espacoDaFatura = uuid.MustParse("0f4f6b9e-3c55-4c8e-a1f2-7d1c2a9b5e40")

func idDaFatura(cartao, mes string) string {
	return uuid.NewSHA1(espacoDaFatura, []byte(cartao+"#"+mes)).String()
}

// ehFatura diz se a conta é a fatura de um cartão (fora dos totais de resultado).
func (l Conta) ehFatura() bool { return l.FaturaDe != "" }

func erroCartaoNaoEncontrado(id string) error {
	return naoEncontrado("CARTAO_NAO_ENCONTRADO", "Cartão de crédito não encontrado: "+id)
}

func erroDoCartao() error {
	return regra("CONTA_DO_CARTAO", "Compra e fatura do cartão de crédito se mudam na tela do cartão.")
}

func diaNoMes(ano int, mes time.Month, dia int) Data {
	return novaData(ano, mes, min(dia, diasNoMes(ano, mes)))
}

func mesDe(d Data) string { return d.String()[:7] }

func primeiroDoMes(mes string) Data {
	d, _ := lerData(mes + "-01")
	return d
}

// mesDaFatura é a fatura ("AAAA-MM", o mês do vencimento) em que cai a compra do dia: até a véspera do fechamento,
// a fatura que fecha no mês; do fechamento em diante, a seguinte. Vencimento depois do fechamento no mesmo mês, senão
// no mês seguinte ao fechamento.
func mesDaFatura(c ContaBancaria, d Data) string {
	fecha := d.PrimeiroDoMes()
	if !d.Antes(diaNoMes(d.Ano(), d.Mes(), c.DiaFechamento)) {
		fecha = fecha.MaisMeses(1)
	}
	if c.DiaVencimento <= c.DiaFechamento {
		fecha = fecha.MaisMeses(1)
	}
	return mesDe(fecha)
}

// datasDaFatura são o fechamento e o vencimento da fatura do mês.
func datasDaFatura(c ContaBancaria, mes string) (fechamento, vencimento Data) {
	m := primeiroDoMes(mes)
	vencimento = diaNoMes(m.Ano(), m.Mes(), c.DiaVencimento)
	f := m
	if c.DiaVencimento <= c.DiaFechamento {
		f = m.MaisMeses(-1)
	}
	return diaNoMes(f.Ano(), f.Mes(), c.DiaFechamento), vencimento
}

func situacaoDaFatura(c ContaBancaria, fatura Conta, hoje Data) string {
	switch {
	case fatura.Situacao == Pago:
		return FaturaPaga
	case fatura.Fatura != "":
		fechamento, _ := datasDaFatura(c, fatura.Fatura)
		if !hoje.Antes(fechamento) {
			return FaturaFechada
		}
	}
	return FaturaAberta
}

func mesmaFatura(mes string, n int) string { return mesDe(primeiroDoMes(mes).MaisMeses(n)) }

// cartao lê o cartão (404 se não existe ou não é cartão).
func (m *Modulo) cartao(ctx context.Context, e tenant.EmpresaID, id string) (ContaBancaria, error) {
	c, ok, err := m.contaBancaria(ctx, e, id)
	if err != nil {
		return c, err
	}
	if !ok || c.Tipo != TipoCartao {
		return c, erroCartaoNaoEncontrado(id)
	}
	return c, nil
}

// contaParaPagar é o caixa ou banco de onde sai (ou onde entra) o dinheiro de uma conta: ativo e não cartão (a
// compra no cartão tem a tela dela).
func (m *Modulo) contaParaPagar(ctx context.Context, e tenant.EmpresaID, id string) (ContaBancaria, error) {
	c, err := m.contaParaMovimento(ctx, e, id)
	if err == nil && c.Tipo == TipoCartao {
		return c, regra("CARTAO_NAO_PAGA_CONTA", "Escolha um caixa ou banco: no cartão de crédito, lance a compra "+
			"pela tela do cartão.")
	}
	return c, err
}

// compraNoCartao é o que a compra diz; lancarCompras faz as parcelas e soma nas faturas.
type compraNoCartao struct {
	descricao                      string
	valor                          Dinheiro
	data                           Data
	categoriaID, categoria         string
	centroDeCustoID, centroDeCusto string
	fornecedorID, fornecedor       string
	etiquetas                      []string
	parcelas                       int
	extra                          func(t *transacao, parcelas []Conta)
}

// lancarCompras grava as parcelas da compra (já pagas pelo cartão) e soma cada uma na fatura dela (criando a
// fatura que ainda não existe), tudo numa transação.
func (m *Modulo) lancarCompras(ctx context.Context, e tenant.EmpresaID, c ContaBancaria, p compraNoCartao) ([]Conta, error) {
	categoriaFatura, err := m.categoriaDaEmpresa(ctx, e, categoriaDaFatura, Despesa)
	if err != nil {
		return nil, err
	}
	base := mesDaFatura(c, p.data)
	valores := ratear(p.valor, p.parcelas)
	parcelamento := ""
	if p.parcelas > 1 {
		parcelamento = uuid.NewString()
	}
	for tentativa := 1; ; tentativa++ {
		t := m.novaTransacao()
		var compras []Conta
		somaPorFatura := map[string]Dinheiro{}
		var meses []string
		agora := m.agora().UnixMilli()
		for i := range p.parcelas {
			mes := mesmaFatura(base, i)
			if _, ok := somaPorFatura[mes]; !ok {
				meses = append(meses, mes)
			}
			somaPorFatura[mes] += valores[i]
			d := p.data.MaisMeses(i).String()
			compra := Conta{ID: uuid.NewString(), Tipo: Despesa, Valor: valores[i], Descricao: p.descricao,
				CategoriaID: p.categoriaID, Categoria: p.categoria, Situacao: Pago, DataVencimento: d, DataPagamento: d,
				CriadoEm: agora, CentroDeCustoID: p.centroDeCustoID, CentroDeCustoNome: p.centroDeCusto,
				FornecedorOuClienteID: p.fornecedorID, FornecedorOuClienteNome: p.fornecedor, ContaBancariaID: c.ID,
				CartaoID: c.ID, Fatura: mes, FormaDePagamento: TipoCartao, Etiquetas: p.etiquetas}
			if parcelamento != "" {
				compra.ParcelamentoID, compra.Parcela, compra.Parcelas = parcelamento, i+1, p.parcelas
				compra.Descricao = p.descricao + " (" + strconv.Itoa(i+1) + "/" + strconv.Itoa(p.parcelas) + ")"
			}
			compras = append(compras, compra)
		}
		type faturaLida struct {
			atual  Conta
			existe bool
		}
		lidas := map[string]faturaLida{}
		novas := int64(len(compras))
		for _, mes := range meses {
			f, ok, err := m.conta(ctx, e, idDaFatura(c.ID, mes))
			if err != nil {
				return nil, err
			}
			if ok && f.Situacao == Pago {
				_, venc := datasDaFatura(c, mes)
				return nil, regra("FATURA_PAGA", "A fatura que vence em "+dataBr(venc)+" já foi paga. "+
					"Lance a compra com outra data.")
			}
			if ok && f.Situacao == Cancelado {
				return nil, regra("FATURA_PAGA", "A fatura de "+mes+" foi cancelada.")
			}
			lidas[mes] = faturaLida{atual: f, existe: ok}
			if !ok {
				novas++
			}
		}
		primeiro, err := m.numerar(ctx, e, t, novas)
		if err != nil {
			return nil, err
		}
		for i := range compras {
			compras[i].Numero = primeiro
			primeiro++
			if err := m.trocarConta(ctx, t, e, nil, compras[i]); err != nil {
				return nil, err
			}
		}
		for _, mes := range meses {
			lida := lidas[mes]
			if lida.existe {
				novo := lida.atual
				novo.Valor += somaPorFatura[mes]
				novo.Versao = lida.atual.Versao + 1
				atual := lida.atual
				if err := m.trocarConta(ctx, t, e, &atual, novo); err != nil {
					return nil, err
				}
				continue
			}
			_, venc := datasDaFatura(c, mes)
			fatura := Conta{ID: idDaFatura(c.ID, mes), Numero: primeiro, Tipo: Despesa, Valor: somaPorFatura[mes],
				Descricao: "Fatura " + c.Nome + " " + mes[5:] + "/" + mes[:4], CategoriaID: categoriaFatura.ID,
				Categoria: categoriaFatura.Nome, Situacao: Pendente, DataVencimento: venc.String(), CriadoEm: agora,
				FaturaDe: c.ID, Fatura: mes, Competencia: mes}
			primeiro++
			if err := m.trocarConta(ctx, t, e, nil, fatura); err != nil {
				return nil, err
			}
		}
		if parcelamento != "" {
			ids := make([]string, len(compras))
			for i, x := range compras {
				ids[i] = x.ID
			}
			item, err := m.item(e, skParcelamento(parcelamento), Parcelamento{ID: parcelamento, IDs: ids}, nil)
			if err != nil {
				return nil, err
			}
			t.gravar(item, naoExiste, nil)
		}
		if p.extra != nil {
			p.extra(t, compras)
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			continue
		}
		return compras, err
	}
}

func dataBr(d Data) string {
	s := d.String()
	return s[8:10] + "/" + s[5:7] + "/" + s[:4]
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP

type pedidoDeCompra struct {
	Descricao             string         `json:"descricao" validate:"naovazio,max=200" msg:"naovazio:descrição é obrigatória|max:descrição deve ter no máximo 200 caracteres"`
	Valor                 valorInformado `json:"valor"`
	Data                  Data           `json:"data"`
	Categoria             string         `json:"categoria" validate:"naovazio" msg:"naovazio:categoria é obrigatória"`
	Parcelas              *int           `json:"parcelas"`
	CentroDeCustoID       *idJSON        `json:"centroDeCustoId"`
	FornecedorOuClienteID *idJSON        `json:"fornecedorOuClienteId"`
	Etiquetas             []string       `json:"etiquetas"`
}

func (p *pedidoDeCompra) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "valor é obrigatório",
		msgSinal: "valor deve ser maior que zero"}.conferir(p.Valor)
	if p.Parcelas != nil && (*p.Parcelas < 1 || *p.Parcelas > parcelasNoCartao) {
		campos = append(campos, erros.CampoInvalido{Campo: "parcelas",
			Mensagem: "informe de 1 a " + strconv.Itoa(parcelasNoCartao) + " parcelas"})
	}
	return campos
}

// registrarCompra lança a compra no cartão (à vista ou parcelada) e devolve as parcelas.
func (m *Modulo) registrarCompra(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeCompra
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e, ctx := empresa(r), r.Context()
	c, err := m.cartao(ctx, e, id)
	if err != nil {
		return err
	}
	if !c.Ativa {
		return regra("CONTA_BANCARIA_INATIVA", "O cartão "+c.Nome+" está desativado.")
	}
	cat, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, Despesa)
	if err != nil {
		return err
	}
	var vinculos Conta
	if err := m.vincular(ctx, e, &vinculos, p.CentroDeCustoID.texto(), p.FornecedorOuClienteID.texto()); err != nil {
		return err
	}
	etiquetas, err := normalizarEtiquetas(p.Etiquetas)
	if err != nil {
		return err
	}
	data := p.Data
	if data.Zero() {
		data = m.hoje()
	}
	parcelas := 1
	if p.Parcelas != nil {
		parcelas = *p.Parcelas
	}
	compras, err := m.lancarCompras(ctx, e, c, compraNoCartao{descricao: espacosUnicos(p.Descricao),
		valor: p.Valor.centavos, data: data, categoriaID: cat.ID, categoria: cat.Nome,
		centroDeCustoID: vinculos.CentroDeCustoID, centroDeCusto: vinculos.CentroDeCustoNome,
		fornecedorID: vinculos.FornecedorOuClienteID, fornecedor: vinculos.FornecedorOuClienteNome,
		etiquetas: etiquetas, parcelas: parcelas})
	if err != nil {
		return err
	}
	resposta := make([]respostaDaConta, 0, len(compras))
	for _, x := range compras {
		resposta = append(resposta, deConta(e, x))
	}
	return web.JSON(w, http.StatusCreated, resposta)
}

// cancelarCompra cancela a compra inteira: as parcelas que estão em fatura não paga (a fatura diminui junto).
// Parcela em fatura paga fica (o dinheiro já saiu).
func (m *Modulo) cancelarCompra(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	contaID, err := idDoCaminho(r, "contaId")
	if err != nil {
		return err
	}
	e, ctx := empresa(r), r.Context()
	c, err := m.cartao(ctx, e, id)
	if err != nil {
		return err
	}
	for tentativa := 1; ; tentativa++ {
		compra, ok, err := m.conta(ctx, e, contaID)
		if err != nil {
			return err
		}
		if !ok || compra.CartaoID != c.ID {
			return erroContaNaoEncontrada(contaID)
		}
		parcelas := []Conta{compra}
		if compra.ParcelamentoID != "" {
			var pc Parcelamento
			if _, err := m.obter(ctx, e, skParcelamento(compra.ParcelamentoID), &pc); err != nil {
				return err
			}
			parcelas = parcelas[:0]
			for _, pid := range pc.IDs {
				x, ok, err := m.conta(ctx, e, pid)
				if err != nil {
					return err
				}
				if ok {
					parcelas = append(parcelas, x)
				}
			}
		}
		t := m.novaTransacao()
		menos := map[string]Dinheiro{}
		canceladas := 0
		faturas := map[string]Conta{}
		for _, x := range parcelas {
			if x.Situacao == Cancelado {
				continue
			}
			f, ok, err := m.conta(ctx, e, idDaFatura(c.ID, x.Fatura))
			if err != nil {
				return err
			}
			if ok && f.Situacao == Pago {
				continue
			}
			if ok {
				faturas[x.Fatura] = f
			}
			novo := x
			novo.Situacao, novo.Versao = Cancelado, x.Versao+1
			atual := x
			if err := m.trocarConta(ctx, t, e, &atual, novo); err != nil {
				return err
			}
			menos[x.Fatura] += x.liquido()
			canceladas++
		}
		if canceladas == 0 {
			return regra("COMPRA_EM_FATURA_PAGA", "As parcelas desta compra já estão em faturas pagas (ou canceladas).")
		}
		meses := make([]string, 0, len(faturas))
		for mes := range faturas {
			meses = append(meses, mes)
		}
		sort.Strings(meses)
		for _, mes := range meses {
			f := faturas[mes]
			novo := f
			novo.Valor -= menos[mes]
			novo.Versao = f.Versao + 1
			if err := m.trocarConta(ctx, t, e, &f, novo); err != nil {
				return err
			}
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			continue
		}
		if err != nil {
			return err
		}
		return web.JSON(w, http.StatusOK, map[string]int{"canceladas": canceladas})
	}
}

type respostaDaFatura struct {
	Mes        string   `json:"mes"`
	Fechamento Data     `json:"fechamento"`
	Vencimento Data     `json:"vencimento"`
	Valor      Dinheiro `json:"valor"`
	Situacao   string   `json:"situacao"`
	ContaID    string   `json:"contaId"`
	Numero     int64    `json:"numero"`
	Versao     int64    `json:"versao"`
	// DataPagamento e ContaBancariaID da fatura paga.
	DataPagamento   Data    `json:"dataPagamento"`
	ContaBancariaID *string `json:"contaBancariaId"`
}

func (m *Modulo) deFatura(c ContaBancaria, f Conta) respostaDaFatura {
	fechamento, vencimento := datasDaFatura(c, f.Fatura)
	return respostaDaFatura{Mes: f.Fatura, Fechamento: fechamento, Vencimento: vencimento, Valor: f.liquido(),
		Situacao: situacaoDaFatura(c, f, m.hoje()), ContaID: f.ID, Numero: f.Numero, Versao: f.Versao,
		DataPagamento: dataGravada(f.DataPagamento), ContaBancariaID: nulo(f.ContaBancariaID)}
}

// listarFaturas devolve as faturas do cartão (de um ano atrás a um ano à frente), da mais nova à mais antiga.
func (m *Modulo) listarFaturas(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e, ctx := empresa(r), r.Context()
	c, err := m.cartao(ctx, e, id)
	if err != nil {
		return err
	}
	hoje := m.hoje()
	contas, err := m.contasDoPeriodo(ctx, e, filtro{inicio: hoje.PrimeiroDoMes().MaisMeses(-12),
		fim: hoje.MaisMeses(14).UltimoDoMes()})
	if err != nil {
		return err
	}
	resposta := []respostaDaFatura{}
	for _, f := range contas {
		if f.FaturaDe == c.ID && f.Situacao != Cancelado {
			resposta = append(resposta, m.deFatura(c, f))
		}
	}
	sort.SliceStable(resposta, func(i, j int) bool { return resposta[i].Mes > resposta[j].Mes })
	return web.JSON(w, http.StatusOK, resposta)
}

type respostaDaFaturaComCompras struct {
	respostaDaFatura
	Compras []respostaDaConta `json:"compras"`
}

// buscarFatura devolve a fatura do mês com as compras dela (a mais recente primeiro). Fatura sem compra ainda =
// 404 FATURA_NAO_ENCONTRADA.
func (m *Modulo) buscarFatura(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	mes := strings.TrimSpace(r.PathValue("mes"))
	if _, ok := lerMes(mes); !ok {
		return parametroInvalido("Mês inválido. Use AAAA-MM.")
	}
	e, ctx := empresa(r), r.Context()
	c, err := m.cartao(ctx, e, id)
	if err != nil {
		return err
	}
	f, ok, err := m.conta(ctx, e, idDaFatura(c.ID, mes))
	if err != nil {
		return err
	}
	if !ok {
		return naoEncontrado("FATURA_NAO_ENCONTRADA", "O cartão não tem fatura em "+mes+".")
	}
	// as compras da fatura têm data entre dois meses antes do vencimento e o vencimento (parcela inclusive)
	inicio := primeiroDoMes(mes).MaisMeses(-2)
	contas, err := m.contasDoPeriodo(ctx, e, filtro{inicio: inicio, fim: primeiroDoMes(mes).UltimoDoMes()})
	if err != nil {
		return err
	}
	compras := []respostaDaConta{}
	sort.SliceStable(contas, func(i, j int) bool { return contas[i].DataVencimento > contas[j].DataVencimento })
	for _, x := range contas {
		if x.CartaoID == c.ID && x.Fatura == mes && x.Situacao != Cancelado {
			compras = append(compras, deConta(e, x))
		}
	}
	return web.JSON(w, http.StatusOK, respostaDaFaturaComCompras{respostaDaFatura: m.deFatura(c, f), Compras: compras})
}

// lancarLinhaDoCartao lança a linha do extrato (OFX da fatura) do cartão como compra à vista na data dela, na fatura
// em que cai, e concilia a linha. Crédito na fatura (o pagamento, um estorno) não vira compra: ignore-o.
func (m *Modulo) lancarLinhaDoCartao(w http.ResponseWriter, r *http.Request, c ContaBancaria, l LinhaDoExtrato,
	p pedidoDeLancamentoDoExtrato) error {
	if l.Valor >= 0 {
		return regra("CREDITO_NO_CARTAO", "Crédito na fatura (o pagamento dela ou um estorno) não é compra: ignore-o.")
	}
	e, ctx := empresa(r), r.Context()
	cat, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, Despesa)
	if err != nil {
		return err
	}
	var vinculos Conta
	if err := m.vincular(ctx, e, &vinculos, p.CentroDeCustoID.texto(), p.FornecedorOuClienteID.texto()); err != nil {
		return err
	}
	descricao := l.Descricao
	if d := vazioNulo(p.Descricao); d != nil {
		descricao = espacosUnicos(*d)
	}
	data, _ := lerData(l.Data)
	compras, err := m.lancarCompras(ctx, e, c, compraNoCartao{descricao: descricao, valor: valorAbsoluto(l.Valor),
		data: data, categoriaID: cat.ID, categoria: cat.Nome, centroDeCustoID: vinculos.CentroDeCustoID,
		centroDeCusto: vinculos.CentroDeCustoNome, fornecedorID: vinculos.FornecedorOuClienteID,
		fornecedor: vinculos.FornecedorOuClienteNome, parcelas: 1,
		extra: func(t *transacao, compras []Conta) {
			m.mudarLinha(t, e, l, LinhaPendente, LinhaConciliada, compras[0].ID)
		}})
	if err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroLinhaJaResolvida()
		}
		return err
	}
	l.Situacao, l.ContaID = LinhaConciliada, compras[0].ID
	return web.JSON(w, http.StatusCreated, deLinha(l, nil))
}
