package orcamentos

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	contratosapi "github.com/odanielbarbosa/modul-api/internal/contratos/api"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// ---------------------------------------------------------------------------------------------------------------
// Ganhos e perdas

type totalDoResultado struct {
	Quantidade int      `json:"quantidade"`
	Valor      Dinheiro `json:"valor"`
}

type motivoDoResultado struct {
	Motivo     string   `json:"motivo"`
	Quantidade int      `json:"quantidade"`
	Valor      Dinheiro `json:"valor"`
}

type concorrenteDoResultado struct {
	Nome       string `json:"nome"`
	Quantidade int    `json:"quantidade"`
}

type respostaDosResultados struct {
	De       *string          `json:"de"`
	Ate      *string          `json:"ate"`
	Ganhos   totalDoResultado `json:"ganhos"`
	Perdidos totalDoResultado `json:"perdidos"`
	// TaxaDeConversao em % (ganhos ÷ fechados, sem casas); nulo sem nenhum fechado.
	TaxaDeConversao *int                     `json:"taxaDeConversao"`
	Motivos         []motivoDoResultado      `json:"motivos"`
	Concorrentes    []concorrenteDoResultado `json:"concorrentes"`
}

// resultados resume os ganhos e as perdas fechados no período (?de=&ate=, pela data do fechamento), com os motivos
// das perdas e os concorrentes que mais levaram.
func (m *Modulo) resultados(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	de, ate, responsavel := c.data("de"), c.data("ate"), c.texto("responsavelId")
	if c.err != nil {
		return c.err
	}
	todos, err := m.todos(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	res := respostaDosResultados{De: nulo(de), Ate: nulo(ate), Motivos: []motivoDoResultado{},
		Concorrentes: []concorrenteDoResultado{}}
	porMotivo := map[string]*motivoDoResultado{}
	for _, mo := range motivos {
		res.Motivos = append(res.Motivos, motivoDoResultado{Motivo: mo})
	}
	for i := range res.Motivos {
		porMotivo[res.Motivos[i].Motivo] = &res.Motivos[i]
	}
	concorrentes := map[string]*concorrenteDoResultado{}
	for _, o := range todos {
		if !fechada(o.Etapa) || (de != "" && o.FechadoEm < de) || (ate != "" && o.FechadoEm > ate) ||
			(responsavel != "" && o.ResponsavelID != responsavel) {
			continue
		}
		if o.Etapa == Ganho {
			res.Ganhos.Quantidade++
			res.Ganhos.Valor += Dinheiro(o.Total)
			continue
		}
		res.Perdidos.Quantidade++
		res.Perdidos.Valor += Dinheiro(o.Total)
		if mo := porMotivo[o.MotivoDaPerda]; mo != nil {
			mo.Quantidade++
			mo.Valor += Dinheiro(o.Total)
		}
		if o.Concorrente != "" {
			chave := semAcento(o.Concorrente)
			if concorrentes[chave] == nil {
				concorrentes[chave] = &concorrenteDoResultado{Nome: o.Concorrente}
			}
			concorrentes[chave].Quantidade++
		}
	}
	if fechados := res.Ganhos.Quantidade + res.Perdidos.Quantidade; fechados > 0 {
		taxa := (res.Ganhos.Quantidade*100 + fechados/2) / fechados
		res.TaxaDeConversao = &taxa
	}
	for _, c := range concorrentes {
		res.Concorrentes = append(res.Concorrentes, *c)
	}
	slices.SortFunc(res.Concorrentes, func(a, b concorrenteDoResultado) int {
		if d := cmp.Compare(b.Quantidade, a.Quantidade); d != 0 {
			return d
		}
		return cmp.Compare(semAcento(a.Nome), semAcento(b.Nome))
	})
	return web.JSON(w, http.StatusOK, res)
}

// concorrentes são os nomes de concorrente já usados nas perdas (a sugestão do campo), sem repetir, em ordem.
func (m *Modulo) concorrentes(w http.ResponseWriter, r *http.Request) error {
	todos, err := m.todos(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	vistos := map[string]bool{}
	nomes := []string{}
	for _, o := range todos {
		if chave := semAcento(o.Concorrente); chave != "" && !vistos[chave] {
			vistos[chave] = true
			nomes = append(nomes, o.Concorrente)
		}
	}
	slices.SortFunc(nomes, func(a, b string) int { return cmp.Compare(semAcento(a), semAcento(b)) })
	return web.JSON(w, http.StatusOK, nomes)
}

type respostaDaPessoa struct {
	ID   string `json:"id"`
	Nome string `json:"nome"`
}

// responsaveis são as pessoas ativas da empresa que podem cuidar de orçamentos (com ORCAMENTOS_EDITAR).
func (m *Modulo) responsaveis(w http.ResponseWriter, r *http.Request) error {
	pessoas, err := m.usuarios.AtivosComAcesso(r.Context(), empresa(r), AcessoEditar)
	if err != nil {
		return err
	}
	lista := make([]respostaDaPessoa, 0, len(pessoas))
	for _, p := range pessoas {
		lista = append(lista, respostaDaPessoa(p))
	}
	return web.JSON(w, http.StatusOK, lista)
}

// ---------------------------------------------------------------------------------------------------------------
// Modelo (textos padrão da empresa)

const (
	skModelo        = "MODELO"
	validadePadrao  = 15
	maximaValidade  = 365
	maximoDoRodape  = 500
	modeloCondicoes = "50% na aprovação e 50% na entrega."
)

// Modelo são os textos que pré-preenchem o orçamento novo e o rodapé da proposta.
type Modelo struct {
	CondicoesDePagamento string `dynamodbav:"condicoesDePagamento" json:"condicoesDePagamento"`
	Observacoes          string `dynamodbav:"observacoes" json:"observacoes"`
	Rodape               string `dynamodbav:"rodape" json:"rodape"`
	ValidadeEmDias       int    `dynamodbav:"validadeEmDias" json:"validadeEmDias"`
	Versao               int64  `dynamodbav:"versao" json:"versao"`
}

func (m *Modulo) modelo(r *http.Request) (Modelo, error) {
	md := Modelo{CondicoesDePagamento: modeloCondicoes, ValidadeEmDias: validadePadrao}
	_, err := m.obter(r.Context(), empresa(r), skModelo, &md)
	return md, err
}

func (m *Modulo) lerModelo(w http.ResponseWriter, r *http.Request) error {
	md, err := m.modelo(r)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, md)
}

type corpoDoModelo struct {
	CondicoesDePagamento string `json:"condicoesDePagamento"`
	Observacoes          string `json:"observacoes"`
	Rodape               string `json:"rodape"`
	ValidadeEmDias       *int   `json:"validadeEmDias"`
	Versao               *int64 `json:"versao"`
}

func (m *Modulo) salvarModelo(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoModelo
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	md, err := m.modelo(r)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, md.Versao); err != nil {
		return err
	}
	if md.CondicoesDePagamento, err = textoLimitado("condicoesDePagamento", corpo.CondicoesDePagamento, maximoDoTexto,
		false, ""); err != nil {
		return err
	}
	if md.Observacoes, err = textoLimitado("observacoes", corpo.Observacoes, maximoDoTexto, false, ""); err != nil {
		return err
	}
	if md.Rodape, err = textoLimitado("rodape", corpo.Rodape, maximoDoRodape, false, ""); err != nil {
		return err
	}
	if corpo.ValidadeEmDias == nil || *corpo.ValidadeEmDias < 1 || *corpo.ValidadeEmDias > maximaValidade {
		return campoInvalido("validadeEmDias", "Informe de 1 a "+strconv.Itoa(maximaValidade)+" dias.")
	}
	md.ValidadeEmDias = *corpo.ValidadeEmDias
	lida := md.Versao
	md.Versao++
	e := empresa(r)
	item, err := m.item(e, skModelo, md)
	if err != nil {
		return err
	}
	in := &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item}
	if lida == 0 {
		in.ConditionExpression = aws.String(naoExiste)
	} else {
		cond, valores := versaoIgual(lida)
		in.ConditionExpression, in.ExpressionAttributeValues = aws.String(cond), valores
	}
	if _, err := m.c.Gravar(r.Context(), in); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	return web.JSON(w, http.StatusOK, md)
}

