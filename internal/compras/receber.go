package compras

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	estoqueapi "github.com/odanielbarbosa/modul-api/internal/estoque/api"
)

const maximoDeParcelas = 60

type corpoDaParcela struct {
	Vencimento string  `json:"vencimento"`
	Valor      decimal `json:"valor"`
}

type corpoDaConta struct {
	Categoria string `json:"categoria"`
	// CentroDeCustoID: ausente = o do pedido; vazio = sem centro.
	CentroDeCustoID *string          `json:"centroDeCustoId"`
	Parcelas        []corpoDaParcela `json:"parcelas"`
}

type corpoDoRecebimento struct {
	// Data em que chegou (vazio = hoje).
	Data       string `json:"data"`
	NumeroNota string `json:"numeroNota"`
	// NoEstoque grava a entrada com nota no Estoque (exige o Estoque e todos os itens ligados a materiais).
	NoEstoque bool `json:"noEstoque"`
	// LocalID onde o material chegou (vazio = o do pedido). Só com NoEstoque.
	LocalID string `json:"localId"`
	// Conta a pagar gerada junto com a entrada (só com NoEstoque; nil = não gera).
	Conta  *corpoDaConta `json:"conta"`
	Versao *int64        `json:"versao"`
}

// idDaEntrada é o id da entrada do pedido no Estoque, sempre o mesmo: repetir depois de uma falha no meio não grava
// outra entrada.
func idDaEntrada(pedidoID string) string {
	return uuid.NewSHA1(uuid.MustParse("2b8f4e61-93d2-4c7a-b1e5-7d0c6a9f3e42"), []byte(pedidoID)).String()
}

// receberPedido marca o pedido aprovado como recebido e, com o Estoque, grava a entrada com nota (e a conta a pagar,
// se pedida). Repetir no recebido devolve o pedido como está.
func (m *Modulo) receberPedido(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoRecebimento
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	p, err := m.pedido(ctx, e, id)
	if err != nil {
		return err
	}
	if p.Situacao == Recebido {
		return web.JSON(w, http.StatusOK, dePedido(p, m.hoje()))
	}
	if err := exigirVersao(corpo.Versao, p.Versao); err != nil {
		return err
	}
	if p.Situacao != Aprovado {
		return regra("PEDIDO_NAO_APROVADO", "Só o pedido aprovado pode ser recebido. Este está "+
			strings.ToLower(nomesDasSituacoes[p.Situacao])+".")
	}
	data := strings.TrimSpace(corpo.Data)
	if data == "" {
		data = m.hoje()
	}
	if !dataValida(data) {
		return campoInvalido("data", "Data inválida.")
	}
	if data > m.hoje() {
		return campoInvalido("data", "A data em que chegou não pode ser no futuro.")
	}
	nota, err := textoLimitado("numeroNota", corpo.NumeroNota, maximoDaNota, false, "")
	if err != nil {
		return err
	}
	var entrada estoqueapi.EntradaRegistrada
	if corpo.NoEstoque {
		if entrada, err = m.entrarNoEstoque(r, p, corpo, data, nota); err != nil {
			return err
		}
	} else if corpo.Conta != nil {
		return campoInvalido("conta", "A conta a pagar sai junto com a entrada no Estoque.")
	}
	quem := m.quem(r)
	p.Situacao, p.RecebidoEm, p.NumeroNota, p.EntradaID, p.ContaIDs = Recebido, data, nota, entrada.ID, entrada.ContaIDs
	if corpo.NoEstoque && strings.TrimSpace(corpo.LocalID) != "" {
		p.LocalID = strings.TrimSpace(corpo.LocalID)
	}
	descricao := "Recebeu o pedido"
	if entrada.ID != "" {
		descricao += " e deu entrada no Estoque"
		if len(entrada.ContaIDs) > 0 {
			descricao += " com a conta a pagar"
		}
	}
	p.anotar(Mudanca{Em: m.agora().UnixMilli(), Para: Recebido, UsuarioID: quem.ID, UsuarioNome: quem.Nome,
		Descricao: descricao})
	if err := m.salvarPedido(ctx, e, &p); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, dePedido(p, m.hoje()))
}

