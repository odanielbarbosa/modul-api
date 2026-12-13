package financeiro

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Tipos de fornecedor ou cliente.
const (
	Cliente    = "CLIENTE"
	Fornecedor = "FORNECEDOR"
	Ambos      = "AMBOS"
	// Funcionario é quem recebe salário, diária ou adiantamento (funcionarios.go); não é fornecedor nem cliente.
	Funcionario = "FUNCIONARIO"
)

// FornecedorOuCliente é um fornecedor ou cliente da empresa: a outra parte de uma conta. Nome único na empresa, sem
// diferenciar maiúsculas; inativa some das sugestões.
type FornecedorOuCliente struct {
	ID          string `dynamodbav:"id"`
	Nome        string `dynamodbav:"nome"`
	Tipo        string `dynamodbav:"tipo"`
	Documento   string `dynamodbav:"documento,omitempty"`
	Telefone    string `dynamodbav:"telefone,omitempty"`
	Email       string `dynamodbav:"email,omitempty"`
	Observacoes string `dynamodbav:"observacoes,omitempty"`
	// Só no funcionário (funcionarios.go): função, chave Pix, salário e diária (0 = não informado).
	Funcao   string   `dynamodbav:"funcao,omitempty"`
	ChavePix string   `dynamodbav:"chavePix,omitempty"`
	Salario  Dinheiro `dynamodbav:"salario,omitempty"`
	Diaria   Dinheiro `dynamodbav:"diaria,omitempty"`
	Ativa    bool     `dynamodbav:"ativa"`
	CriadoEm int64    `dynamodbav:"criadoEm"`
	Versao   int64    `dynamodbav:"versao"`
}

func skFornecedorOuCliente(id string) string { return "FORNECEDORCLIENTE#" + id }
func skNomeDoFornecedorOuCliente(nome string) string {
	return "FORNECEDORCLIENTENOME#" + chaveDeNome(nome)
}

func erroFornecedorOuClienteNaoEncontrado(id string) error {
	return naoEncontrado("FORNECEDOR_OU_CLIENTE_NAO_ENCONTRADO", "Fornecedor ou cliente não encontrado: "+id)
}

func erroFornecedorOuClienteJaExiste(nome string) error {
	return conflito("FORNECEDOR_OU_CLIENTE_JA_EXISTE", "Já existe um fornecedor ou cliente com o nome "+nome+".")
}

func tipoDeFornecedorOuCliente(texto string) (string, error) {
	if strings.TrimSpace(texto) == "" {
		return Ambos, nil
	}
	switch t := strings.ToUpper(strings.TrimSpace(texto)); t {
	case Cliente, Fornecedor, Ambos, Funcionario:
		return t, nil
	}
	return "", dadosInvalidos("Tipo inválido. Use CLIENTE, FORNECEDOR, AMBOS ou FUNCIONARIO.")
}

var formatoDeEmail = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// pedidoDeFornecedorOuCliente é o FornecedorOuClienteCommand do Java.
type pedidoDeFornecedorOuCliente struct {
	Nome        string         `json:"nome" validate:"naovazio,max=150" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 150 caracteres"`
	Tipo        string         `json:"tipo"`
	Documento   *string        `json:"documento"`
	Telefone    *string        `json:"telefone" validate:"omitempty,max=30" msg:"max:telefone deve ter no máximo 30 caracteres"`
	Email       *string        `json:"email" validate:"omitempty,max=254" msg:"max:e-mail deve ter no máximo 254 caracteres"`
	Observacoes *string        `json:"observacoes" validate:"omitempty,max=1000" msg:"max:observações devem ter no máximo 1000 caracteres"`
	Funcao      *string        `json:"funcao" validate:"omitempty,max=80" msg:"max:função deve ter no máximo 80 caracteres"`
	ChavePix    *string        `json:"chavePix" validate:"omitempty,max=140" msg:"max:chave Pix deve ter no máximo 140 caracteres"`
	Salario     valorInformado `json:"salario"`
	Diaria      valorInformado `json:"diaria"`
	Ativa       *bool          `json:"ativa"`
	Versao      *int64         `json:"versao"`
}

