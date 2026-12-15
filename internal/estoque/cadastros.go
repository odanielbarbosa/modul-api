package estoque

import (
	"context"
	"net/http"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Unidades em que o material é contado, na ordem do enum do Java (o front mostra a sigla).
var unidades = []string{"UNIDADE", "PECA", "CAIXA", "PACOTE", "SACO", "ROLO", "BARRA", "LATA", "GALAO", "PAR",
	"CONJUNTO", "METRO", "METRO_QUADRADO", "METRO_CUBICO", "QUILO", "TONELADA", "LITRO"}

// Tipos de movimento, na ordem do enum do Java.
var tipos = []string{TipoEntrada, TipoSaida, TipoTransferencia, TipoAjuste}

// enumDe é o Enums.de do Java: sem diferença de maiúsculas; em branco ou desconhecido → 422 ESTOQUE.DADOS_INVALIDOS
// listando os aceitos.
func enumDe(texto, campo string, valores []string) (string, error) {
	rotulo := strings.ToUpper(campo[:1]) + campo[1:]
	if strings.TrimSpace(texto) == "" {
		return "", dadosInvalidos(rotulo + " é obrigatório.")
	}
	v := strings.ToUpper(strings.TrimSpace(texto))
	for _, aceito := range valores {
		if aceito == v {
			return v, nil
		}
	}
	return "", dadosInvalidos(rotulo + " inválido: " + texto + ". Use " + strings.Join(valores, ", ") + ".")
}

const (
	tamanhoMaximoNome       = 120
	tamanhoMaximoCodigo     = 40
	tamanhoMaximoObservacao = 500
	tamanhoMaximoDescricao  = 500
)

// ---------------------------------------------------------------------------------------------------------------
// Itens

// Material é o item SK = MATERIAL#<id>. Vazio = nulo; o saldo não fica aqui (é por local, nos itens SALDO#).
type Material struct {
	ID            string `dynamodbav:"id"`
	Nome          string `dynamodbav:"nome"`
	Codigo        string `dynamodbav:"codigo,omitempty"`
	Unidade       string `dynamodbav:"unidade"`
	EstoqueMinimo *int64 `dynamodbav:"estoqueMinimo,omitempty"` // milésimos
	Ativo         bool   `dynamodbav:"ativo"`
	Observacao    string `dynamodbav:"observacao,omitempty"`
	CriadoEm      int64  `dynamodbav:"criadoEm"`
	Versao        int64  `dynamodbav:"versao"`
	// CustoMedio é o custo médio ponderado de uma unidade, em centavos (nil = nenhuma entrada com custo ainda); muda
	// a cada entrada com custo, na transação dela (custo.go).
	CustoMedio *int64 `dynamodbav:"custoMedio,omitempty"`
	// UltimoCusto é o custo de uma unidade na última entrada com custo (com frete e desconto rateados), em centavos.
	UltimoCusto *int64 `dynamodbav:"ultimoCusto,omitempty"`
	// CustoSeq conta as mudanças de custo: a entrada grava com a condição de que ele não mudou desde a leitura.
	CustoSeq int64 `dynamodbav:"custoSeq,omitempty"`
}

// abaixoDoMinimo: com estoque mínimo definido e o saldo total abaixo dele.
func (mat Material) abaixoDoMinimo(saldoTotal Quantidade) bool {
	return mat.EstoqueMinimo != nil && int64(saldoTotal) < *mat.EstoqueMinimo
}

// Local é o item SK = LOCAL#<id>.
type Local struct {
	ID        string `dynamodbav:"id"`
	Nome      string `dynamodbav:"nome"`
	Descricao string `dynamodbav:"descricao,omitempty"`
	Ativo     bool   `dynamodbav:"ativo"`
	CriadoEm  int64  `dynamodbav:"criadoEm"`
	Versao    int64  `dynamodbav:"versao"`
	// CentroDeCustoID e CentroDeCustoNome (cópia): a obra (centro de custo do Financeiro) que este local é; a saída
	// daqui já vem com ela.
	CentroDeCustoID   string `dynamodbav:"centroDeCustoId,omitempty"`
	CentroDeCustoNome string `dynamodbav:"centroDeCustoNome,omitempty"`
}

// Saldo é o item SK = SALDO#<material>#<local>: quanto há do material no local, em milésimos (nunca negativo).
type Saldo struct {
	MaterialID string `dynamodbav:"materialId"`
	LocalID    string `dynamodbav:"localId"`
	Quantidade int64  `dynamodbav:"quantidade"`
}

// marcaDoNome é o item NOME_MATERIAL# / NOME_LOCAL#: o dono do nome na empresa.
type marcaDoNome struct {
	ID string `dynamodbav:"id"`
}

func skMaterial(id string) string           { return "MATERIAL#" + id }
func skLocal(id string) string              { return "LOCAL#" + id }
func skNomeMaterial(nome string) string     { return "NOME_MATERIAL#" + strings.ToLower(nome) }
func skNomeLocal(nome string) string        { return "NOME_LOCAL#" + strings.ToLower(nome) }
func skSaldo(material, local string) string { return "SALDO#" + material + "#" + local }
func skUsoMaterial(id string) string        { return "USO#MATERIAL#" + id }
func skUsoLocal(id string) string           { return "USO#LOCAL#" + id }

const (
	prefixoDosMateriais = "MATERIAL#"
	prefixoDosLocais    = "LOCAL#"
	prefixoDosSaldos    = "SALDO#"
)

// ---------------------------------------------------------------------------------------------------------------
// Respostas

type respostaDoMaterial struct {
	ID             string      `json:"id"`
	Nome           string      `json:"nome"`
	Codigo         *string     `json:"codigo"`
	Unidade        string      `json:"unidade"`
	EstoqueMinimo  *Quantidade `json:"estoqueMinimo"`
	Ativo          bool        `json:"ativo"`
	Observacao     *string     `json:"observacao"`
	SaldoTotal     Quantidade  `json:"saldoTotal"`
	AbaixoDoMinimo bool        `json:"abaixoDoMinimo"`
	CriadoEm       Instante    `json:"criadoEm"`
	Versao         int64       `json:"versao"`
	CustoMedio     *Dinheiro   `json:"custoMedio"`
	UltimoCusto    *Dinheiro   `json:"ultimoCusto"`
	ValorEmEstoque *Dinheiro   `json:"valorEmEstoque"`
}

// materialComSaldo é o material e a soma do saldo dele em todos os locais.
type materialComSaldo struct {
	Material
	saldoTotal Quantidade
}

func deMaterial(c materialComSaldo) respostaDoMaterial {
	r := respostaDoMaterial{ID: c.ID, Nome: c.Nome, Codigo: nulo(c.Codigo), Unidade: c.Unidade, Ativo: c.Ativo,
		Observacao: nulo(c.Observacao), SaldoTotal: c.saldoTotal, AbaixoDoMinimo: c.abaixoDoMinimo(c.saldoTotal),
		CriadoEm: Instante(c.CriadoEm), Versao: c.Versao}
	if c.EstoqueMinimo != nil {
		q := Quantidade(*c.EstoqueMinimo)
		r.EstoqueMinimo = &q
	}
	r.CustoMedio, r.UltimoCusto = dinheiroOuNulo(c.CustoMedio), dinheiroOuNulo(c.UltimoCusto)
	r.ValorEmEstoque = valorEmEstoque(c.saldoTotal, c.CustoMedio)
	return r
}

type respostaDoLocal struct {
	ID                string   `json:"id"`
	Nome              string   `json:"nome"`
	Descricao         *string  `json:"descricao"`
	Ativo             bool     `json:"ativo"`
	CriadoEm          Instante `json:"criadoEm"`
	Versao            int64    `json:"versao"`
	CentroDeCustoID   *string  `json:"centroDeCustoId"`
	CentroDeCustoNome *string  `json:"centroDeCustoNome"`
}

func deLocal(l Local) respostaDoLocal {
	return respostaDoLocal{ID: l.ID, Nome: l.Nome, Descricao: nulo(l.Descricao), Ativo: l.Ativo,
		CriadoEm: Instante(l.CriadoEm), Versao: l.Versao, CentroDeCustoID: nulo(l.CentroDeCustoID),
		CentroDeCustoNome: nulo(l.CentroDeCustoNome)}
}

// ---------------------------------------------------------------------------------------------------------------
// Repositório

func (m *Modulo) materialExistente(ctx context.Context, e tenant.EmpresaID, id string) (Material, error) {
	var mat Material
	ok, err := m.obter(ctx, e, skMaterial(id), &mat)
	if err == nil && !ok {
		err = erroMaterialNaoEncontrado(id)
	}
	return mat, err
}

func (m *Modulo) localExistente(ctx context.Context, e tenant.EmpresaID, id string) (Local, error) {
	var l Local
	ok, err := m.obter(ctx, e, skLocal(id), &l)
	if err == nil && !ok {
		err = erroLocalNaoEncontrado(id)
	}
	return l, err
}

// dono do nome na empresa ("" = livre).
func (m *Modulo) donoDoNome(ctx context.Context, e tenant.EmpresaID, sk string) (string, error) {
	var marca marcaDoNome
	_, err := m.obter(ctx, e, sk, &marca)
	return marca.ID, err
}

// saldoTotal soma o saldo do material em todos os locais.
func (m *Modulo) saldoTotal(ctx context.Context, e tenant.EmpresaID, material string) (Quantidade, error) {
	saldos, err := doTipo[Saldo](ctx, m, e, prefixoDosSaldos+material+"#")
	var total int64
	for _, sl := range saldos {
		total += sl.Quantidade
	}
	return Quantidade(total), err
}

// usado diz se a marca de uso existe (o material ou local tem movimento, cancelado ou não).
func (m *Modulo) usado(ctx context.Context, e tenant.EmpresaID, sk string) (bool, error) {
	var nada struct{}
	return m.obter(ctx, e, sk, &nada)
}

// ---------------------------------------------------------------------------------------------------------------
// Materiais

type corpoDoMaterialNovo struct {
	Nome          string   `json:"nome" validate:"naovazio,max=120" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 120 caracteres"`
	Codigo        *string  `json:"codigo" validate:"omitempty,max=40" msg:"max:código deve ter no máximo 40 caracteres"`
	Unidade       string   `json:"unidade" validate:"naovazio" msg:"naovazio:unidade é obrigatória"`
	EstoqueMinimo *decimal `json:"estoqueMinimo"`
	Observacao    *string  `json:"observacao" validate:"omitempty,max=500" msg:"max:observação deve ter no máximo 500 caracteres"`
}

type corpoDaEdicaoDoMaterial struct {
	Nome          string   `json:"nome" validate:"naovazio,max=120" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 120 caracteres"`
	Codigo        *string  `json:"codigo" validate:"omitempty,max=40" msg:"max:código deve ter no máximo 40 caracteres"`
	Unidade       string   `json:"unidade" validate:"naovazio" msg:"naovazio:unidade é obrigatória"`
	EstoqueMinimo *decimal `json:"estoqueMinimo"`
	Observacao    *string  `json:"observacao" validate:"omitempty,max=500" msg:"max:observação deve ter no máximo 500 caracteres"`
	Ativo         *bool    `json:"ativo"`
	Versao        *int64   `json:"versao"`
}

// alterar é o Material.alterar do Java: troca todos os dados editáveis, validando na ordem dele.
func (mat *Material) alterar(nome string, codigo *string, unidade string, minimo *decimal, observacao *string, ativo bool) error {
	var err error
	if mat.Nome, err = textoObrigatorio(nome, "Nome", tamanhoMaximoNome); err != nil {
		return err
	}
	if mat.Codigo, err = textoOpcional(codigo, "Código", tamanhoMaximoCodigo); err != nil {
		return err
	}
	if mat.Unidade, err = enumDe(unidade, "unidade", unidades); err != nil {
		return err
	}
	mat.EstoqueMinimo = nil
	if minimo != nil {
		q, err := quantidadeNaoNegativa(minimo, "Estoque mínimo")
		if err != nil {
			return err
		}
		v := int64(q)
		mat.EstoqueMinimo = &v
	}
	if mat.Observacao, err = textoOpcional(observacao, "Observação", tamanhoMaximoObservacao); err != nil {
		return err
	}
	mat.Ativo = ativo
	return nil
}

func erroMaterialJaExiste(nome string) error {
	return conflito("MATERIAL_JA_EXISTE", "Já existe um material chamado \""+nome+"\".")
}

func erroLocalJaExiste(nome string) error {
	return conflito("LOCAL_JA_EXISTE", "Já existe um local chamado \""+nome+"\".")
}

// criarMaterial cadastra um material ativo (nome repetido na empresa, sem diferenciar maiúsculas → 409
// ESTOQUE.MATERIAL_JA_EXISTE).
func (m *Modulo) criarMaterial(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoMaterialNovo
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	mat := Material{ID: uuid.NewString(), CriadoEm: m.agora().UnixMilli()}
	if err := mat.alterar(corpo.Nome, corpo.Codigo, corpo.Unidade, corpo.EstoqueMinimo, corpo.Observacao, true); err != nil {
		return err
	}
	if dono, err := m.donoDoNome(ctx, e, skNomeMaterial(mat.Nome)); err != nil || dono != "" {
		if err == nil {
			err = erroMaterialJaExiste(mat.Nome)
		}
		return err
	}
	item, err := m.item(e, skMaterial(mat.ID), mat)
	if err != nil {
		return err
	}
	marca, err := m.item(e, skNomeMaterial(mat.Nome), marcaDoNome{ID: mat.ID})
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	t.gravar(marca, naoExiste, nil)
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroMaterialJaExiste(mat.Nome)
		}
		return err
	}
	w.Header().Set("Location", raiz+"/materiais/"+mat.ID)
	return web.JSON(w, http.StatusCreated, deMaterial(materialComSaldo{Material: mat}))
}