// ---------------------------------------------------------------------------------------------------------------
// Proposta (a página de impressão do front vira o PDF)

type respostaDaEmpresa struct {
	Nome        string  `json:"nome"`
	RazaoSocial string  `json:"razaoSocial"`
	Cnpj        *string `json:"cnpj"`
	Telefone    *string `json:"telefone"`
	Endereco    *string `json:"endereco"`
	// LogoAtualizadoEm: versão do logo (null = sem logo); a imagem vem de GET /minha-empresa/logo.
	LogoAtualizadoEm *time.Time `json:"logoAtualizadoEm"`
}

type respostaDaProposta struct {
	Orcamento respostaDoOrcamento `json:"orcamento"`
	Empresa   respostaDaEmpresa   `json:"empresa"`
	Rodape    *string             `json:"rodape"`
	// TotalEmReais é o total pronto para imprimir ("R$ 1.500,00").
	TotalEmReais string `json:"totalEmReais"`
}

func (m *Modulo) proposta(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	o, err := m.orcamento(ctx, e, id)
	if err != nil {
		return err
	}
	md, err := m.modelo(r)
	if err != nil {
		return err
	}
	var dados DadosDaEmpresa
	if m.empresas != nil {
		if dados, _, err = m.empresas.Dados(ctx, e); err != nil {
			return err
		}
	}
	nome := dados.NomeFantasia
	if nome == "" {
		nome = dados.RazaoSocial
	}
	emp := respostaDaEmpresa{Nome: nome, RazaoSocial: dados.RazaoSocial, Telefone: nulo(dados.Telefone),
		Endereco: nulo(dados.Endereco), LogoAtualizadoEm: dados.LogoAtualizadoEm}
	if dados.Cnpj != "" {
		emp.Cnpj = nulo(documentoFormatado(dados.Cnpj))
	}
	return web.JSON(w, http.StatusOK, respostaDaProposta{Orcamento: deOrcamento(o, m.hoje()), Empresa: emp,
		Rodape: nulo(md.Rodape), TotalEmReais: Dinheiro(o.Total).reais()})
}