// dados confere e normaliza os campos (o DadosDoFornecedorOuCliente do Java).
func (p pedidoDeFornecedorOuCliente) dados(c *FornecedorOuCliente) error {
	tipo, err := tipoDeFornecedorOuCliente(p.Tipo)
	if err != nil {
		return err
	}
	c.Nome, c.Tipo = espacosUnicos(p.Nome), tipo
	if tamanho(c.Nome) > 150 {
		return dadosInvalidos("Nome deve ter no máximo 150 caracteres.")
	}
	c.Documento = ""
	if d := vazioNulo(p.Documento); d != nil {
		digitos := somenteDigitos(*d)
		if !cpfValido(digitos) && !cnpjValido(digitos) {
			return regra("DOCUMENTO_INVALIDO", "CPF ou CNPJ inválido.")
		}
		c.Documento = digitos
	}
	c.Telefone, c.Observacoes, c.Email = "", "", ""
	if t := vazioNulo(p.Telefone); t != nil {
		c.Telefone = *t
	}
	if o := vazioNulo(p.Observacoes); o != nil {
		c.Observacoes = *o
	}
	if em := vazioNulo(p.Email); em != nil {
		normal := strings.ToLower(*em)
		if tamanho(normal) > 254 || !formatoDeEmail.MatchString(normal) {
			return regra("EMAIL_INVALIDO", "E-mail inválido.")
		}
		c.Email = normal
	}
	return p.dadosDoFuncionario(c)
}

// ---------------------------------------------------------------------------------------------------------------
// Store

func (m *Modulo) fornecedorOuCliente(ctx context.Context, e tenant.EmpresaID, id string) (FornecedorOuCliente, bool, error) {
	var c FornecedorOuCliente
	ok, err := m.obter(ctx, e, skFornecedorOuCliente(id), &c)
	return c, ok, err
}