func (m *Modulo) buscarMaterial(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	mat, err := m.materialExistente(ctx, e, id)
	if err != nil {
		return err
	}
	total, err := m.saldoTotal(ctx, e, id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deMaterial(materialComSaldo{mat, total}))
}

// editarMaterial substitui os dados (ativo ausente = mantém), com o controle otimista pela versão que o cliente leu. O
// custo (custoMedio, ultimoCusto) não é editável: se uma entrada o mudou entre a leitura e a gravação, lê de novo e
// grava outra vez (a versão do cliente continua valendo).
func (m *Modulo) editarMaterial(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaEdicaoDoMaterial
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	primeira := int64(-1)
	for tentativa := 1; ; tentativa++ {
		mat, err := m.materialExistente(ctx, e, id)
		if err != nil {
			return err
		}
		if err := exigirVersao(corpo.Versao, mat.Versao); err != nil {
			return err
		}
		if primeira >= 0 && mat.Versao != primeira {
			return erros.VersaoDesatualizada // outra edição chegou no meio
		}
		primeira = mat.Versao
		nomeAntes, lida, custoLido := mat.Nome, mat.Versao, mat.CustoSeq
		ativo := mat.Ativo
		if corpo.Ativo != nil {
			ativo = *corpo.Ativo
		}
		if err := mat.alterar(corpo.Nome, corpo.Codigo, corpo.Unidade, corpo.EstoqueMinimo, corpo.Observacao, ativo); err != nil {
			return err
		}
		t := m.novaTransacao()
		if err := m.trocarNome(ctx, t, e, skNomeMaterial(nomeAntes), skNomeMaterial(mat.Nome), id, erroMaterialJaExiste(mat.Nome)); err != nil {
			return err
		}
		mat.Versao = lida + 1
		item, err := m.item(e, skMaterial(id), mat)
		if err != nil {
			return err
		}
		posicao := t.proximo()
		cond, valores := versaoIgual(lida)
		cond += " AND " + condicaoDoCusto
		valores[":custoLido"] = n(custoLido)
		t.gravar(item, cond, valores)
		if err := m.executar(ctx, t); err != nil {
			if recusados(err)[posicao] {
				if tentativa < 5 {
					continue // na volta: a versão mudou = 409; só o custo mudou = grava de novo
				}
				return erros.VersaoDesatualizada
			}
			if dynamo.CondicaoFalhou(err) {
				return erroMaterialJaExiste(mat.Nome)
			}
			return err
		}
		total, err := m.saldoTotal(ctx, e, id)
		if err != nil {
			return err
		}
		return web.JSON(w, http.StatusOK, deMaterial(materialComSaldo{mat, total}))
	}
}