// ---------------------------------------------------------------------------------------------------------------
// Ganhou → vira contrato

type corpoDoContrato struct {
	// AbrirObra: com o Financeiro na empresa, abre também a obra (centro de custo) e liga o contrato a ela. Sem o
	// Financeiro, é ignorado (o contrato sai como antes).
	AbrirObra bool   `json:"abrirObra"`
	Versao    *int64 `json:"versao"`
}

// idDaObra é o id da obra (centro de custo) do orçamento, sempre o mesmo: repetir nunca abre duas obras.
func idDaObra(orcamentoID string) string {
	return uuid.NewSHA1(uuid.MustParse("0b8e2f4a-7d3c-4e59-8a1f-3c6d9e2b7a40"), []byte(orcamentoID)).String()
}

// obrasDisponiveis é a porta do Financeiro se a empresa tem o módulo (nil = sem Financeiro).
func (m *Modulo) obrasDisponiveis(ctx context.Context, e tenant.EmpresaID) (financeiroapi.ObrasDoOrcamento, error) {
	if m.obras == nil {
		return nil, nil
	}
	ok, err := m.licencas.Vigente(ctx, e, ModuloFinanceiro)
	if err != nil || !ok {
		return nil, err
	}
	return m.obras, nil
}

func exigirAcessoAoFinanceiro(r *http.Request) error {
	if u := usuario(r); u.Tem(AcessoVisualizarFinanceiro) || u.Tem(AcessoEditarFinanceiro) {
		return nil
	}
	return erros.Novo(erros.AcessoNegado, prefixoDosCodigos+"SEM_ACESSO_AO_FINANCEIRO",
		"Você não tem acesso ao Financeiro para abrir a obra. Peça ao gestor da empresa.")
}

