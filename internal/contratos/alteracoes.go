package contratos

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Tipos de alteração no histórico.
const (
	Aditivo   = "ADITIVO"
	Reajuste  = "REAJUSTE"
	Renovacao = "RENOVACAO"
)

// Alteracao é uma entrada do histórico do contrato: o antes e o depois do valor e do fim, e quem fez (usuário
// vazio = o sistema, na renovação automática). Imutável.
type Alteracao struct {
	ID            string      `dynamodbav:"id"`
	ContratoID    string      `dynamodbav:"contratoId"`
	Tipo          string      `dynamodbav:"tipo"`
	Data          string      `dynamodbav:"data"`
	Descricao     string      `dynamodbav:"descricao"`
	ValorAnterior *Dinheiro   `dynamodbav:"valorAnterior,omitempty"`
	ValorNovo     *Dinheiro   `dynamodbav:"valorNovo,omitempty"`
	FimAnterior   string      `dynamodbav:"fimAnterior,omitempty"`
	FimNovo       string      `dynamodbav:"fimNovo,omitempty"`
	Percentual    *Percentual `dynamodbav:"percentual,omitempty"`
	UsuarioID     string      `dynamodbav:"usuarioId,omitempty"`
	UsuarioNome   string      `dynamodbav:"usuarioNome,omitempty"`
	CriadoEm      int64       `dynamodbav:"criadoEm"`
}

// skAlteracao ordena pelo registro: a Query de trás para a frente é o "criadoEm desc, id desc" do Java.
func skAlteracao(contrato string, criadoEm int64, id string) string {
	return fmt.Sprintf("ALTERACAO#%s#%013d#%s", contrato, criadoEm, id)
}

// autor é quem fez a alteração: o id do token e o nome de agora (o histórico guarda o nome da hora).
type autor struct{ id, nome string }

func (m *Modulo) autor(ctx context.Context, usuario string) (autor, error) {
	nome, _, err := m.usuarios.Nome(ctx, usuario)
	return autor{id: usuario, nome: nome}, err
}

// novaAlteracao é o Alteracao.nova do Java: o depois vem do contrato já alterado.
func (m *Modulo) novaAlteracao(antes, depois Contrato, tipo string, data Data, descricao string, p *Percentual, a autor) Alteracao {
	return Alteracao{
		ID: uuid.NewString(), ContratoID: depois.ID, Tipo: tipo, Data: data.String(),
		Descricao: strings.TrimSpace(descricao), ValorAnterior: antes.Valor, ValorNovo: depois.Valor,
		FimAnterior: antes.DataFim, FimNovo: depois.DataFim, Percentual: p, UsuarioID: a.id, UsuarioNome: a.nome,
		CriadoEm: m.agora().UnixMilli(),
	}
}

// gravarAlteracao põe a alteração (e o registro dela na trilha) na transação da mudança do contrato.
func (m *Modulo) gravarAlteracao(ctx context.Context, e tenant.EmpresaID, a Alteracao) func(*transacao) error {
	return func(t *transacao) error {
		item, err := m.item(e, skAlteracao(a.ContratoID, a.CriadoEm, a.ID), a, nil)
		if err != nil {
			return err
		}
		t.gravar(item, naoExiste, nil)
		return m.auditar(ctx, t, e, entidadeAlteracao, a.ID, auditoriaapi.Criou, auditoriaapi.Criacao(a.naTrilha()))
	}
}

// historico lê as alterações do contrato, da mais recente para a mais antiga.
func (m *Modulo) historico(ctx context.Context, e tenant.EmpresaID, contrato string) ([]Alteracao, error) {
	itens, err := m.doTipo(ctx, e, "ALTERACAO#"+contrato+"#", true)
	if err != nil {
		return nil, err
	}
	var lista []Alteracao
	return lista, attributevalue.UnmarshalListOfMaps(itens, &lista)
}