// trocarNome põe na transação a troca da marca do nome, se ele mudou (sem contar maiúsculas): o nome novo de outro
// cadastro → jaExiste.
func (m *Modulo) trocarNome(ctx context.Context, t *transacao, e tenant.EmpresaID, antes, depois, id string, jaExiste error) error {
	if antes == depois {
		return nil
	}
	dono, err := m.donoDoNome(ctx, e, depois)
	if err != nil {
		return err
	}
	if dono != "" && dono != id {
		return jaExiste
	}
	marca, err := m.item(e, depois, marcaDoNome{ID: id})
	if err != nil {
		return err
	}
	t.excluir(m.chave(e, antes), "", nil)
	t.gravar(marca, naoExiste, nil)
	return nil
}

// excluirMaterial apaga (de verdade) um material sem movimentos; com movimentos → 409 ESTOQUE.MATERIAL_EM_USO
// (desative).
func (m *Modulo) excluirMaterial(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	mat, err := m.materialExistente(ctx, e, id)
	if err != nil {
		return err
	}
	return m.excluirCadastro(ctx, w, e, skMaterial(id), skNomeMaterial(mat.Nome), skUsoMaterial(id),
		erroMaterialNaoEncontrado(id), conflito("MATERIAL_EM_USO",
			"O material tem movimentos e não pode ser excluído. Desative-o para que não apareça nas escolhas."))
}

