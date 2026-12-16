package financeiro

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Tipos de conta.
const (
	Receita = "RECEITA"
	Despesa = "DESPESA"
)

const tamanhoMaximoDaCategoria = 100

// Categoria do cadastro da empresa ("Material", "Mão de obra"). A conta guarda o id e uma cópia do nome; o
// nome é único sem diferenciar maiúsculas. Tipo vazio = serve para receita e despesa.
type Categoria struct {
	ID       string `dynamodbav:"id"`
	Nome     string `dynamodbav:"nome"`
	Tipo     string `dynamodbav:"tipo,omitempty"`
	Ativa    bool   `dynamodbav:"ativa"`
	CriadoEm int64  `dynamodbav:"criadoEm"`
	Versao   int64  `dynamodbav:"versao"`
}

func skCategoria(id string) string         { return "CATEGORIA#" + id }
func skNomeDaCategoria(nome string) string { return "CATNOME#" + chaveDeNome(nome) }

// tipoDeConta lê RECEITA ou DESPESA sem diferenciar maiúsculas.
func tipoDeConta(texto string) (string, error) {
	if strings.TrimSpace(texto) == "" {
		return "", dadosInvalidos("Tipo é obrigatório (RECEITA ou DESPESA).")
	}
	switch t := strings.ToUpper(strings.TrimSpace(texto)); t {
	case Receita, Despesa:
		return t, nil
	}
	return "", dadosInvalidos("Tipo inválido. Use RECEITA ou DESPESA.")
}

// nomeDeCategoria é o CategoriaCadastrada.nomeValido do Java: obrigatório, espaços únicos, até 100 caracteres.
func nomeDeCategoria(nome string) (string, error) {
	if strings.TrimSpace(nome) == "" {
		return "", dadosInvalidos("Categoria é obrigatória.")
	}
	limpo := espacosUnicos(nome)
	if tamanho(limpo) > tamanhoMaximoDaCategoria {
		return "", dadosInvalidos("Categoria deve ter no máximo 100 caracteres.")
	}
	return limpo, nil
}

func erroCategoriaJaExiste(nome string) error {
	return conflito("CATEGORIA_JA_EXISTE", "Já existe a categoria "+nome+".")
}

func erroCategoriaNaoEncontrada(id string) error {
	return naoEncontrado("CATEGORIA_NAO_ENCONTRADA", "Categoria não encontrada: "+id)
}

// ---------------------------------------------------------------------------------------------------------------
// Store

func (m *Modulo) categoria(ctx context.Context, e tenant.EmpresaID, id string) (Categoria, bool, error) {
	var c Categoria
	ok, err := m.obter(ctx, e, skCategoria(id), &c)
	return c, ok, err
}

type nomeUnico struct {
	ID string `dynamodbav:"id"`
}

// categoriaPorNome acha a categoria pelo nome, sem diferenciar maiúsculas.
func (m *Modulo) categoriaPorNome(ctx context.Context, e tenant.EmpresaID, nome string) (Categoria, bool, error) {
	var u nomeUnico
	ok, err := m.obter(ctx, e, skNomeDaCategoria(nome), &u)
	if err != nil || !ok {
		return Categoria{}, false, err
	}
	return m.categoria(ctx, e, u.ID)
}

func (m *Modulo) categorias(ctx context.Context, e tenant.EmpresaID) ([]Categoria, error) {
	itens, err := m.doTipo(ctx, e, "CATEGORIA#")
	if err != nil {
		return nil, err
	}
	var lista []Categoria
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return nil, err
	}
	sort.SliceStable(lista, func(i, j int) bool { return compararTexto(lista[i].Nome, lista[j].Nome) < 0 })
	return lista, nil
}

// CategoriasAtivas da empresa, por nome (a Lia escolhe entre elas).
func (m *Modulo) CategoriasAtivas(ctx context.Context, e tenant.EmpresaID) ([]Categoria, error) {
	lista, err := m.categorias(ctx, e)
	if err != nil {
		return nil, err
	}
	ativas := make([]Categoria, 0, len(lista))
	for _, c := range lista {
		if c.Ativa {
			ativas = append(ativas, c)
		}
	}
	return ativas, nil
}