// abrirObraNoFinanceiro abre (ou acha, se já foi aberta) a obra do orçamento no Financeiro.
func (m *Modulo) abrirObraNoFinanceiro(ctx context.Context, e tenant.EmpresaID, obras financeiroapi.ObrasDoOrcamento,
	o Orcamento) (string, error) {
	obra, err := obras.AbrirObraDoOrcamento(ctx, e, financeiroapi.NovaObra{
		ID: idDaObra(o.ID), Nome: o.Titulo, Referencia: "orçamento nº " + strconv.FormatInt(o.Numero, 10),
		Cliente: o.ClienteNome, Centavos: o.Total, DataInicio: m.hoje(),
	})
	return obra.ID, err
}

// idDoContrato é o id do contrato do orçamento, sempre o mesmo: repetir depois de uma falha no meio não cria outro.
func idDoContrato(orcamentoID string) string {
	return uuid.NewSHA1(uuid.MustParse("6f1c3b7e-4c1a-4f0e-9a43-0f6b8a2d5e11"), []byte(orcamentoID)).String()
}

// criarContrato cria, no módulo Contratos, o contrato do orçamento ganho (cliente, objeto, valor e os itens nas
// observações) e guarda o id dele no orçamento.
func (m *Modulo) criarContrato(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoContrato
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	o, err := m.orcamento(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, o.Versao); err != nil {
		return err
	}
	if o.ContratoID != "" {
		return erros.Novo(erros.Conflito, prefixoDosCodigos+"CONTRATO_JA_CRIADO", "Este orçamento já virou contrato.")
	}
	if o.Etapa != Ganho {
		return regra("ORCAMENTO_NAO_GANHO", "Só o orçamento ganho vira contrato. Marque como ganho primeiro.")
	}
	contratos := m.contratos
	if contratos != nil {
		if ok, err := m.licencas.Vigente(ctx, e, ModuloContratos); err != nil {
			return err
		} else if !ok {
			contratos = nil
		}
	}
	if contratos == nil {
		return regra("CONTRATOS_INDISPONIVEL", "Para criar o contrato, a empresa precisa do módulo Contratos.")
	}
	if !usuario(r).Tem(AcessoEditarContratos) {
		return erros.Novo(erros.AcessoNegado, prefixoDosCodigos+"SEM_ACESSO_A_CONTRATOS",
			"Você não tem acesso para criar contratos. Peça ao gestor da empresa.")
	}
	abriuObra := false
	if corpo.AbrirObra && o.CentroDeCustoID == "" {
		obras, err := m.obrasDisponiveis(ctx, e)
		if err != nil {
			return err
		}
		if obras != nil {
			if err := exigirAcessoAoFinanceiro(r); err != nil {
				return err
			}
			if o.CentroDeCustoID, err = m.abrirObraNoFinanceiro(ctx, e, obras, o); err != nil {
				return err
			}
			abriuObra = true
		}
	}
	total := o.Total
	criado, err := contratos.CriarContratoComCliente(ctx, e, contratosapi.NovoContrato{
		ID: idDoContrato(o.ID), Titulo: o.Titulo, ParteNome: o.ClienteNome, ParteDocumento: o.ClienteDocumento,
		ParteEmail: o.ClienteEmail, Centavos: &total, DataInicio: m.hoje(), Observacoes: observacoesDoContrato(o),
		CentroDeCustoID: o.CentroDeCustoID,
	})
	if err != nil {
		return err
	}
	quem := m.quem(r)
	o.ContratoID, o.ContratoNumero = criado.ID, criado.Numero
	agora := m.agora().UnixMilli()
	if abriuObra {
		o.anotar(Mudanca{Em: agora, UsuarioID: quem.ID, UsuarioNome: quem.Nome, Descricao: "Abriu a obra no Financeiro"})
	}
	o.anotar(Mudanca{Em: agora, UsuarioID: quem.ID, UsuarioNome: quem.Nome,
		Descricao: "Criou o contrato nº " + strconv.FormatInt(criado.Numero, 10)})
	if err := m.salvar(ctx, e, &o); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deOrcamento(o, m.hoje()))
}