func (m *Modulo) fornecedorOuClientePorNome(ctx context.Context, e tenant.EmpresaID, nome string) (string, bool, error) {
	var u nomeUnico
	ok, err := m.obter(ctx, e, skNomeDoFornecedorOuCliente(nome), &u)
	return u.ID, ok, err
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP

type respostaDoFornecedorOuCliente struct {
	ID          string    `json:"id"`
	Nome        string    `json:"nome"`
	Tipo        string    `json:"tipo"`
	Documento   *string   `json:"documento"`
	Telefone    *string   `json:"telefone"`
	Email       *string   `json:"email"`
	Observacoes *string   `json:"observacoes"`
	Funcao      *string   `json:"funcao"`
	ChavePix    *string   `json:"chavePix"`
	Salario     *Dinheiro `json:"salario"`
	Diaria      *Dinheiro `json:"diaria"`
	Ativa       bool      `json:"ativa"`
	Versao      int64     `json:"versao"`
}

func nulo(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deFornecedorOuCliente(c FornecedorOuCliente) respostaDoFornecedorOuCliente {
	return respostaDoFornecedorOuCliente{
		ID: c.ID, Nome: c.Nome, Tipo: c.Tipo, Documento: nulo(c.Documento), Telefone: nulo(c.Telefone),
		Email: nulo(c.Email), Observacoes: nulo(c.Observacoes), Ativa: c.Ativa, Versao: c.Versao,
		Funcao: nulo(c.Funcao), ChavePix: nulo(c.ChavePix), Salario: dinheiroNulo(c.Salario), Diaria: dinheiroNulo(c.Diaria),
	}
}

func (m *Modulo) listarFornecedoresOuClientes(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	busca := strings.TrimSpace(q.texto("busca"))
	tipoTexto := q.texto("tipo")
	ativas := q.booleano("ativas")
	funcionarios := q.booleano("funcionarios")
	pag := q.paginacao([]string{"nome", "criadoEm"}, "nome,asc")
	if q.err != nil {
		return q.err
	}
	tipo := ""
	if strings.TrimSpace(tipoTexto) != "" {
		var err error
		if tipo, err = tipoDeFornecedorOuCliente(tipoTexto); err != nil {
			return err
		}
	}
	itens, err := m.doTipo(r.Context(), empresa(r), "FORNECEDORCLIENTE#")
	if err != nil {
		return err
	}
	var todas []FornecedorOuCliente
	if err := attributevalue.UnmarshalListOfMaps(itens, &todas); err != nil {
		return err
	}
	digitos := somenteDigitos(busca)
	filtradas := todas[:0]
	for _, c := range todas {
		if busca != "" && !strings.Contains(strings.ToLower(c.Nome), strings.ToLower(busca)) &&
			(len(digitos) < 3 || !strings.Contains(c.Documento, digitos)) {
			continue
		}
		if tipo != "" && tipo != Ambos && c.Tipo != tipo && c.Tipo != Ambos {
			continue
		}
		// funcionário só aparece sem tipo (as sugestões da conta) ou com tipo=FUNCIONARIO; funcionarios=false o tira
		if c.Tipo == Funcionario && ((tipo != "" && tipo != Funcionario) || (funcionarios != nil && !*funcionarios)) {
			continue
		}
		if ativas != nil && *ativas && !c.Ativa {
			continue
		}
		filtradas = append(filtradas, c)
	}
	sort.SliceStable(filtradas, func(i, j int) bool {
		a, b := filtradas[i], filtradas[j]
		var c int
		if pag.Campo == "criadoEm" {
			c = compararInteiros(a.CriadoEm, b.CriadoEm)
		} else {
			c = compararTexto(a.Nome, b.Nome)
		}
		if pag.Decrescente {
			c = -c
		}
		if c == 0 {
			return a.ID < b.ID
		}
		return c < 0
	})
	pagina := paginar(filtradas, pag)
	resposta := Pagina[respostaDoFornecedorOuCliente]{Itens: make([]respostaDoFornecedorOuCliente, 0, len(pagina.Itens)),
		Pagina: pagina.Pagina, Tamanho: pagina.Tamanho, TotalItens: pagina.TotalItens, TotalPaginas: pagina.TotalPaginas}
	for _, c := range pagina.Itens {
		resposta.Itens = append(resposta.Itens, deFornecedorOuCliente(c))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

func compararInteiros(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

type respostaDoResumoDoFornecedorOuCliente struct {
	FornecedorOuCliente respostaDoFornecedorOuCliente `json:"fornecedorOuCliente"`
	ReceitasRecebidas   Dinheiro                      `json:"receitasRecebidas"`
	ReceitasPendentes   Dinheiro                      `json:"receitasPendentes"`
	DespesasPagas       Dinheiro                      `json:"despesasPagas"`
	DespesasPendentes   Dinheiro                      `json:"despesasPendentes"`
	QuantidadeDeContas  int64                         `json:"quantidadeDeContas"`
}

// buscarFornecedorOuCliente devolve o fornecedor ou cliente com o que já foi pago e recebido e o que está pendente com
// ele (lido do item de resumo, mantido na gravação de cada conta).
func (m *Modulo) buscarFornecedorOuCliente(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	c, ok, err := m.fornecedorOuCliente(r.Context(), e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroFornecedorOuClienteNaoEncontrado(id)
	}
	t, err := m.totais(r.Context(), e, skResumoDoFornecedorOuCliente(id))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDoResumoDoFornecedorOuCliente{
		FornecedorOuCliente: deFornecedorOuCliente(c), ReceitasRecebidas: t.ReceitasRecebidas, ReceitasPendentes: t.ReceitasPendentes,
		DespesasPagas: t.DespesasPagas, DespesasPendentes: t.DespesasPendentes, QuantidadeDeContas: t.Quantidade,
	})
}

func (m *Modulo) criarFornecedorOuCliente(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeFornecedorOuCliente
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	c := FornecedorOuCliente{ID: uuid.NewString(), Ativa: true, CriadoEm: m.agora().UnixMilli()}
	if err := p.dados(&c); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	if _, existe, err := m.fornecedorOuClientePorNome(ctx, e, c.Nome); err != nil || existe {
		if err != nil {
			return err
		}
		return erroFornecedorOuClienteJaExiste(c.Nome)
	}
	item, err := m.item(e, skFornecedorOuCliente(c.ID), c, nil)
	if err != nil {
		return err
	}
	nome, err := m.item(e, skNomeDoFornecedorOuCliente(c.Nome), nomeUnico{ID: c.ID}, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	t.gravar(nome, naoExiste, nil)
	if err := m.auditar(ctx, t, e, entFornecedorOuCliente, c.ID, nil, camposDoFornecedorOuCliente(c)); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroFornecedorOuClienteJaExiste(c.Nome)
		}
		return err
	}
	w.Header().Set("Location", raiz+"/fornecedores-e-clientes/"+c.ID)
	return web.JSON(w, http.StatusCreated, deFornecedorOuCliente(c))
}

func (m *Modulo) editarFornecedorOuCliente(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeFornecedorOuCliente
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	atual, ok, err := m.fornecedorOuCliente(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroFornecedorOuClienteNaoEncontrado(id)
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
	trocouChave := chaveDeNome(nova.Nome) != chaveDeNome(atual.Nome)
	if outra, existe, err := m.fornecedorOuClientePorNome(ctx, e, nova.Nome); err != nil || (existe && outra != id) {
		if err != nil {
			return err
		}
		return erroFornecedorOuClienteJaExiste(nova.Nome)
	}
	nova.Versao++
	item, err := m.item(e, skFornecedorOuCliente(id), nova, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	cond, valores := versaoIgual(atual.Versao)
	t.gravar(item, cond, valores)
	if trocouChave {
		t.excluir(m.chave(e, skNomeDoFornecedorOuCliente(atual.Nome)), "")
		nome, err := m.item(e, skNomeDoFornecedorOuCliente(nova.Nome), nomeUnico{ID: id}, nil)
		if err != nil {
			return err
		}
		t.gravar(nome, naoExiste, nil)
	}
	if err := m.auditar(ctx, t, e, entFornecedorOuCliente, id, camposDoFornecedorOuCliente(atual), camposDoFornecedorOuCliente(nova)); err != nil {
		return err
	}
	if nova.Nome != atual.Nome {
		if err := t.mensagem(m.fila, msgFornecedorOuClienteRenomeado, renomeado{EmpresaID: e.String(), ID: id, Nome: nova.Nome}); err != nil {
			return err
		}
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return m.conflitoDeVersaoOuNome(ctx, e, skFornecedorOuCliente(id), atual.Versao, erroFornecedorOuClienteJaExiste(nova.Nome))
		}
		return err
	}
	return web.JSON(w, http.StatusOK, deFornecedorOuCliente(nova))
}

// excluirFornecedorOuCliente só exclui quem não tem contas nem regras recorrentes.
func (m *Modulo) excluirFornecedorOuCliente(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	c, ok, err := m.fornecedorOuCliente(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroFornecedorOuClienteNaoEncontrado(id)
	}
	usos, err := m.doIndice(ctx, 2, pkPorFornecedorOuCliente(e, id), "", 1)
	if err != nil {
		return err
	}
	if len(usos) > 0 {
		return conflito("FORNECEDOR_OU_CLIENTE_EM_USO", "O fornecedor ou cliente tem lançamentos e não pode ser excluído. "+
			"Para tirá-lo das sugestões, desative-o.")
	}
	t := m.novaTransacao()
	t.excluir(m.chave(e, skFornecedorOuCliente(id)), "")
	t.excluir(m.chave(e, skNomeDoFornecedorOuCliente(c.Nome)), "")
	t.excluir(m.chave(e, skResumoDoFornecedorOuCliente(id)), "")
	if err := m.auditar(ctx, t, e, entFornecedorOuCliente, id, camposDoFornecedorOuCliente(c), nil); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func pkPorFornecedorOuCliente(e tenant.EmpresaID, id string) string {
	return dynamo.DaEmpresa(e, "FORNECEDORCLIENTE", id)
}

// ---------------------------------------------------------------------------------------------------------------
// CPF e CNPJ

func somenteDigitos(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

func repetido(d string) bool { return strings.Count(d, d[:1]) == len(d) }

func cpfValido(d string) bool {
	if len(d) != 11 || repetido(d) {
		return false
	}
	digito := func(n int) byte {
		soma := 0
		for i := 0; i < n; i++ {
			soma += int(d[i]-'0') * (n + 1 - i)
		}
		resto := (soma * 10) % 11
		if resto == 10 {
			resto = 0
		}
		return byte('0' + resto)
	}
	return d[9] == digito(9) && d[10] == digito(10)
}

func cnpjValido(d string) bool {
	if len(d) != 14 || repetido(d) {
		return false
	}
	digito := func(n int) byte {
		pesos := []int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}[13-n:]
		soma := 0
		for i := 0; i < n; i++ {
			soma += int(d[i]-'0') * pesos[i]
		}
		resto := soma % 11
		if resto < 2 {
			return '0'
		}
		return byte('0' + 11 - resto)
	}
	return d[12] == digito(12) && d[13] == digito(13)
}
