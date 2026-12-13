package licencas

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

type planoResposta struct {
	ID               string   `json:"id"`
	Codigo           string   `json:"codigo"`
	Nome             string   `json:"nome"`
	Descricao        *string  `json:"descricao"`
	Modulos          []string `json:"modulos"`
	LimiteDeUsuarios *int     `json:"limiteDeUsuarios"`
	// LimiteDeEmpresas: quantas empresas a conta pode ter (1 nos planos de antes do multiempresa).
	LimiteDeEmpresas int   `json:"limiteDeEmpresas"`
	Ativo            bool  `json:"ativo"`
	Padrao           bool  `json:"padrao"`
	Versao           int64 `json:"versao"`
	// PedidosDaLiaPorMes: saldo mensal de pedidos da Lia; nulo = o padrão do ambiente.
	PedidosDaLiaPorMes *int `json:"pedidosDaLiaPorMes"`
	// PrecoMensal e PrecoAnual (reais, 2 casas); nulo = não vendido nesse ciclo.
	PrecoMensal *Centavos `json:"precoMensal"`
	PrecoAnual  *Centavos `json:"precoAnual"`
	// PrecoMensalDepois: o mensal do 2º ano em diante; nulo = o mesmo do 1º.
	PrecoMensalDepois *Centavos         `json:"precoMensalDepois"`
	Destaque          bool              `json:"destaque"`
	Itens             []itemDoPlanoJSON `json:"itens"`
	OrdemNoSite       *int              `json:"ordemNoSite"`
	// PedidosDoPacoteDaLia e PrecoDoPacoteDaLia: o pacote extra da Lia à venda com o plano; nulos = nenhum.
	PedidosDoPacoteDaLia *int      `json:"pedidosDoPacoteDaLia"`
	PrecoDoPacoteDaLia   *Centavos `json:"precoDoPacoteDaLia"`
	// PrecoDaEmpresaExtra: o preço mensal de cada empresa além das do plano; nulo = não vende.
	PrecoDaEmpresaExtra *Centavos `json:"precoDaEmpresaExtra"`
}

// itemDoPlanoJSON: o item na API; precoMensal nulo = incluso, com valor = adicional por mês.
type itemDoPlanoJSON struct {
	Texto       string    `json:"texto"`
	PrecoMensal *Centavos `json:"precoMensal"`
}

func doItens(itens []ItemDoPlano) []itemDoPlanoJSON {
	lista := make([]itemDoPlanoJSON, 0, len(itens))
	for _, i := range itens {
		lista = append(lista, itemDoPlanoJSON{Texto: i.Texto, PrecoMensal: deCentavos(i.PrecoMensal)})
	}
	return lista
}

func doPlano(p Plano) planoResposta {
	modulos := p.Modulos
	if modulos == nil {
		modulos = []string{}
	}
	return planoResposta{ID: p.ID, Codigo: p.Codigo, Nome: p.Nome, Descricao: opcional(p.Descricao), Modulos: modulos,
		LimiteDeUsuarios: p.LimiteDeUsuarios, LimiteDeEmpresas: p.empresas(), Ativo: p.Ativo, Padrao: p.Padrao, Versao: p.Versao,
		PedidosDaLiaPorMes: p.PedidosDaLiaPorMes, PrecoMensal: deCentavos(p.PrecoMensal), PrecoAnual: deCentavos(p.PrecoAnual),
		PrecoMensalDepois: deCentavos(p.PrecoMensalDepois), Destaque: p.Destaque, Itens: doItens(p.Itens), OrdemNoSite: p.OrdemNoSite,
		PedidosDoPacoteDaLia: p.PedidosDoPacoteDaLia, PrecoDoPacoteDaLia: deCentavos(p.PrecoDoPacoteDaLia),
		PrecoDaEmpresaExtra: deCentavos(p.PrecoDaEmpresaExtra)}
}

type planoDaEmpresaResposta struct {
	EmpresaID   string         `json:"empresaId"`
	Plano       *planoResposta `json:"plano"`
	AtribuidoEm *time.Time     `json:"atribuidoEm"`
	// ValidoAte: até quando o plano pago vale (AAAA-MM-DD); nulo = sem prazo.
	ValidoAte *string `json:"validoAte"`
}