// excluirCadastro apaga o cadastro e a marca do nome se não houver a marca de uso (na mesma transação: um movimento
// que chegue junto ou acha o cadastro, e a exclusão falha, ou não acha, e o movimento falha).
func (m *Modulo) excluirCadastro(ctx context.Context, w http.ResponseWriter, e tenant.EmpresaID, sk, skNome, skUso string,
	naoAchou, emUso error) error {
	if usado, err := m.usado(ctx, e, skUso); err != nil || usado {
		if err == nil {
			err = emUso
		}
		return err
	}
	t := m.novaTransacao()
	t.conferir(m.chave(e, skUso), naoExiste, nil)
	t.excluir(m.chave(e, sk), existe, nil)
	t.excluir(m.chave(e, skNome), "", nil)
	if err := m.executar(ctx, t); err != nil {
		switch rec := recusados(err); {
		case rec[0]:
			return emUso
		case rec[1]:
			return naoAchou
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// listarMateriais: busca no nome ou código, situação (ativo ausente = todos) e abaixoDoMinimo=true (só os com
// estoque mínimo e saldo total abaixo dele), com o saldo total de cada um.
func (m *Modulo) listarMateriais(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	busca := strings.ToLower(c.texto("busca"))
	ativo := c.booleano("ativo")
	abaixo := c.booleano("abaixoDoMinimo")
	p := c.paginacao([]string{"nome", "codigo", "saldoTotal", "criadoEm"}, "nome,asc")
	if c.err != nil {
		return c.err
	}
	ctx, e := r.Context(), empresa(r)
	materiais, err := doTipo[Material](ctx, m, e, prefixoDosMateriais)
	if err != nil {
		return err
	}
	totais, err := m.totaisPorMaterial(ctx, e)
	if err != nil {
		return err
	}
	var lista []materialComSaldo
	for _, mat := range materiais {
		item := materialComSaldo{mat, totais[mat.ID]}
		if busca != "" && !contem(mat.Nome, busca) && !contem(mat.Codigo, busca) {
			continue
		}
		if ativo != nil && mat.Ativo != *ativo {
			continue
		}
		if abaixo != nil && *abaixo && !mat.abaixoDoMinimo(item.saldoTotal) {
			continue
		}
		lista = append(lista, item)
	}
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		if cmp, nulos := ordemDoMaterial(a, b, p.Campo); nulos != 0 {
			return nulos < 0
		} else if cmp != 0 {
			if p.Decrescente {
				return cmp > 0
			}
			return cmp < 0
		}
		return a.ID < b.ID
	})
	return web.JSON(w, http.StatusOK, paginar(lista, p, deMaterial))
}

// ordemDoMaterial compara pelo campo; nulos != 0 quando só um dos dois é nulo (nulo vai por último nas duas
// direções, o NULLS LAST do Java).
func ordemDoMaterial(a, b materialComSaldo, campo string) (cmp, nulos int) {
	switch campo {
	case "codigo":
		switch {
		case a.Codigo == "" && b.Codigo != "":
			return 0, 1
		case a.Codigo != "" && b.Codigo == "":
			return 0, -1
		}
		return compararTexto(a.Codigo, b.Codigo), 0
	case "saldoTotal":
		return comparar(int64(a.saldoTotal), int64(b.saldoTotal)), 0
	case "criadoEm":
		return comparar(a.CriadoEm, b.CriadoEm), 0
	}
	return compararTexto(a.Nome, b.Nome), 0
}

// totaisPorMaterial soma os saldos de cada material.
func (m *Modulo) totaisPorMaterial(ctx context.Context, e tenant.EmpresaID) (map[string]Quantidade, error) {
	saldos, err := doTipo[Saldo](ctx, m, e, prefixoDosSaldos)
	totais := map[string]Quantidade{}
	for _, sl := range saldos {
		totais[sl.MaterialID] += Quantidade(sl.Quantidade)
	}
	return totais, err
}

// ---------------------------------------------------------------------------------------------------------------
// Locais

type corpoDoLocalNovo struct {
	Nome      string  `json:"nome" validate:"naovazio,max=120" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 120 caracteres"`
	Descricao *string `json:"descricao" validate:"omitempty,max=500" msg:"max:descrição deve ter no máximo 500 caracteres"`
	// CentroDeCustoID liga o local a uma obra do Financeiro (opcional).
	CentroDeCustoID *idJSON `json:"centroDeCustoId"`
}

type corpoDaEdicaoDoLocal struct {
	Nome      string  `json:"nome" validate:"naovazio,max=120" msg:"naovazio:nome é obrigatório|max:nome deve ter no máximo 120 caracteres"`
	Descricao *string `json:"descricao" validate:"omitempty,max=500" msg:"max:descrição deve ter no máximo 500 caracteres"`
	Ativo     *bool   `json:"ativo"`
	Versao    *int64  `json:"versao"`
	// CentroDeCustoID: a obra do local; o PUT substitui tudo (ausente ou null = o local deixa de ser a obra).
	CentroDeCustoID *idJSON `json:"centroDeCustoId"`
}

// ligarObra troca a obra do local: a mesma de antes não pede o Financeiro de novo (o nome copiado fica); outra é
// conferida pela porta (Financeiro indisponível = 422, centro de outra empresa ou inexistente = 404).
func (m *Modulo) ligarObra(ctx context.Context, e tenant.EmpresaID, l *Local, centro *idJSON) error {
	if centro == nil {
		l.CentroDeCustoID, l.CentroDeCustoNome = "", ""
		return nil
	}
	if string(*centro) == l.CentroDeCustoID {
		return nil
	}
	nome, err := m.obraDoFinanceiro(ctx, e, string(*centro))
	if err != nil {
		return err
	}
	l.CentroDeCustoID, l.CentroDeCustoNome = string(*centro), nome
	return nil
}

// alterar é o Local.alterar do Java.
func (l *Local) alterar(nome string, descricao *string, ativo bool) error {
	var err error
	if l.Nome, err = textoObrigatorio(nome, "Nome", tamanhoMaximoNome); err != nil {
		return err
	}
	if l.Descricao, err = textoOpcional(descricao, "Descrição", tamanhoMaximoDescricao); err != nil {
		return err
	}
	l.Ativo = ativo
	return nil
}

// criarLocal cadastra um local ativo (nome repetido na empresa → 409 ESTOQUE.LOCAL_JA_EXISTE).
func (m *Modulo) criarLocal(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoLocalNovo
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	l := Local{ID: uuid.NewString(), CriadoEm: m.agora().UnixMilli()}
	if err := l.alterar(corpo.Nome, corpo.Descricao, true); err != nil {
		return err
	}
	if err := m.ligarObra(ctx, e, &l, corpo.CentroDeCustoID); err != nil {
		return err
	}
	if dono, err := m.donoDoNome(ctx, e, skNomeLocal(l.Nome)); err != nil || dono != "" {
		if err == nil {
			err = erroLocalJaExiste(l.Nome)
		}
		return err
	}
	item, err := m.item(e, skLocal(l.ID), l)
	if err != nil {
		return err
	}
	marca, err := m.item(e, skNomeLocal(l.Nome), marcaDoNome{ID: l.ID})
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	t.gravar(marca, naoExiste, nil)
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroLocalJaExiste(l.Nome)
		}
		return err
	}
	w.Header().Set("Location", raiz+"/locais/"+l.ID)
	return web.JSON(w, http.StatusCreated, deLocal(l))
}