type respostaDaAlteracao struct {
	ID            string      `json:"id"`
	Tipo          string      `json:"tipo"`
	Data          Data        `json:"data"`
	Descricao     string      `json:"descricao"`
	ValorAnterior *Dinheiro   `json:"valorAnterior"`
	ValorNovo     *Dinheiro   `json:"valorNovo"`
	FimAnterior   Data        `json:"fimAnterior"`
	FimNovo       Data        `json:"fimNovo"`
	Percentual    *Percentual `json:"percentual"`
	UsuarioID     *string     `json:"usuarioId"`
	UsuarioNome   *string     `json:"usuarioNome"`
	CriadoEm      Instante    `json:"criadoEm"`
}

func deAlteracao(a Alteracao) respostaDaAlteracao {
	return respostaDaAlteracao{
		ID: a.ID, Tipo: a.Tipo, Data: dataGravada(a.Data), Descricao: a.Descricao, ValorAnterior: a.ValorAnterior,
		ValorNovo: a.ValorNovo, FimAnterior: dataGravada(a.FimAnterior), FimNovo: dataGravada(a.FimNovo),
		Percentual: a.Percentual, UsuarioID: nulo(a.UsuarioID), UsuarioNome: nulo(a.UsuarioNome),
		CriadoEm: Instante(a.CriadoEm),
	}
}

// contratoDoCaminho lê {contratoId} e o contrato da empresa (404 se não existe ou é de outra).
func (m *Modulo) contratoDoCaminho(r *http.Request) (Contrato, error) {
	id, err := idDoCaminho(r, "contratoId")
	if err != nil {
		return Contrato{}, err
	}
	return m.contratoExistente(r.Context(), empresa(r), id)
}

// alteracoes é o histórico (aditivos, reajustes, renovações), do mais recente ao mais antigo.
func (m *Modulo) alteracoes(w http.ResponseWriter, r *http.Request) error {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return err
	}
	lista, err := m.historico(r.Context(), empresa(r), c.ID)
	if err != nil {
		return err
	}
	resposta := make([]respostaDaAlteracao, 0, len(lista))
	for _, a := range lista {
		resposta = append(resposta, deAlteracao(a))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// ---------------------------------------------------------------------------------------------------------------
// Aditivo

type corpoDoAditivo struct {
	DataAssinatura Data    `json:"dataAssinatura"`
	Descricao      string  `json:"descricao" validate:"naovazio,max=1000" msg:"naovazio:descrição do aditivo é obrigatória|max:descrição deve ter no máximo 1000 caracteres"`
	NovoValor      decimal `json:"novoValor"`
	NovaDataFim    Data    `json:"novaDataFim"`
	Versao         *int64  `json:"versao"`
}

// aditivo registra o termo aditivo (prazo e/ou valor, ou só texto) e aplica no contrato.
func (m *Modulo) aditivo(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "contratoId")
	if err != nil {
		return err
	}
	var corpo corpoDoAditivo
	if err := lerCorpo(r, &corpo, false, func() []erros.CampoInvalido {
		return naoNegativo("novoValor", corpo.NovoValor, "valor não pode ser negativo")
	}); err != nil {
		return err
	}
	if err := dataAceita(corpo.NovaDataFim, corpo.DataAssinatura); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	antes, err := m.contratoExistente(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, antes.Versao); err != nil {
		return err
	}
	novoValor, err := valorOpcional(corpo.NovoValor)
	if err != nil {
		return err
	}
	depois := antes
	if err := depois.aditar(corpo.NovaDataFim, novoValor); err != nil {
		return err
	}
	if tamanho(strings.TrimSpace(corpo.Descricao)) > tamanhoMaximoDaDescricao {
		return dadosInvalidos("Descrição deve ter no máximo 1000 caracteres.")
	}
	autor, err := m.autor(ctx, usuarioDaRequisicao(r))
	if err != nil {
		return err
	}
	data := corpo.DataAssinatura
	if data.Zero() {
		data = m.hoje()
	}
	a := m.novaAlteracao(antes, depois, Aditivo, data, corpo.Descricao, nil, autor)
	medido, err := m.conferirMedido(ctx, e, antes, depois)
	if err != nil {
		return err
	}
	if err := m.salvar(ctx, e, antes, &depois, juntar(medido, m.gravarAlteracao(ctx, e, a))); err != nil {
		return err
	}
	return m.responder(w, http.StatusOK, depois)
}