var (
	errPlanoNaoEncontrado = func(id string) error {
		return erros.Novo(erros.NaoEncontrado, "CONTRATO_LICENCA.PLANO_NAO_ENCONTRADO", "Plano não encontrado: "+id)
	}
	errPlanoJaExiste = func(codigo string) error {
		return erros.Novo(erros.Conflito, "CONTRATO_LICENCA.PLANO_JA_EXISTE",
			"Já existe um plano com o código "+codigo+".")
	}
	errPlanoEmUso = func(codigo string, empresas int64) error {
		return erros.Novo(erros.Conflito, "CONTRATO_LICENCA.PLANO_EM_USO", "O plano "+codigo+" está em "+
			strconv.FormatInt(empresas, 10)+" empresa(s): troque o plano delas (ou desative o plano) antes de excluir.")
	}
	errPlanoInativo = func(codigo string) error {
		return dadosInvalidos("PLANO_INATIVO", "O plano "+codigo+" está inativo.")
	}
)

// ---- CRUD de planos ----

func (m *Modulo) listarPlanos(w http.ResponseWriter, r *http.Request) error {
	planos, err := m.s.listarPlanos(r.Context())
	if err != nil {
		return err
	}
	lista := make([]planoResposta, 0, len(planos))
	for _, p := range planos {
		lista = append(lista, doPlano(p))
	}
	return web.JSON(w, http.StatusOK, lista)
}

func (m *Modulo) planoDoCaminho(r *http.Request) (Plano, error) {
	id, err := idDoCaminho(r)
	if err != nil {
		return Plano{}, err
	}
	p, ok, err := m.s.buscarPlano(r.Context(), id.String())
	if err == nil && !ok {
		err = errPlanoNaoEncontrado(id.String())
	}
	return p, err
}

func (m *Modulo) buscarPlano(w http.ResponseWriter, r *http.Request) error {
	p, err := m.planoDoCaminho(r)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, doPlano(p))
}

// dadosDoPlano: o que criar e editar têm em comum.
type dadosDoPlano struct {
	Nome, Descricao  string
	Modulos          []string
	LimiteDeUsuarios *int
	// LimiteDeEmpresas: nulo = mantém (na criação, 1).
	LimiteDeEmpresas *int
	Padrao           *bool
	PrecoMensal      *Centavos
	PrecoAnual       *Centavos
	// PrecoMensalDepois, Destaque e Itens: nulo = mantém.
	PrecoMensalDepois *Centavos
	Destaque          *bool
	Itens             *[]itemDoPlanoJSON
	OrdemNoSite       *int
	// PedidosDoPacoteDaLia e PrecoDoPacoteDaLia: nulos = mantém; pedidos 0 = tira o pacote.
	PedidosDoPacoteDaLia *int
	PrecoDoPacoteDaLia   *Centavos
	// PrecoDaEmpresaExtra: nulo = mantém; zero = o plano deixa de vender empresa extra.
	PrecoDaEmpresaExtra *Centavos
}

// maxItensDoPlano: o card da landing não comporta mais que isso.
const maxItensDoPlano = 12