// gravarNovaCategoria grava a categoria e o nome único juntos; nome já usado (corrida) → falso.
func (m *Modulo) gravarNovaCategoria(ctx context.Context, e tenant.EmpresaID, c Categoria) (bool, error) {
	item, err := m.item(e, skCategoria(c.ID), c, nil)
	if err != nil {
		return false, err
	}
	nome, err := m.item(e, skNomeDaCategoria(c.Nome), nomeUnico{ID: c.ID}, nil)
	if err != nil {
		return false, err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	t.gravar(nome, naoExiste, nil)
	if err := m.auditar(ctx, t, e, entCategoria, c.ID, nil, camposDaCategoria(c)); err != nil {
		return false, err
	}
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return false, nil
	}
	return err == nil, err
}

// categoriaDaEmpresa é o CatalogoDeCategorias do Java: o nome digitado vira a categoria do cadastro ("material"
// vira "Material" se ela existe); se não existe, entra no cadastro com o tipo da conta.
func (m *Modulo) categoriaDaEmpresa(ctx context.Context, e tenant.EmpresaID, nome, tipo string) (Categoria, error) {
	limpo, err := nomeDeCategoria(nome)
	if err != nil {
		return Categoria{}, err
	}
	for range 3 {
		c, ok, err := m.categoriaPorNome(ctx, e, limpo)
		if err != nil || ok {
			return c, err
		}
		nova := Categoria{ID: uuid.NewString(), Nome: limpo, Tipo: tipo, Ativa: true, CriadoEm: m.agora().UnixMilli()}
		gravou, err := m.gravarNovaCategoria(ctx, e, nova)
		if err != nil || gravou {
			return nova, err
		}
	}
	return Categoria{}, erroCategoriaJaExiste(limpo)
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP

type respostaDaCategoria struct {
	ID     string  `json:"id"`
	Nome   string  `json:"nome"`
	Tipo   *string `json:"tipo"`
	Ativa  bool    `json:"ativa"`
	Versao int64   `json:"versao"`
}

func deCategoria(c Categoria) respostaDaCategoria {
	r := respostaDaCategoria{ID: c.ID, Nome: c.Nome, Ativa: c.Ativa, Versao: c.Versao}
	if c.Tipo != "" {
		t := c.Tipo
		r.Tipo = &t
	}
	return r
}

type pedidoDeCategoria struct {
	Nome   string `json:"nome" validate:"naovazio,max=100" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 100 caracteres"`
	Tipo   string `json:"tipo"`
	Ativa  *bool  `json:"ativa"`
	Versao *int64 `json:"versao"`
}

func tipoOpcional(texto string) (string, error) {
	if strings.TrimSpace(texto) == "" {
		return "", nil
	}
	return tipoDeConta(texto)
}

func (m *Modulo) listarCategorias(w http.ResponseWriter, r *http.Request) error {
	lista, err := m.categorias(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	resposta := make([]respostaDaCategoria, 0, len(lista))
	for _, c := range lista {
		resposta = append(resposta, deCategoria(c))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func (m *Modulo) criarCategoria(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeCategoria
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	e := empresa(r)
	nome, err := nomeDeCategoria(p.Nome)
	if err != nil {
		return err
	}
	tipo, err := tipoOpcional(p.Tipo)
	if err != nil {
		return err
	}
	if _, existe, err := m.categoriaPorNome(r.Context(), e, nome); err != nil || existe {
		if err != nil {
			return err
		}
		return erroCategoriaJaExiste(nome)
	}
	c := Categoria{ID: uuid.NewString(), Nome: nome, Tipo: tipo, Ativa: true, CriadoEm: m.agora().UnixMilli()}
	gravou, err := m.gravarNovaCategoria(r.Context(), e, c)
	if err != nil {
		return err
	}
	if !gravou {
		return erroCategoriaJaExiste(nome)
	}
	w.Header().Set("Location", raiz+"/categorias/"+c.ID)
	return web.JSON(w, http.StatusCreated, deCategoria(c))
}

// Mensagens da fila: um nome mudou e as cópias nas contas, regras e orçamentos precisam acompanhar.
const (
	msgCategoriaRenomeada           = "FINANCEIRO.CATEGORIA_RENOMEADA"
	msgCentroDeCustoRenomeado       = "FINANCEIRO.CENTRO_DE_CUSTO_RENOMEADO"
	msgFornecedorOuClienteRenomeado = "FINANCEIRO.FORNECEDOR_OU_CLIENTE_RENOMEADO"
)

// renomeado é o corpo das mensagens de renomear.
type renomeado struct {
	EmpresaID string `json:"empresaId"`
	ID        string `json:"id"`
	Nome      string `json:"nome"`
}

// editarCategoria troca nome, tipo e se está ativa. Renomear vale para o histórico: a cópia do nome nas
// contas, regras e orçamentos é trocada pela fila (o Java troca na mesma transação).
func (m *Modulo) editarCategoria(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeCategoria
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	atual, ok, err := m.categoria(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroCategoriaNaoEncontrada(id)
	}
	if err := exigirVersao(p.Versao, atual.Versao); err != nil {
		return err
	}
	nova := atual
	if nova.Nome, err = nomeDeCategoria(p.Nome); err != nil {
		return err
	}
	if nova.Tipo, err = tipoOpcional(p.Tipo); err != nil {
		return err
	}
	if p.Ativa != nil {
		nova.Ativa = *p.Ativa
	}
	renomeou := nova.Nome != atual.Nome
	trocouChave := chaveDeNome(nova.Nome) != chaveDeNome(atual.Nome)
	if trocouChave {
		if outra, existe, err := m.categoriaPorNome(ctx, e, nova.Nome); err != nil || (existe && outra.ID != id) {
			if err != nil {
				return err
			}
			return erroCategoriaJaExiste(outra.Nome)
		}
	}
	nova.Versao++
	item, err := m.item(e, skCategoria(id), nova, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	cond, valores := versaoIgual(atual.Versao)
	t.gravar(item, cond, valores)
	if trocouChave {
		t.excluir(m.chave(e, skNomeDaCategoria(atual.Nome)), "")
		nome, err := m.item(e, skNomeDaCategoria(nova.Nome), nomeUnico{ID: id}, nil)
		if err != nil {
			return err
		}
		t.gravar(nome, naoExiste, nil)
	}
	if err := m.auditar(ctx, t, e, entCategoria, id, camposDaCategoria(atual), camposDaCategoria(nova)); err != nil {
		return err
	}
	if renomeou {
		if err := t.mensagem(m.fila, msgCategoriaRenomeada, renomeado{EmpresaID: e.String(), ID: id, Nome: nova.Nome}); err != nil {
			return err
		}
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return m.conflitoDeVersaoOuNome(ctx, e, skCategoria(id), atual.Versao, erroCategoriaJaExiste(nova.Nome))
		}
		return err
	}
	return web.JSON(w, http.StatusOK, deCategoria(nova))
}

// conflitoDeVersaoOuNome decide, depois de uma transação recusada, se foi a versão (409 de versão) ou o nome único
// (409 do nome).
func (m *Modulo) conflitoDeVersaoOuNome(ctx context.Context, e tenant.EmpresaID, sk string, versao int64, doNome error) error {
	var atual struct {
		Versao int64 `dynamodbav:"versao"`
	}
	ok, err := m.obter(ctx, e, sk, &atual)
	if err != nil {
		return err
	}
	if !ok || atual.Versao != versao {
		return erros.VersaoDesatualizada
	}
	return doNome
}

// excluirCategoria só exclui a que nenhuma conta, regra recorrente ou orçamento usa.
func (m *Modulo) excluirCategoria(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	c, ok, err := m.categoria(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroCategoriaNaoEncontrada(id)
	}
	emUso, err := m.categoriaEmUso(ctx, e, id)
	if err != nil {
		return err
	}
	if emUso {
		return conflito("CATEGORIA_EM_USO", "A categoria é usada em lançamentos e não pode ser excluída. "+
			"Para tirá-la das sugestões, desative-a.")
	}
	t := m.novaTransacao()
	t.excluir(m.chave(e, skCategoria(id)), "")
	t.excluir(m.chave(e, skNomeDaCategoria(c.Nome)), "")
	if err := m.auditar(ctx, t, e, entCategoria, id, camposDaCategoria(c), nil); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Modulo) categoriaEmUso(ctx context.Context, e tenant.EmpresaID, id string) (bool, error) {
	usos, err := m.doIndice(ctx, 4, pkPorCategoria(e, id), "", 1)
	if err != nil || len(usos) > 0 {
		return len(usos) > 0, err
	}
	orcamentos, err := m.orcamentos(ctx, e)
	if err != nil {
		return false, err
	}
	for _, o := range orcamentos {
		for _, item := range o.Itens {
			if item.CategoriaID == id {
				return true, nil
			}
		}
	}
	return false, nil
}

func pkPorCategoria(e tenant.EmpresaID, id string) string {
	return dynamo.DaEmpresa(e, "CATEGORIA", id)
}