type corpoDaObra struct {
	Versao *int64 `json:"versao"`
}

// abrirObra abre a obra no Financeiro para o orçamento ganho que ainda não tem (com ou sem contrato; com contrato,
// liga o contrato a ela). Repetir nunca abre outra: o id da obra é sempre o mesmo para o orçamento.
func (m *Modulo) abrirObra(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaObra
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	o, err := m.orcamento(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, o.Versao); err != nil {
		return err
	}
	if o.CentroDeCustoID != "" {
		return erros.Novo(erros.Conflito, prefixoDosCodigos+"OBRA_JA_ABERTA", "A obra deste orçamento já foi aberta.")
	}
	if o.Etapa != Ganho {
		return regra("ORCAMENTO_NAO_GANHO", "Só o orçamento ganho abre a obra. Marque como ganho primeiro.")
	}
	obras, err := m.obrasDisponiveis(ctx, e)
	if err != nil {
		return err
	}
	if obras == nil {
		return regra("FINANCEIRO_INDISPONIVEL", "Para abrir a obra, a empresa precisa do módulo Financeiro.")
	}
	if err := exigirAcessoAoFinanceiro(r); err != nil {
		return err
	}
	if o.CentroDeCustoID, err = m.abrirObraNoFinanceiro(ctx, e, obras, o); err != nil {
		return err
	}
	if o.ContratoID != "" && m.contratos != nil {
		if ok, err := m.licencas.Vigente(ctx, e, ModuloContratos); err != nil {
			return err
		} else if ok {
			if err := m.contratos.LigarCentroDeCusto(ctx, e, o.ContratoID, o.CentroDeCustoID); err != nil {
				return err
			}
		}
	}
	quem := m.quem(r)
	o.anotar(Mudanca{Em: m.agora().UnixMilli(), UsuarioID: quem.ID, UsuarioNome: quem.Nome,
		Descricao: "Abriu a obra no Financeiro"})
	if err := m.salvar(ctx, e, &o); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deOrcamento(o, m.hoje()))
}

// observacoesDoContrato: de onde veio, os itens e as condições (até o limite das observações do contrato).
func observacoesDoContrato(o Orcamento) string {
	var b strings.Builder
	b.WriteString("Criado a partir do orçamento nº " + strconv.FormatInt(o.Numero, 10) + ".")
	if len(o.Itens) > 0 {
		b.WriteString("\nItens:")
		for _, it := range o.Itens {
			b.WriteString("\n- " + it.Descricao + ": " + decimalTexto(it.Quantidade, 3, true) + " " + it.Unidade +
				" × " + Dinheiro(it.ValorUnitario).reais() + " = " + Dinheiro(it.Total).reais())
		}
	}
	if o.Desconto > 0 {
		b.WriteString("\nDesconto: " + Dinheiro(o.Desconto).reais())
	}
	if o.CondicoesDePagamento != "" {
		b.WriteString("\nCondições de pagamento: " + o.CondicoesDePagamento)
	}
	texto := []rune(b.String())
	if len(texto) > 2000 {
		texto = append(texto[:1997], []rune("...")...)
	}
	return string(texto)
}