type pedidoDeCriarPlano struct {
	Codigo           string   `json:"codigo" validate:"naovazio,max=40" msg:"naovazio:código é obrigatório|max:código deve ter no máximo 40 caracteres"`
	Nome             string   `json:"nome" validate:"naovazio,max=120" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 120 caracteres"`
	Descricao        string   `json:"descricao" validate:"max=500" msg:"max:descrição deve ter no máximo 500 caracteres"`
	Modulos          []string `json:"modulos" validate:"required" msg:"required:módulos é obrigatório (pode ser vazio)"`
	LimiteDeUsuarios *int     `json:"limiteDeUsuarios" validate:"omitempty,gt=0" msg:"gt:limite de usuários deve ser maior que zero"`
	// LimiteDeEmpresas: quantas empresas a conta pode ter (1 a 99). Nulo = mantém (na criação, 1).
	LimiteDeEmpresas *int  `json:"limiteDeEmpresas" validate:"omitempty,gte=1,lte=99" msg:"gte,lte:empresas no plano deve ser de 1 a 99"`
	Padrao           *bool `json:"padrao"`
	Ativo            *bool `json:"ativo"`
	// PedidosDaLiaPorMes: saldo mensal de pedidos da Lia; nulo = o padrão do ambiente.
	PedidosDaLiaPorMes *int `json:"pedidosDaLiaPorMes" validate:"omitempty,gte=0" msg:"gte:pedidos da Lia por mês não pode ser negativo"`
	// PrecoMensal e PrecoAnual: nulo = o plano não é vendido nesse ciclo.
	PrecoMensal *Centavos `json:"precoMensal"`
	PrecoAnual  *Centavos `json:"precoAnual"`
	// PrecoMensalDepois: o mensal do 2º ano em diante (a landing mostra o PrecoMensal como o do 1º ano). Nulo =
	// mantém (na criação, nenhum); zero = tira.
	PrecoMensalDepois *Centavos `json:"precoMensalDepois"`
	// Destaque: o plano em evidência na landing. Nulo = mantém (na criação, não).
	Destaque *bool `json:"destaque"`
	// Itens: os benefícios do plano (texto até 80; precoMensal = adicional por mês). Nulo = mantém (na criação,
	// nenhum); [] = tira todos.
	Itens *[]itemDoPlanoJSON `json:"itens"`
	// OrdemNoSite: a posição do card na landing (1 = o primeiro). Nulo = mantém (na criação, nenhuma); 0 = tira.
	OrdemNoSite *int `json:"ordemNoSite" validate:"omitempty,gte=0,lte=99" msg:"gte:ordem no site não pode ser negativa|lte:ordem no site deve ser no máximo 99"`
	// PedidosDoPacoteDaLia e PrecoDoPacoteDaLia: o pacote extra de pedidos da Lia que a landing mostra no card
	// ("+ 100 pedidos por R$ 10,90"). Nulos = mantém (na criação, nenhum); pedidos 0 = tira o pacote.
	PedidosDoPacoteDaLia *int      `json:"pedidosDoPacoteDaLia" validate:"omitempty,gte=0,lte=1000000" msg:"gte:pedidos do pacote da Lia não pode ser negativo|lte:pedidos do pacote da Lia deve ser no máximo 1.000.000"`
	PrecoDoPacoteDaLia   *Centavos `json:"precoDoPacoteDaLia"`
	// PrecoDaEmpresaExtra: o preço mensal de cada empresa além das do plano. Nulo = mantém (na criação, não vende); zero = não vende.
	PrecoDaEmpresaExtra *Centavos `json:"precoDaEmpresaExtra"`
}

func (p pedidoDeCriarPlano) dados() dadosDoPlano {
	return dadosDoPlano{p.Nome, p.Descricao, p.Modulos, p.LimiteDeUsuarios, p.LimiteDeEmpresas, p.Padrao, p.PrecoMensal, p.PrecoAnual,
		p.PrecoMensalDepois, p.Destaque, p.Itens, p.OrdemNoSite, p.PedidosDoPacoteDaLia, p.PrecoDoPacoteDaLia, p.PrecoDaEmpresaExtra}
}