func (m *Modulo) buscarLocal(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	l, err := m.localExistente(r.Context(), empresa(r), id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deLocal(l))
}

// editarLocal substitui os dados (ativo ausente = mantém), com o controle otimista pela versão que o cliente leu.
func (m *Modulo) editarLocal(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaEdicaoDoLocal
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	l, err := m.localExistente(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, l.Versao); err != nil {
		return err
	}
	nomeAntes, lida := l.Nome, l.Versao
	ativo := l.Ativo
	if corpo.Ativo != nil {
		ativo = *corpo.Ativo
	}
	if err := l.alterar(corpo.Nome, corpo.Descricao, ativo); err != nil {
		return err
	}
	if err := m.ligarObra(ctx, e, &l, corpo.CentroDeCustoID); err != nil {
		return err
	}
	t := m.novaTransacao()
	if err := m.trocarNome(ctx, t, e, skNomeLocal(nomeAntes), skNomeLocal(l.Nome), id, erroLocalJaExiste(l.Nome)); err != nil {
		return err
	}
	l.Versao = lida + 1
	item, err := m.item(e, skLocal(id), l)
	if err != nil {
		return err
	}
	posicao := t.proximo()
	cond, valores := versaoIgual(lida)
	t.gravar(item, cond, valores)
	if err := m.executar(ctx, t); err != nil {
		if recusados(err)[posicao] {
			return erros.VersaoDesatualizada
		}
		if dynamo.CondicaoFalhou(err) {
			return erroLocalJaExiste(l.Nome)
		}
		return err
	}
	return web.JSON(w, http.StatusOK, deLocal(l))
}

