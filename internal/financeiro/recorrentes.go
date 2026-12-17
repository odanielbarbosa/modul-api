package financeiro

import (
	"context"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Periodicidades da regra recorrente.
const (
	Mensal = "MENSAL"
	Anual  = "ANUAL"
)

// Recorrente é a regra de uma conta que se repete (aluguel, salário). As ocorrências em aberto (as
// futuras e as vencidas que ninguém lançou nem dispensou) aparecem na listagem como projeção; pagar uma ocorrência é registrá-la (POST /contas com recorrenteId).
type Recorrente struct {
	ID                      string   `dynamodbav:"id"`
	Tipo                    string   `dynamodbav:"tipo"`
	Valor                   Dinheiro `dynamodbav:"valor"`
	Descricao               string   `dynamodbav:"descricao"`
	CategoriaID             string   `dynamodbav:"categoriaId"`
	Categoria               string   `dynamodbav:"categoria"`
	Periodicidade           string   `dynamodbav:"periodicidade"`
	DataBase                string   `dynamodbav:"dataBase"`
	VigenciaInicio          string   `dynamodbav:"vigenciaInicio"`
	VigenciaFim             string   `dynamodbav:"vigenciaFim,omitempty"`
	Ativo                   bool     `dynamodbav:"ativo"`
	CentroDeCustoID         string   `dynamodbav:"centroDeCustoId,omitempty"`
	CentroDeCustoNome       string   `dynamodbav:"centroDeCustoNome,omitempty"`
	FornecedorOuClienteID   string   `dynamodbav:"fornecedorOuClienteId,omitempty"`
	FornecedorOuClienteNome string   `dynamodbav:"fornecedorOuClienteNome,omitempty"`
	CriadoEm                int64    `dynamodbav:"criadoEm"`
	Versao                  int64    `dynamodbav:"versao"`
}

func skRecorrente(id string) string { return "RECORRENTE#" + id }

func erroRecorrenteNaoEncontrado(id string) error {
	return naoEncontrado("RECORRENTE_NAO_ENCONTRADO", "Regra recorrente não encontrada: "+id)
}

func periodicidade(texto string) (string, error) {
	if strings.TrimSpace(texto) == "" {
		return "", dadosInvalidos("Periodicidade é obrigatória (MENSAL ou ANUAL).")
	}
	switch p := strings.ToUpper(strings.TrimSpace(texto)); p {
	case Mensal, Anual:
		return p, nil
	}
	return "", dadosInvalidos("Periodicidade inválida. Use MENSAL ou ANUAL.")
}

func (m *Modulo) recorrente(ctx context.Context, e tenant.EmpresaID, id string) (Recorrente, bool, error) {
	var r Recorrente
	ok, err := m.obter(ctx, e, skRecorrente(id), &r)
	return r, ok, err
}

func (m *Modulo) recorrentes(ctx context.Context, e tenant.EmpresaID) ([]Recorrente, error) {
	itens, err := m.doTipo(ctx, e, "RECORRENTE#")
	if err != nil {
		return nil, err
	}
	var lista []Recorrente
	return lista, attributevalue.UnmarshalListOfMaps(itens, &lista)
}

// gravarRecorrente grava a regra nos índices de centro de custo, fornecedor ou cliente e categoria (é "uso" deles, como
// no Java), com a trilha de auditoria. antes nil = regra nova; senão, a gravação exige que a regra ainda esteja na
// versão de antes.
func (m *Modulo) gravarRecorrente(ctx context.Context, e tenant.EmpresaID, antes *Recorrente, r Recorrente) error {
	sk := skRecorrente(r.ID)
	extras := map[string]string{}
	por := func(i int, pk string) {
		_, a, b := dynamo.Indice(i)
		extras[a], extras[b] = pk, sk
	}
	if r.CentroDeCustoID != "" {
		por(1, pkPorCentroDeCusto(e, r.CentroDeCustoID))
	}
	if r.FornecedorOuClienteID != "" {
		por(2, pkPorFornecedorOuCliente(e, r.FornecedorOuClienteID))
	}
	por(4, pkPorCategoria(e, r.CategoriaID))
	item, err := m.item(e, sk, r, extras)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	var camposAntes campos
	if antes == nil {
		t.gravar(item, naoExiste, nil)
	} else {
		cond, valores := versaoIgual(antes.Versao)
		t.gravar(item, cond, valores)
		camposAntes = camposDaRecorrente(*antes)
	}
	if err := m.auditar(ctx, t, e, entRecorrente, r.ID, camposAntes, camposDaRecorrente(r)); err != nil {
		return err
	}
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	return err
}

type respostaDaRecorrente struct {
	ID                      string   `json:"id"`
	EmpresaID               string   `json:"empresaId"`
	Tipo                    string   `json:"tipo"`
	Valor                   Dinheiro `json:"valor"`
	Descricao               string   `json:"descricao"`
	Categoria               string   `json:"categoria"`
	Periodicidade           string   `json:"periodicidade"`
	DataBase                Data     `json:"dataBase"`
	VigenciaInicio          Data     `json:"vigenciaInicio"`
	VigenciaFim             Data     `json:"vigenciaFim"`
	Ativo                   bool     `json:"ativo"`
	CriadoEm                Instante `json:"criadoEm"`
	Versao                  int64    `json:"versao"`
	CentroDeCustoID         *string  `json:"centroDeCustoId"`
	CentroDeCustoNome       *string  `json:"centroDeCustoNome"`
	FornecedorOuClienteID   *string  `json:"fornecedorOuClienteId"`
	FornecedorOuClienteNome *string  `json:"fornecedorOuClienteNome"`
}

func deRecorrente(e tenant.EmpresaID, r Recorrente) respostaDaRecorrente {
	return respostaDaRecorrente{
		ID: r.ID, EmpresaID: e.String(), Tipo: r.Tipo, Valor: r.Valor, Descricao: r.Descricao, Categoria: r.Categoria,
		Periodicidade: r.Periodicidade, DataBase: dataGravada(r.DataBase), VigenciaInicio: dataGravada(r.VigenciaInicio),
		VigenciaFim: dataGravada(r.VigenciaFim), Ativo: r.Ativo, CriadoEm: Instante(r.CriadoEm), Versao: r.Versao,
		CentroDeCustoID: nulo(r.CentroDeCustoID), CentroDeCustoNome: nulo(r.CentroDeCustoNome), FornecedorOuClienteID: nulo(r.FornecedorOuClienteID),
		FornecedorOuClienteNome: nulo(r.FornecedorOuClienteNome),
	}
}

type pedidoDeRecorrente struct {
	Tipo                  string         `json:"tipo" validate:"naovazio" msg:"naovazio:tipo é obrigatório (RECEITA ou DESPESA)"`
	Valor                 valorInformado `json:"valor"`
	Descricao             string         `json:"descricao" validate:"naovazio" msg:"naovazio:descrição é obrigatória"`
	Categoria             string         `json:"categoria" validate:"naovazio" msg:"naovazio:categoria é obrigatória"`
	Periodicidade         string         `json:"periodicidade" validate:"naovazio" msg:"naovazio:periodicidade é obrigatória (MENSAL ou ANUAL)"`
	DataBase              Data           `json:"dataBase"`
	VigenciaInicio        Data           `json:"vigenciaInicio"`
	VigenciaFim           Data           `json:"vigenciaFim"`
	CentroDeCustoID       *idJSON        `json:"centroDeCustoId"`
	FornecedorOuClienteID *idJSON        `json:"fornecedorOuClienteId"`
}

func (p *pedidoDeRecorrente) camposManuais() []erros.CampoInvalido {
	campos := regrasDoValor{campo: "valor", obrigatorio: true, positivo: true, msgNulo: "valor é obrigatório",
		msgSinal: "valor deve ser maior que zero"}.conferir(p.Valor)
	if p.DataBase.Zero() {
		campos = append(campos, erros.CampoInvalido{Campo: "dataBase", Mensagem: "dataBase é obrigatória"})
	}
	if p.VigenciaInicio.Zero() {
		campos = append(campos, erros.CampoInvalido{Campo: "vigenciaInicio", Mensagem: "vigência de início é obrigatória"})
	}
	return campos
}

// registrarRecorrente segue a ordem do Java: tipo, categoria (o catálogo cadastra), periodicidade, centro de custo,
// fornecedor ou cliente e o valor.
func (m *Modulo) registrarRecorrente(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeRecorrente
	if err := lerCorpo(r, &p, false, p.camposManuais); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	tipo, err := tipoDeConta(p.Tipo)
	if err != nil {
		return err
	}
	if _, err := nomeDeCategoria(p.Categoria); err != nil {
		return err
	}
	c, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, tipo)
	if err != nil {
		return err
	}
	per, err := periodicidade(p.Periodicidade)
	if err != nil {
		return err
	}
	var vinculos Conta
	if err := m.vincular(ctx, e, &vinculos, p.CentroDeCustoID.texto(), p.FornecedorOuClienteID.texto()); err != nil {
		return err
	}
	if err := valorGrande(p.Valor); err != nil {
		return err
	}
	if p.Valor.centavos <= 0 {
		return dadosInvalidos("Valor deve ser maior que zero.")
	}
	regra := Recorrente{
		ID: uuid.NewString(), Tipo: tipo, Valor: p.Valor.centavos, Descricao: strings.TrimSpace(p.Descricao),
		CategoriaID: c.ID, Categoria: c.Nome, Periodicidade: per, DataBase: p.DataBase.String(),
		VigenciaInicio: p.VigenciaInicio.String(), VigenciaFim: p.VigenciaFim.String(), Ativo: true,
		CentroDeCustoID: vinculos.CentroDeCustoID, CentroDeCustoNome: vinculos.CentroDeCustoNome, FornecedorOuClienteID: vinculos.FornecedorOuClienteID,
		FornecedorOuClienteNome: vinculos.FornecedorOuClienteNome, CriadoEm: m.agora().UnixMilli(),
	}
	if err := m.gravarRecorrente(ctx, e, nil, regra); err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/contas-recorrentes/"+regra.ID)
	return web.JSON(w, http.StatusCreated, deRecorrente(e, regra))
}

// cancelarRecorrente desativa a regra: as projeções somem; o que já foi lançado fica.
func (m *Modulo) cancelarRecorrente(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	regra, ok, err := m.recorrente(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroRecorrenteNaoEncontrado(id)
	}
	if regra.Ativo {
		antes := regra
		regra.Ativo = false
		regra.Versao++
		if err := m.gravarRecorrente(ctx, e, &antes, regra); err != nil {
			return err
		}
	}
	return web.JSON(w, http.StatusOK, deRecorrente(e, regra))
}