type pedidoDeEditarPlano struct {
	Nome             string   `json:"nome" validate:"naovazio,max=120" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 120 caracteres"`
	Descricao        string   `json:"descricao" validate:"max=500" msg:"max:descrição deve ter no máximo 500 caracteres"`
	Modulos          []string `json:"modulos" validate:"required" msg:"required:módulos é obrigatório (pode ser vazio)"`
	LimiteDeUsuarios *int     `json:"limiteDeUsuarios" validate:"omitempty,gt=0" msg:"gt:limite de usuários deve ser maior que zero"`
	// LimiteDeEmpresas: quantas empresas a conta pode ter (1 a 99). Nulo = mantém (na criação, 1).
	LimiteDeEmpresas *int   `json:"limiteDeEmpresas" validate:"omitempty,gte=1,lte=99" msg:"gte,lte:empresas no plano deve ser de 1 a 99"`
	Padrao           *bool  `json:"padrao"`
	Ativo            *bool  `json:"ativo" validate:"required" msg:"required:ativo é obrigatório"`
	Versao           *int64 `json:"versao"`
	// PedidosDaLiaPorMes nulo = mantém o do plano (cliente antigo, que não manda o campo, não apaga o saldo).
	PedidosDaLiaPorMes *int `json:"pedidosDaLiaPorMes" validate:"omitempty,gte=0" msg:"gte:pedidos da Lia por mês não pode ser negativo"`
	// PrecoMensal e PrecoAnual: nulo = o plano deixa de ser vendido nesse ciclo.
	PrecoMensal *Centavos `json:"precoMensal"`
	PrecoAnual  *Centavos `json:"precoAnual"`
	// PrecoMensalDepois: o mensal do 2º ano em diante (a landing mostra o PrecoMensal como o do 1º ano). Nulo =
	// mantém (na criação, nenhum); zero = tira.
	PrecoMensalDepois *Centavos `json:"precoMensalDepois"`
	// Destaque: o plano em evidência na landing. Nulo = mantém (na criação, não).
	Destaque *bool `json:"destaque"`
	// Itens: os benefícios do plano (texto até 80; precoMensal = adicional por mês). Nulo = mantém (na criação,
	// nenhum); [] = tira todos.
	Itens *[]itemDoPlanoJSON `json:"itens"`
	// OrdemNoSite: a posição do card na landing (1 = o primeiro). Nulo = mantém (na criação, nenhuma); 0 = tira.
	OrdemNoSite *int `json:"ordemNoSite" validate:"omitempty,gte=0,lte=99" msg:"gte:ordem no site não pode ser negativa|lte:ordem no site deve ser no máximo 99"`
	// PedidosDoPacoteDaLia e PrecoDoPacoteDaLia: o pacote extra de pedidos da Lia que a landing mostra no card
	// ("+ 100 pedidos por R$ 10,90"). Nulos = mantém (na criação, nenhum); pedidos 0 = tira o pacote.
	PedidosDoPacoteDaLia *int      `json:"pedidosDoPacoteDaLia" validate:"omitempty,gte=0,lte=1000000" msg:"gte:pedidos do pacote da Lia não pode ser negativo|lte:pedidos do pacote da Lia deve ser no máximo 1.000.000"`
	PrecoDoPacoteDaLia   *Centavos `json:"precoDoPacoteDaLia"`
	// PrecoDaEmpresaExtra: o preço mensal de cada empresa além das do plano. Nulo = mantém (na criação, não vende); zero = não vende.
	PrecoDaEmpresaExtra *Centavos `json:"precoDaEmpresaExtra"`
}

func (p pedidoDeEditarPlano) dados() dadosDoPlano {
	return dadosDoPlano{p.Nome, p.Descricao, p.Modulos, p.LimiteDeUsuarios, p.LimiteDeEmpresas, p.Padrao, p.PrecoMensal, p.PrecoAnual,
		p.PrecoMensalDepois, p.Destaque, p.Itens, p.OrdemNoSite, p.PedidosDoPacoteDaLia, p.PrecoDoPacoteDaLia, p.PrecoDaEmpresaExtra}
}