// ---------------------------------------------------------------------------------------------------------------
// Reajuste

type corpoDoReajuste struct {
	Percentual decimal `json:"percentual"`
	DataBase   Data    `json:"dataBase"`
	Versao     *int64  `json:"versao"`
}

// digitos é o @Digits(integer = 4, fraction = 4) do Bean Validation (sobre o número sem os zeros do fim).
func (d decimal) digitos44() bool {
	casas := d.casas()
	return d.precisao()-casas <= 4 && max(casas, 0) <= 4
}

// percentualValido é o Reajuste.exigirPercentualValido do Java: acima de -100% e até 1000%, até 4 casas.
func percentualValido(d decimal) (Percentual, error) {
	r := new(big.Rat).SetFrac(d.digitos, potencia10(max(d.escala, 0)))
	if d.escala < 0 {
		r.SetInt(new(big.Int).Mul(d.digitos, potencia10(-d.escala)))
	}
	if r.Cmp(big.NewRat(-100, 1)) <= 0 || r.Cmp(big.NewRat(1000, 1)) > 0 {
		return 0, regra("PERCENTUAL_INVALIDO", "O percentual do reajuste deve ficar acima de -100% e até 1000%.")
	}
	if d.casas() > 4 {
		return 0, regra("PERCENTUAL_INVALIDO", "O percentual do reajuste aceita até 4 casas decimais.")
	}
	v, _ := d.escalado(4)
	return Percentual(v.Int64()), nil
}

// aplicarReajuste é o Reajuste.aplicar: valor × (1 + p/100), arredondado em centavos (meio para cima).
func aplicarReajuste(valor Dinheiro, p Percentual) (Dinheiro, error) {
	if p <= -1_000_000 || p > 10_000_000 {
		return 0, regra("PERCENTUAL_INVALIDO", "O percentual do reajuste deve ficar acima de -100% e até 1000%.")
	}
	// centavos × (10^6 + p) / 10^6, com p em décimos de milésimo de ponto percentual
	num := new(big.Int).Mul(big.NewInt(int64(valor)), big.NewInt(1_000_000+int64(p)))
	return Dinheiro(arredondarMeioParaCima(num, big.NewInt(1_000_000)).Int64()), nil
}

// arredondarMeioParaCima divide com o HALF_UP do Java (o meio vai para longe do zero).
func arredondarMeioParaCima(num, den *big.Int) *big.Int {
	neg := num.Sign()*den.Sign() < 0
	a, b := new(big.Int).Abs(num), new(big.Int).Abs(den)
	q, r := new(big.Int).QuoRem(a, b, new(big.Int))
	if new(big.Int).Mul(r, big.NewInt(2)).Cmp(b) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	return q
}

func nomeDoIndice(indice string) string {
	if indice == IGPM {
		return "IGP-M"
	}
	return indice
}