// excluirLocal apaga (de verdade) um local sem movimentos; com movimentos → 409 ESTOQUE.LOCAL_EM_USO (desative).
func (m *Modulo) excluirLocal(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	l, err := m.localExistente(ctx, e, id)
	if err != nil {
		return err
	}
	return m.excluirCadastro(ctx, w, e, skLocal(id), skNomeLocal(l.Nome), skUsoLocal(id),
		erroLocalNaoEncontrado(id), conflito("LOCAL_EM_USO",
			"O local tem movimentos e não pode ser excluído. Desative-o para que não apareça nas escolhas."))
}

// listarLocais: busca no nome e situação (ativo ausente = todos).
func (m *Modulo) listarLocais(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	busca := strings.ToLower(c.texto("busca"))
	ativo := c.booleano("ativo")
	p := c.paginacao([]string{"nome", "criadoEm"}, "nome,asc")
	if c.err != nil {
		return c.err
	}
	locais, err := doTipo[Local](r.Context(), m, empresa(r), prefixoDosLocais)
	if err != nil {
		return err
	}
	lista := locais[:0]
	for _, l := range locais {
		if (busca == "" || contem(l.Nome, busca)) && (ativo == nil || l.Ativo == *ativo) {
			lista = append(lista, l)
		}
	}
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		cmp := compararTexto(a.Nome, b.Nome)
		if p.Campo == "criadoEm" {
			cmp = comparar(a.CriadoEm, b.CriadoEm)
		}
		if cmp != 0 {
			if p.Decrescente {
				return cmp > 0
			}
			return cmp < 0
		}
		return a.ID < b.ID
	})
	return web.JSON(w, http.StatusOK, paginar(lista, p, deLocal))
}