var codigoDePlano = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$`)

// alterar aplica nome, descrição, módulos (já validados), limite, ativo e padrão, com as regras do Plano do Java.
func alterar(p *Plano, pedido dadosDoPlano, modulos []string, ativo bool) error {
	padrao := pedido.Padrao != nil && *pedido.Padrao
	if strings.TrimSpace(pedido.Nome) == "" {
		return dadosInvalidos("DADOS_INVALIDOS", "Nome do plano é obrigatório.")
	}
	if pedido.LimiteDeUsuarios != nil && *pedido.LimiteDeUsuarios < 1 {
		return dadosInvalidos("DADOS_INVALIDOS", "Limite de usuários deve ser ao menos 1 (vazio = sem limite).")
	}
	if padrao && !ativo {
		return dadosInvalidos("DADOS_INVALIDOS", "O plano padrão precisa estar ativo.")
	}
	for _, preco := range []*Centavos{pedido.PrecoMensal, pedido.PrecoAnual} {
		if preco != nil && *preco <= 0 {
			return dadosInvalidos("DADOS_INVALIDOS", "Preço do plano deve ser maior que zero (vazio = não vendido).")
		}
	}
	p.Nome, p.Descricao = strings.TrimSpace(pedido.Nome), strings.TrimSpace(pedido.Descricao)
	p.Modulos, p.LimiteDeUsuarios, p.Ativo, p.Padrao = modulos, pedido.LimiteDeUsuarios, ativo, padrao
	if e := pedido.LimiteDeEmpresas; e != nil {
		if *e < 1 || *e > 99 {
			return dadosInvalidos("DADOS_INVALIDOS", "Empresas no plano deve ser de 1 a 99.")
		}
		limite := *e
		p.LimiteDeEmpresas = &limite
	}
	p.PrecoMensal, p.PrecoAnual = paraCentavos(pedido.PrecoMensal), paraCentavos(pedido.PrecoAnual)
	if d := pedido.PrecoMensalDepois; d != nil {
		switch {
		case *d < 0:
			return dadosInvalidos("DADOS_INVALIDOS", "Preço do 2º ano em diante não pode ser negativo (zero = tirar).")
		case *d == 0:
			p.PrecoMensalDepois = nil
		default:
			p.PrecoMensalDepois = paraCentavos(d)
		}
	}
	if p.PrecoMensalDepois != nil && p.PrecoMensal == nil {
		return dadosInvalidos("DADOS_INVALIDOS", "Preço do 2º ano em diante só vale com o preço mensal.")
	}
	if pedido.Destaque != nil {
		p.Destaque = *pedido.Destaque
	}
	if o := pedido.OrdemNoSite; o != nil {
		if *o == 0 {
			p.OrdemNoSite = nil
		} else {
			ordem := *o
			p.OrdemNoSite = &ordem
		}
	}
	if err := pacoteDaLia(p, pedido.PedidosDoPacoteDaLia, pedido.PrecoDoPacoteDaLia); err != nil {
		return err
	}
	if d := pedido.PrecoDaEmpresaExtra; d != nil {
		switch {
		case *d < 0:
			return dadosInvalidos("DADOS_INVALIDOS", "Preço da empresa extra não pode ser negativo (zero = não vende).")
		case *d == 0:
			p.PrecoDaEmpresaExtra = nil
		default:
			p.PrecoDaEmpresaExtra = paraCentavos(d)
		}
	}
	if pedido.Itens != nil {
		itens, err := itensDoPedido(*pedido.Itens)
		if err != nil {
			return err
		}
		p.Itens = itens
	}
	return nil
}

// pacoteDaLia aplica o pacote extra da Lia: nulos = mantém; pedidos 0 = tira; com pedidos, o preço é obrigatório
// (maior que zero) e o preço sozinho só troca o do pacote que já existe.
func pacoteDaLia(p *Plano, pedidos *int, preco *Centavos) error {
	if pedidos != nil && *pedidos == 0 {
		p.PedidosDoPacoteDaLia, p.PrecoDoPacoteDaLia = nil, nil
		return nil
	}
	if preco != nil && *preco <= 0 {
		return dadosInvalidos("DADOS_INVALIDOS", "Preço do pacote extra da Lia deve ser maior que zero.")
	}
	if pedidos != nil {
		if *pedidos < 0 {
			return dadosInvalidos("DADOS_INVALIDOS", "Pedidos do pacote extra da Lia não pode ser negativo (zero = tirar).")
		}
		n := *pedidos
		p.PedidosDoPacoteDaLia = &n
	}
	if preco != nil {
		p.PrecoDoPacoteDaLia = paraCentavos(preco)
	}
	if (p.PedidosDoPacoteDaLia == nil) != (p.PrecoDoPacoteDaLia == nil) {
		return dadosInvalidos("DADOS_INVALIDOS", "O pacote extra da Lia precisa dos pedidos e do preço.")
	}
	return nil
}

// itensDoPedido confere os itens: texto de 1 a 80 caracteres, preço adicional maior que zero, até maxItensDoPlano.
func itensDoPedido(pedido []itemDoPlanoJSON) ([]ItemDoPlano, error) {
	if len(pedido) > maxItensDoPlano {
		return nil, dadosInvalidos("DADOS_INVALIDOS", fmt.Sprintf("O plano pode ter no máximo %d itens.", maxItensDoPlano))
	}
	itens := make([]ItemDoPlano, 0, len(pedido))
	for _, i := range pedido {
		texto := strings.TrimSpace(i.Texto)
		if texto == "" || utf8.RuneCountInString(texto) > 80 {
			return nil, dadosInvalidos("DADOS_INVALIDOS", "Cada item do plano precisa de um texto de até 80 caracteres.")
		}
		if i.PrecoMensal != nil && *i.PrecoMensal <= 0 {
			return nil, dadosInvalidos("DADOS_INVALIDOS", "Preço do item deve ser maior que zero (vazio = incluso).")
		}
		itens = append(itens, ItemDoPlano{Texto: texto, PrecoMensal: paraCentavos(i.PrecoMensal)})
	}
	return itens, nil
}

// modulosDoPlano: só módulos de negócio do catálogo, normalizados, sem repetição e em ordem.
func (m *Modulo) modulosDoPlano(ctx context.Context, nomes []string) ([]string, error) {
	codigos := []string{}
	for _, nome := range nomes {
		if catalogo.Retirado(nome) {
			continue // gravado no plano antes de o módulo sair do catálogo: some ao salvar
		}
		codigo, err := m.exigirModuloDeNegocio(ctx, nome)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(codigos, codigo) {
			codigos = append(codigos, codigo)
		}
	}
	slices.Sort(codigos)
	return codigos, nil
}

// padraoAnterior é o item que tira o padrão do plano que o tinha (no máximo um plano padrão).
func (m *Modulo) padraoAnterior(ctx context.Context, p Plano) ([]types.TransactWriteItem, error) {
	if !p.Padrao {
		return nil, nil
	}
	atual, ok, err := m.s.buscarPadrao(ctx)
	if err != nil || !ok || atual.ID == p.ID {
		return nil, err
	}
	return []types.TransactWriteItem{m.s.tirarPadrao(atual)}, nil
}

// criarPlano: código único (409 PLANO_JA_EXISTE), MAIÚSCULAS_COM_SUBLINHADO; ativo nulo = ativo.
func (m *Modulo) criarPlano(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeCriarPlano
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	modulos, err := m.modulosDoPlano(ctx, pedido.Modulos)
	if err != nil {
		return err
	}
	codigo := strings.ToUpper(strings.TrimSpace(pedido.Codigo))
	if !codigoDePlano.MatchString(codigo) || len(codigo) > 40 {
		return dadosInvalidos("DADOS_INVALIDOS",
			"Código do plano inválido (MAIÚSCULAS_COM_SUBLINHADO, até 40 caracteres): "+pedido.Codigo)
	}
	p := Plano{ID: uuid.NewString(), Codigo: codigo, CriadoEm: m.relogio.Agora().UnixMilli()}
	if err := alterar(&p, pedido.dados(), modulos, pedido.Ativo == nil || *pedido.Ativo); err != nil {
		return err
	}
	p.PedidosDaLiaPorMes = pedido.PedidosDaLiaPorMes
	unico := chaveDoCodigo(codigo)
	unico["planoId"] = texto(p.ID)
	itens := []types.TransactWriteItem{{Put: &types.Put{
		TableName: &m.s.tabela, Item: unico, ConditionExpression: strp("attribute_not_exists(PK)"),
	}}}
	put, err := m.s.putDoPlano(p, -1)
	if err != nil {
		return err
	}
	anterior, err := m.padraoAnterior(ctx, p)
	if err != nil {
		return err
	}
	itens = append(append(itens, put), anterior...)
	_, err = m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	switch indiceRecusado(err) {
	case -1:
		if err != nil {
			return err
		}
	case 0:
		return errPlanoJaExiste(codigo)
	default:
		return erros.VersaoDesatualizada
	}
	w.Header().Set("Location", "/planos/"+p.ID)
	return web.JSON(w, http.StatusCreated, doPlano(p))
}

// editarPlano troca tudo menos o código; vale para todas as empresas do plano. versao diferente da atual → 409.
func (m *Modulo) editarPlano(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id, err := idDoCaminho(r)
	if err != nil {
		return err
	}
	var pedido pedidoDeEditarPlano
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	p, ok, err := m.s.buscarPlano(ctx, id.String())
	if err != nil {
		return err
	}
	if !ok {
		return errPlanoNaoEncontrado(id.String())
	}
	if pedido.Versao != nil && *pedido.Versao != p.Versao {
		return erros.VersaoDesatualizada
	}
	modulos, err := m.modulosDoPlano(ctx, pedido.Modulos)
	if err != nil {
		return err
	}
	lida := p.Versao
	if err := alterar(&p, pedido.dados(), modulos, *pedido.Ativo); err != nil {
		return err
	}
	if pedido.PedidosDaLiaPorMes != nil {
		p.PedidosDaLiaPorMes = pedido.PedidosDaLiaPorMes
	}
	p.Versao++
	put, err := m.s.putDoPlano(p, lida)
	if err != nil {
		return err
	}
	anterior, err := m.padraoAnterior(ctx, p)
	if err != nil {
		return err
	}
	_, err = m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: append([]types.TransactWriteItem{put}, anterior...)})
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	m.acesso.limpar()
	return web.JSON(w, http.StatusOK, doPlano(p))
}

// excluirPlano exclui o plano que nenhuma empresa usa (em uso → 409 PLANO_EM_USO: desative-o).
func (m *Modulo) excluirPlano(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	p, err := m.planoDoCaminho(r)
	if err != nil {
		return err
	}
	empresas, err := m.s.contarEmpresasDoPlano(ctx, p.ID)
	if err != nil {
		return err
	}
	if empresas > 0 {
		return errPlanoEmUso(p.Codigo, empresas)
	}
	_, err = m.s.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Delete: &types.Delete{TableName: &m.s.tabela, Key: chaveDoPlano(p.ID)}},
		{Delete: &types.Delete{TableName: &m.s.tabela, Key: chaveDoCodigo(p.Codigo)}},
	}})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusNoContent, nil)
}

func strp(s string) *string { return &s }

// ---- plano da empresa ----

func (m *Modulo) respostaDoPlanoDaEmpresa(ctx context.Context, empresa string, c contratacao) (planoDaEmpresaResposta, error) {
	r := planoDaEmpresaResposta{EmpresaID: empresa}
	if c.PlanoID == "" {
		return r, nil
	}
	p, ok, err := m.s.buscarPlano(ctx, c.PlanoID)
	if err != nil || !ok {
		return r, err
	}
	resposta := doPlano(p)
	r.Plano, r.AtribuidoEm, r.ValidoAte = &resposta, instante(c.PlanoAtribuidoEm), opcional(c.PlanoValidoAte)
	return r, nil
}

// buscarPlanoDaEmpresa: sem plano, plano e atribuidoEm vêm nulos (200).
func (m *Modulo) buscarPlanoDaEmpresa(w http.ResponseWriter, r *http.Request) error {
	empresa, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	c, _, err := m.s.lerContratacao(r.Context(), empresa, false)
	if err != nil {
		return err
	}
	resposta, err := m.respostaDoPlanoDaEmpresa(r.Context(), empresa.String(), c)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type pedidoDePlanoDaEmpresa struct {
	PlanoID *uuid.UUID `json:"planoId" validate:"required" msg:"required:planoId é obrigatório"`
}

// atribuirPlano atribui ou troca o plano (ativo) da empresa. As licenças continuam; atribuidoEm é o da primeira
// atribuição.
func (m *Modulo) atribuirPlano(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	empresa, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	var pedido pedidoDePlanoDaEmpresa
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	if err := m.exigirEmpresaAtiva(ctx, empresa); err != nil {
		return err
	}
	id := pedido.PlanoID.String()
	p, ok, err := m.s.buscarPlano(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return errPlanoNaoEncontrado(id)
	}
	if !p.Ativo {
		return errPlanoInativo(p.Codigo)
	}
	c, err := m.s.alterarContratacao(ctx, empresa, func(c *contratacao) ([]types.TransactWriteItem, error) {
		if c.PlanoID == "" {
			c.PlanoAtribuidoEm = m.relogio.Agora().UnixMilli()
		}
		c.PlanoID, c.PlanoValidoAte = p.ID, "" // o plano que o operador atribui não vence
		return []types.TransactWriteItem{m.s.conferirPlanoAtivo(p.ID)}, nil
	})
	if recusado := (errExtraRecusado{}); errors.As(err, &recusado) {
		return errPlanoInativo(p.Codigo) // desativado ou excluído no meio do caminho
	}
	if err != nil {
		return err
	}
	m.acesso.limpar()
	resposta, err := m.respostaDoPlanoDaEmpresa(ctx, empresa.String(), c)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// removerPlanoDaEmpresa tira o plano: a empresa fica só com as licenças. Idempotente.
func (m *Modulo) removerPlanoDaEmpresa(w http.ResponseWriter, r *http.Request) error {
	empresa, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	c, existe, err := m.s.lerContratacao(r.Context(), empresa, true)
	if err != nil {
		return err
	}
	if existe && c.PlanoID != "" {
		if _, err := m.s.alterarContratacao(r.Context(), empresa, func(c *contratacao) ([]types.TransactWriteItem, error) {
			c.PlanoID, c.PlanoAtribuidoEm, c.PlanoValidoAte = "", 0, ""
			return nil, nil
		}); err != nil {
			return err
		}
		m.acesso.limpar()
	}
	return web.JSON(w, http.StatusNoContent, nil)
}

// planoNoSite é o plano à venda como a landing mostra (público, sem id nem código).
type planoNoSite struct {
	Nome      string   `json:"nome"`
	Descricao *string  `json:"descricao"`
	Modulos   []string `json:"modulos"`
	// LimiteDeUsuarios: nulo = sem limite.
	LimiteDeUsuarios *int `json:"limiteDeUsuarios"`
	// LimiteDeEmpresas: quantas empresas a conta pode ter.
	LimiteDeEmpresas int `json:"limiteDeEmpresas"`
	// PedidosDaLiaPorMes: nulo = o padrão do ambiente.
	PedidosDaLiaPorMes *int              `json:"pedidosDaLiaPorMes"`
	PrecoMensal        Centavos          `json:"precoMensal"`
	PrecoAnual         *Centavos         `json:"precoAnual"`
	PrecoMensalDepois  *Centavos         `json:"precoMensalDepois"`
	Destaque           bool              `json:"destaque"`
	Itens              []itemDoPlanoJSON `json:"itens"`
	OrdemNoSite        *int              `json:"ordemNoSite"`
	// PedidosDoPacoteDaLia e PrecoDoPacoteDaLia: o pacote extra da Lia; nulos = nenhum.
	PedidosDoPacoteDaLia *int      `json:"pedidosDoPacoteDaLia"`
	PrecoDoPacoteDaLia   *Centavos `json:"precoDoPacoteDaLia"`
	// PrecoDaEmpresaExtra: o preço mensal de cada empresa além das do plano; nulo = não vende.
	PrecoDaEmpresaExtra *Centavos `json:"precoDaEmpresaExtra"`
}

// planosNoSite: público (a landing). Os planos ativos com preço mensal, na ordem do operador (OrdemNoSite) e,
// sem ela, do mais barato ao mais caro.
func (m *Modulo) planosNoSite(w http.ResponseWriter, r *http.Request) error {
	planos, err := m.s.listarPlanos(r.Context())
	if err != nil {
		return err
	}
	lista := []planoNoSite{}
	for _, p := range planos {
		if !p.Ativo || p.PrecoMensal == nil {
			continue
		}
		modulos := []string{}
		for _, codigo := range p.Modulos {
			if !catalogo.Retirado(codigo) {
				modulos = append(modulos, codigo)
			}
		}
		lista = append(lista, planoNoSite{Nome: p.Nome, Descricao: opcional(p.Descricao), Modulos: modulos,
			LimiteDeUsuarios: p.LimiteDeUsuarios, LimiteDeEmpresas: p.empresas(), PedidosDaLiaPorMes: p.PedidosDaLiaPorMes,
			PrecoMensal: Centavos(*p.PrecoMensal), PrecoAnual: deCentavos(p.PrecoAnual),
			PrecoMensalDepois: deCentavos(p.PrecoMensalDepois), Destaque: p.Destaque, Itens: doItens(p.Itens), OrdemNoSite: p.OrdemNoSite,
			PedidosDoPacoteDaLia: p.PedidosDoPacoteDaLia, PrecoDoPacoteDaLia: deCentavos(p.PrecoDoPacoteDaLia),
			PrecoDaEmpresaExtra: deCentavos(p.PrecoDaEmpresaExtra)})
	}
	slices.SortStableFunc(lista, func(a, b planoNoSite) int {
		// a ordem do operador primeiro (os sem ordem depois), e o preço desempata
		if (a.OrdemNoSite == nil) != (b.OrdemNoSite == nil) {
			if a.OrdemNoSite != nil {
				return -1
			}
			return 1
		}
		if a.OrdemNoSite != nil && *a.OrdemNoSite != *b.OrdemNoSite {
			return *a.OrdemNoSite - *b.OrdemNoSite
		}
		if a.PrecoMensal != b.PrecoMensal {
			if a.PrecoMensal < b.PrecoMensal {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Nome, b.Nome)
	})
	w.Header().Set("Cache-Control", "public, max-age=60")
	return web.JSON(w, http.StatusOK, lista)
}