// reajustar aplica o reajuste (percentual sugerido ou informado) e registra no histórico.
func (m *Modulo) reajustar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "contratoId")
	if err != nil {
		return err
	}
	var corpo corpoDoReajuste
	if err := lerCorpo(r, &corpo, false, func() []erros.CampoInvalido {
		switch {
		case !corpo.Percentual.presente:
			return []erros.CampoInvalido{{Campo: "percentual", Mensagem: "percentual do reajuste é obrigatório"}}
		case !corpo.Percentual.digitos44():
			return []erros.CampoInvalido{{Campo: "percentual", Mensagem: "percentual com até 4 casas decimais"}}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := dataAceita(corpo.DataBase); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	antes, err := m.contratoExistente(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, antes.Versao); err != nil {
		return err
	}
	if err := antes.exigirReajustavel(); err != nil {
		return err
	}
	hoje := m.hoje()
	dataBase := corpo.DataBase
	if dataBase.Zero() {
		dataBase = antes.proximaDataBase(hoje)
	}
	if err := antes.exigirDataBaseValida(dataBase); err != nil {
		return err
	}
	if err := antes.exigirReajusteLiberado(dataBase, hoje); err != nil {
		return err
	}
	p, err := percentualValido(corpo.Percentual)
	if err != nil {
		return err
	}
	depois := antes
	if err := depois.reajustar(p, dataBase); err != nil {
		return err
	}
	descricao := "Reajuste de " + p.texto()
	if depois.IndiceDeReajuste != Nenhum {
		descricao += " (" + nomeDoIndice(depois.IndiceDeReajuste) + ")"
	}
	descricao += ", data-base " + dataBase.br()
	autor, err := m.autor(ctx, usuarioDaRequisicao(r))
	if err != nil {
		return err
	}
	a := m.novaAlteracao(antes, depois, Reajuste, dataBase, descricao, &p, autor)
	medido, err := m.conferirMedido(ctx, e, antes, depois)
	if err != nil {
		return err
	}
	if err := m.salvar(ctx, e, antes, &depois, juntar(medido, m.gravarAlteracao(ctx, e, a))); err != nil {
		return err
	}
	return m.responder(w, http.StatusOK, depois)
}

// ---------------------------------------------------------------------------------------------------------------
// Sugestão

// sugestaoDeReajuste é o SugestaoDeReajuste do Java: a próxima data-base, o acumulado do índice (quando há série)
// e o valor sugerido.
type sugestaoDeReajuste struct {
	dataBase      Data
	indice        string
	variacao      *variacaoAcumulada
	valorAtual    Dinheiro
	valorSugerido *Dinheiro
}

func (m *Modulo) sugerir(ctx context.Context, c Contrato, hoje Data) (sugestaoDeReajuste, error) {
	if err := c.exigirReajustavel(); err != nil {
		return sugestaoDeReajuste{}, err
	}
	s := sugestaoDeReajuste{dataBase: c.proximaDataBase(hoje), indice: c.IndiceDeReajuste, valorAtual: *c.Valor}
	s.variacao = dozeMesesAntes(ctx, c.IndiceDeReajuste, s.dataBase, m.indices)
	if s.variacao != nil {
		v, err := aplicarReajuste(s.valorAtual, Percentual(s.variacao.centesimos*100))
		if err != nil {
			return sugestaoDeReajuste{}, err
		}
		s.valorSugerido = &v
	}
	return s, nil
}

// percentualDaSugestao é o percentual com 2 casas (4.91), como o setScale(2) do Java.
type percentualDaSugestao int64

func (p percentualDaSugestao) MarshalJSON() ([]byte, error) { return Dinheiro(p).MarshalJSON() }

type respostaDaSugestao struct {
	DataBase      Data                  `json:"dataBase"`
	Indice        string                `json:"indice"`
	Percentual    *percentualDaSugestao `json:"percentual"`
	PeriodoInicio Data                  `json:"periodoInicio"`
	PeriodoFim    Data                  `json:"periodoFim"`
	ValorAtual    Dinheiro              `json:"valorAtual"`
	ValorSugerido *Dinheiro             `json:"valorSugerido"`
}

// sugestao é a sugestão de reajuste da próxima data-base.
func (m *Modulo) sugestao(w http.ResponseWriter, r *http.Request) error {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return err
	}
	s, err := m.sugerir(r.Context(), c, m.hoje())
	if err != nil {
		return err
	}
	resposta := respostaDaSugestao{DataBase: s.dataBase, Indice: s.indice, ValorAtual: s.valorAtual,
		ValorSugerido: s.valorSugerido}
	if v := s.variacao; v != nil {
		p := percentualDaSugestao(v.centesimos)
		resposta.Percentual, resposta.PeriodoInicio, resposta.PeriodoFim = &p, v.de, v.ate.UltimoDoMes()
	}
	return web.JSON(w, http.StatusOK, resposta)
}