// entrarNoEstoque confere e grava a entrada com nota do pedido no Estoque.
func (m *Modulo) entrarNoEstoque(r *http.Request, p Pedido, corpo corpoDoRecebimento, data, nota string) (estoqueapi.EntradaRegistrada, error) {
	ctx, e := r.Context(), empresa(r)
	var nada estoqueapi.EntradaRegistrada
	if m.estoque == nil {
		return nada, regra("ESTOQUE_INDISPONIVEL", "Dar entrada no Estoque exige o módulo Estoque.")
	}
	ok, err := m.estoque.EstoqueLiberado(ctx, e)
	if err != nil {
		return nada, err
	}
	if !ok {
		return nada, regra("ESTOQUE_INDISPONIVEL", "Dar entrada no Estoque exige o módulo Estoque.")
	}
	if !usuario(r).Tem(AcessoEditarEstoque) {
		return nada, erros.Novo(erros.AcessoNegado, prefixoDosCodigos+"SEM_ACESSO_AO_ESTOQUE",
			"Para dar entrada no Estoque, você precisa poder editar o Estoque. Peça ao gestor da empresa.")
	}
	local := strings.TrimSpace(corpo.LocalID)
	if local == "" {
		local = p.LocalID
	}
	if local, err = idOpcional("localId", local); err != nil {
		return nada, err
	}
	if local == "" {
		return nada, campoInvalido("localId", "Escolha o local do estoque onde o material chegou.")
	}
	d := estoqueapi.EntradaDeCompra{ID: idDaEntrada(p.ID), LocalID: local, Data: data, NumeroNota: nota,
		FornecedorNome: p.Fornecedor.Nome, FornecedorDocumento: p.Fornecedor.Documento, Frete: p.Frete,
		Desconto: p.Desconto, Observacao: "Pedido de compra nº " + strconv.FormatInt(p.Numero, 10)}
	for i, it := range p.Itens {
		if it.MaterialID == "" {
			return nada, regra("ITEM_SEM_MATERIAL", "O item "+strconv.Itoa(i+1)+" ("+it.Descricao+") não está ligado "+
				"a um material do Estoque. Ligue cada item a um material (editando o pedido antes de aprovar) ou "+
				"receba sem dar entrada no Estoque.")
		}
		d.Itens = append(d.Itens, estoqueapi.ItemDaEntradaDeCompra{MaterialID: it.MaterialID,
			Quantidade: it.Quantidade, CustoUnitario: it.ValorUnitario})
	}
	if corpo.Conta != nil {
		if !usuario(r).Tem(AcessoEditarFinanceiro) {
			return nada, erros.Novo(erros.AcessoNegado, prefixoDosCodigos+"SEM_ACESSO_AO_FINANCEIRO",
				"Para gerar a conta a pagar, você precisa poder editar o Financeiro. Peça ao gestor da empresa.")
		}
		conta, err := m.contaDoRecebimento(p, *corpo.Conta)
		if err != nil {
			return nada, err
		}
		d.Conta = conta
	}
	return m.estoque.RegistrarEntradaDeCompra(ctx, e, d)
}

// contaDoRecebimento confere a conta a pagar: categoria (padrão Material), centro de custo e parcelas com data e
// valor (a soma igual ao total o Estoque confere).
func (m *Modulo) contaDoRecebimento(p Pedido, c corpoDaConta) (*estoqueapi.ContaDaEntradaDeCompra, error) {
	categoria, err := textoLimitado("conta.categoria", c.Categoria, 100, false, "")
	if err != nil {
		return nil, err
	}
	if categoria == "" {
		categoria = categoriaPadrao
	}
	centro := p.CentroDeCustoID
	if c.CentroDeCustoID != nil {
		if centro, err = idOpcional("conta.centroDeCustoId", *c.CentroDeCustoID); err != nil {
			return nil, err
		}
	}
	if len(c.Parcelas) == 0 {
		return nil, campoInvalido("conta.parcelas", "Informe ao menos uma parcela.")
	}
	if len(c.Parcelas) > maximoDeParcelas {
		return nil, campoInvalido("conta.parcelas", "Use no máximo "+strconv.Itoa(maximoDeParcelas)+" parcelas.")
	}
	conta := &estoqueapi.ContaDaEntradaDeCompra{CentroDeCustoID: centro, Categoria: categoria}
	var soma int64
	for i, pc := range c.Parcelas {
		campo := "conta.parcelas[" + strconv.Itoa(i) + "]."
		venc := strings.TrimSpace(pc.Vencimento)
		if !dataValida(venc) {
			return nil, campoInvalido(campo+"vencimento", "Data inválida.")
		}
		v, ok := pc.Valor.escalado(2)
		if !pc.Valor.presente || !ok || v <= 0 {
			return nil, campoInvalido(campo+"valor", "Informe um valor maior que zero.")
		}
		soma += v
		conta.Parcelas = append(conta.Parcelas, estoqueapi.ParcelaDaEntradaDeCompra{Vencimento: venc, Valor: v})
	}
	if soma != p.Total {
		return nil, campoInvalido("conta.parcelas", "As parcelas somam "+Dinheiro(soma).reais()+
			", mas o pedido é de "+Dinheiro(p.Total).reais()+".")
	}
	return conta, nil
}

// ---------------------------------------------------------------------------------------------------------------
// Pedido para imprimir

type respostaDaEmpresa struct {
	RazaoSocial      string  `json:"razaoSocial"`
	NomeFantasia     *string `json:"nomeFantasia"`
	Cnpj             *string `json:"cnpj"`
	Telefone         *string `json:"telefone"`
	Endereco         *string `json:"endereco"`
	LogoAtualizadoEm *string `json:"logoAtualizadoEm"`
}

type respostaDoDocumento struct {
	Pedido  respostaDoPedido  `json:"pedido"`
	Empresa respostaDaEmpresa `json:"empresa"`
}

// documentoDoPedido: o pedido e os dados da empresa, para a folha que vai ao fornecedor.
func (m *Modulo) documentoDoPedido(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	p, err := m.pedido(ctx, e, id)
	if err != nil {
		return err
	}
	resp := respostaDoDocumento{Pedido: dePedido(p, m.hoje())}
	if m.empresas != nil {
		dados, ok, err := m.empresas.Dados(ctx, e)
		if err != nil {
			return err
		}
		if ok {
			resp.Empresa = respostaDaEmpresa{RazaoSocial: dados.RazaoSocial, NomeFantasia: nulo(dados.NomeFantasia),
				Cnpj: nulo(dados.Cnpj), Telefone: nulo(dados.Telefone), Endereco: nulo(dados.Endereco)}
			if dados.LogoAtualizadoEm != nil {
				em := dados.LogoAtualizadoEm.UTC().Format(time.RFC3339Nano)
				resp.Empresa.LogoAtualizadoEm = &em
			}
		}
	}
	return web.JSON(w, http.StatusOK, resp)
}
