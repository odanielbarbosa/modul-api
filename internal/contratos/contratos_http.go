package contratos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// corpoMalformado é o 400 do Spring para JSON que não dá para ler (HttpMessageNotReadableException).
func corpoMalformado() error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
		"O corpo da requisição está malformado ou tem um valor inválido (ex.: uma data que não existe).")
}

// lerCorpo lê o JSON e valida como o @Valid do Java: as tags "validate" e as regras que as tags não cobrem (os
// números decimais e as datas obrigatórias), todas juntas num 400 COMUM.DADOS_INVALIDOS. Corpo vazio: com opcional,
// destino zerado; sem, o 400 do corpo malformado.
func lerCorpo(r *http.Request, destino any, opcional bool, manuais func() []erros.CampoInvalido) error {
	bruto, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, web.MaximoDoCorpo))
	if err != nil {
		var grande *http.MaxBytesError
		if errors.As(err, &grande) {
			return erros.Novo(erros.RequisicaoInvalida, "COMUM.CORPO_GRANDE_DEMAIS", "O corpo da requisição é grande demais.")
		}
		return corpoMalformado()
	}
	texto := bytes.TrimSpace(bruto)
	if len(texto) == 0 || string(texto) == "null" {
		if opcional {
			return nil
		}
		return corpoMalformado()
	}
	if err := json.Unmarshal(texto, destino); err != nil {
		return corpoMalformado()
	}
	var campos []erros.CampoInvalido
	if err := web.Validar(destino); err != nil {
		var invalidos *web.CamposInvalidos
		if !errors.As(err, &invalidos) {
			return err
		}
		campos = invalidos.Campos
	}
	if manuais != nil {
		campos = append(campos, manuais()...)
	}
	if len(campos) > 0 {
		return &web.CamposInvalidos{Campos: campos}
	}
	return nil
}

// naoNegativo é o @PositiveOrZero de um BigDecimal.
func naoNegativo(campo string, v decimal, mensagem string) []erros.CampoInvalido {
	if v.presente && v.sinal() < 0 {
		return []erros.CampoInvalido{{Campo: campo, Mensagem: mensagem}}
	}
	return nil
}

// obrigatoria é o @NotNull de um LocalDate.
func obrigatoria(campo string, d Data, mensagem string) []erros.CampoInvalido {
	if d.Zero() {
		return []erros.CampoInvalido{{Campo: campo, Mensagem: mensagem}}
	}
	return nil
}

// idJSON é um UUID no corpo; inválido → 400 (como o Jackson).
type idJSON string

func (i *idJSON) UnmarshalJSON(b []byte) error {
	if string(bytes.TrimSpace(b)) == "null" {
		*i = ""
		return nil
	}
	var texto string
	if err := json.Unmarshal(b, &texto); err != nil {
		return err
	}
	id, err := uuid.Parse(texto)
	if err != nil || len(texto) != 36 {
		return errors.New("uuid inválido")
	}
	*i = idJSON(id.String())
	return nil
}

type corpoDaParte struct {
	Nome      string  `json:"nome" validate:"naovazio,max=200" msg:"naovazio:nome da parte é obrigatório|max:nome da parte deve ter no máximo 200 caracteres"`
	Documento *string `json:"documento" validate:"omitempty,max=20" msg:"max:documento deve ter no máximo 20 caracteres"`
	Email     *string `json:"email" validate:"omitempty,max=254" msg:"max:e-mail da parte deve ter no máximo 254 caracteres"`
}

// corpoDoContrato é o CriarContratoCommand / EditarContratoCommand do Java (a versão só vale no PUT).
type corpoDoContrato struct {
	Tipo                string        `json:"tipo" validate:"naovazio" msg:"naovazio:tipo é obrigatório (CLIENTE, FORNECEDOR, PARCEIRO ou OUTRO)"`
	Titulo              string        `json:"titulo" validate:"naovazio,max=200" msg:"naovazio:objeto do contrato é obrigatório|max:objeto deve ter no máximo 200 caracteres"`
	Parte               *corpoDaParte `json:"parte" validate:"required" msg:"required:parte é obrigatória"`
	Valor               decimal       `json:"valor"`
	Periodicidade       *string       `json:"periodicidade"`
	DataInicio          Data          `json:"dataInicio"`
	DataFim             Data          `json:"dataFim"`
	RenovacaoAutomatica *bool         `json:"renovacaoAutomatica"`
	MesesDeRenovacao    *int          `json:"mesesDeRenovacao"`
	IndiceDeReajuste    *string       `json:"indiceDeReajuste"`
	DiasDeAviso         *int          `json:"diasDeAviso" validate:"omitempty,min=0,max=365" msg:"min:dias de aviso não pode ser negativo|max:dias de aviso deve ser no máximo 365"`
	EmailDeAviso        *string       `json:"emailDeAviso" validate:"omitempty,max=254" msg:"max:e-mail de aviso deve ter no máximo 254 caracteres"`
	Observacoes         *string       `json:"observacoes" validate:"omitempty,max=2000" msg:"max:observações devem ter no máximo 2000 caracteres"`
	Versao              *int64        `json:"versao"`
	CentroDeCustoID     idJSON        `json:"centroDeCustoId"`
	ComoCobra           *string       `json:"comoCobra"`
	RetencaoPercentual  decimal       `json:"retencaoPercentual"`
}

func (c *corpoDoContrato) manuais() []erros.CampoInvalido {
	return append(naoNegativo("valor", c.Valor, "valor não pode ser negativo"),
		obrigatoria("dataInicio", c.DataInicio, "data de início é obrigatória")...)
}

func (m *Modulo) responder(w http.ResponseWriter, status int, c Contrato) error {
	return web.JSON(w, status, deContrato(c, m.hoje()))
}

func (m *Modulo) buscar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	c, err := m.contratoExistente(r.Context(), empresa(r), id)
	if err != nil {
		return err
	}
	return m.responder(w, http.StatusOK, c)
}

// criar grava o contrato com o próximo número da empresa (201 com Location).
func (m *Modulo) criar(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoContrato
	if err := lerCorpo(r, &corpo, false, corpo.manuais); err != nil {
		return err
	}
	d, err := corpo.paraDados(nil)
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	centroDeCusto, err := m.centroDeCustoConferido(ctx, e, string(corpo.CentroDeCustoID))
	if err != nil {
		return err
	}
	c := Contrato{ID: uuid.NewString(), CriadoEm: m.agora().UnixMilli(), CentroDeCustoID: centroDeCusto}
	d.aplicar(&c)
	if err := m.gravarNovo(ctx, e, &c); err != nil {
		return err
	}
	w.Header().Set("Location", raiz+"/"+c.ID)
	return m.responder(w, http.StatusCreated, c)
}

type sequencia struct {
	Ultimo int64 `dynamodbav:"ultimo"`
}

// gravarNovo numera e grava o contrato, tentando de novo se outro pegou o número.
func (m *Modulo) gravarNovo(ctx context.Context, e tenant.EmpresaID, c *Contrato) error {
	for tentativa := 1; ; tentativa++ {
		var seq sequencia
		ok, err := m.obter(ctx, e, skSequencia, &seq)
		if err != nil {
			return err
		}
		t := m.novaTransacao()
		cond, valores := naoExiste, map[string]types.AttributeValue{":novo": n(seq.Ultimo + 1)}
		if ok {
			cond = "ultimo = :anterior"
			valores[":anterior"] = n(seq.Ultimo)
		}
		t.atualizar(m.chave(e, skSequencia), "SET ultimo = :novo", cond, valores)
		c.Numero = seq.Ultimo + 1
		item, err := m.itemDoContrato(e, *c)
		if err != nil {
			return err
		}
		t.gravar(item, naoExiste, nil)
		if err := m.auditar(ctx, t, e, entidadeContrato, c.ID, auditoriaapi.Criou,
			auditoriaapi.Criacao(c.naTrilha())); err != nil {
			return err
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			continue
		}
		return err
	}
}

// editar troca todos os campos editáveis (PUT). Contrato encerrado não muda.
func (m *Modulo) editar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoContrato
	if err := lerCorpo(r, &corpo, false, corpo.manuais); err != nil {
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
	d, err := corpo.paraDados(&antes)
	if err != nil {
		return err
	}
	if err := antes.exigirAberto(); err != nil {
		return err
	}
	if d.comoCobra != antes.comoCobra() {
		if err := m.exigirSemMedicoes(ctx, e, antes); err != nil {
			return err
		}
	}
	depois := antes
	d.aplicar(&depois)
	if depois.CentroDeCustoID, err = m.centroDeCustoConferido(ctx, e, string(corpo.CentroDeCustoID)); err != nil {
		return err
	}
	medido, err := m.conferirMedido(ctx, e, antes, depois)
	if err != nil {
		return err
	}
	if err := m.salvar(ctx, e, antes, &depois, medido); err != nil {
		return err
	}
	return m.responder(w, http.StatusOK, depois)
}

type corpoDoEncerramento struct {
	Data                  Data    `json:"data"`
	Motivo                *string `json:"motivo" validate:"omitempty,max=500" msg:"max:motivo deve ter no máximo 500 caracteres"`
	Versao                *int64  `json:"versao"`
	CancelarContasFuturas *bool   `json:"cancelarContasFuturas"`
}

// encerrar: para de avisar e de renovar e não aceita mais edição; com cancelarContasFuturas, cancela no financeiro
// as contas em aberto que vencem depois da data.
func (m *Modulo) encerrar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoEncerramento
	if err := lerCorpo(r, &corpo, false, func() []erros.CampoInvalido {
		return obrigatoria("data", corpo.Data, "data do encerramento é obrigatória")
	}); err != nil {
		return err
	}
	if err := dataAceita(corpo.Data); err != nil {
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
	depois := antes
	if err := depois.encerrar(corpo.Data, corpo.Motivo); err != nil {
		return err
	}
	if err := m.salvar(ctx, e, antes, &depois, nil); err != nil {
		return err
	}
	if corpo.CancelarContasFuturas != nil && *corpo.CancelarContasFuturas {
		ok, err := m.temFinanceiro(ctx, e)
		if err != nil {
			return err
		}
		if ok {
			if _, err := m.financeiro.CancelarContasDoContratoDepoisDe(ctx, e, id, corpo.Data.String()); err != nil {
				return err
			}
		}
	}
	return m.responder(w, http.StatusOK, depois)
}

type corpoDaRenovacao struct {
	NovaDataFim Data    `json:"novaDataFim"`
	NovoValor   decimal `json:"novoValor"`
	Versao      *int64  `json:"versao"`
}

// renovar à mão: nova data de fim e, se quiser, novo valor (fica no histórico).
func (m *Modulo) renovar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaRenovacao
	if err := lerCorpo(r, &corpo, false, func() []erros.CampoInvalido {
		return append(obrigatoria("novaDataFim", corpo.NovaDataFim, "nova data de fim é obrigatória"),
			naoNegativo("novoValor", corpo.NovoValor, "valor não pode ser negativo")...)
	}); err != nil {
		return err
	}
	if err := dataAceita(corpo.NovaDataFim); err != nil {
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
	if err := depois.renovar(corpo.NovaDataFim, novoValor); err != nil {
		return err
	}
	autor, err := m.autor(ctx, usuarioDaRequisicao(r))
	if err != nil {
		return err
	}
	medido, err := m.conferirMedido(ctx, e, antes, depois)
	if err != nil {
		return err
	}
	a := m.novaAlteracao(antes, depois, Renovacao, m.hoje(), "Renovação até "+depois.fim().br(), nil, autor)
	if err := m.salvar(ctx, e, antes, &depois, juntar(medido, m.gravarAlteracao(ctx, e, a))); err != nil {
		return err
	}
	return m.responder(w, http.StatusOK, depois)
}

// valorOpcional é o Dinheiro.exato de um valor que pode faltar.
func valorOpcional(v decimal) (*Dinheiro, error) {
	if !v.presente {
		return nil, nil
	}
	d, err := v.exato()
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// excluir apaga o contrato, o histórico e os anexos (para guardar o histórico, encerre). Com contas no
// financeiro → 422 CONTRATOS.CONTRATO_COM_CONTAS.
func (m *Modulo) excluir(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	if m.financeiro != nil {
		contas, err := m.financeiro.ContasDoContrato(ctx, e, id)
		if err != nil {
			return err
		}
		if contas.Quantidade > 0 {
			return regra("CONTRATO_COM_CONTAS", "O contrato tem contas no financeiro. Encerre o contrato em vez de "+
				"excluir (dá para cancelar as contas que ainda vão vencer).")
		}
	}
	anexos, err := m.anexosDoContrato(ctx, e, id)
	if err != nil {
		return err
	}
	if err := m.excluirContrato(ctx, e, id); err != nil {
		return err
	}
	for _, a := range anexos {
		if err := m.arquivos.Apagar(ctx, e, pastaDosArquivos, a.ID); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// excluirContrato apaga o histórico, os anexos e o contrato. O contrato vai por último, na última transação: até lá,
// outra tentativa acha o contrato e continua.
func (m *Modulo) excluirContrato(ctx context.Context, e tenant.EmpresaID, id string) error {
	c, err := m.contratoExistente(ctx, e, id)
	if err != nil {
		return err
	}
	var sks []string
	for _, prefixo := range []string{"ALTERACAO#" + id + "#", "ANEXO#" + id + "#", "MEDICAO#" + id + "#"} {
		itens, err := m.doTipo(ctx, e, prefixo, false)
		if err != nil {
			return err
		}
		for _, item := range itens {
			if v, ok := item[dynamo.SK].(*types.AttributeValueMemberS); ok {
				sks = append(sks, v.Value)
			}
		}
	}
	sks = append(sks, "ANEXOS#"+id, skResumoDasMedicoes(id))
	for de := 0; de < len(sks); de += 99 {
		t := m.novaTransacao()
		for _, sk := range sks[de:min(de+99, len(sks))] {
			t.excluir(m.chave(e, sk), "")
		}
		if err := m.executar(ctx, t); err != nil {
			return err
		}
	}
	t := m.novaTransacao()
	t.excluir(m.chave(e, skContrato(id)), existe)
	// Só o contrato vai para a trilha: o histórico e os anexos saem em lote, como o delete em lote do Java.
	if err := m.auditar(ctx, t, e, entidadeContrato, id, auditoriaapi.Excluiu,
		auditoriaapi.Exclusao(c.naTrilha())); err != nil {
		return err
	}
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return erroContratoNaoEncontrado(id)
	}
	return err
}

// ---------------------------------------------------------------------------------------------------------------
// Listagem

var ordenaveis = []string{"numero", "titulo", "parteNome", "dataFim", "criadoEm"}

// listar filtra (busca no objeto e na parte, tipo, situação de hoje, centro de custo e os filtros da visão geral:
// ativos, vence em até N dias, reajuste para aplicar, com medição em rascunho, como cobra), ordena e pagina. Lê a
// partição da empresa toda: os contratos de uma empresa são poucos (centenas).
func (m *Modulo) listar(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	busca, tipo, situacao := q.texto("busca"), q.texto("tipo"), q.texto("situacao")
	centroDeCusto := q.uuid("centroDeCustoId")
	ativos, reajuste, comRascunho := q.sim("ativos"), q.sim("reajusteParaAplicar"), q.sim("medicoesEmRascunho")
	venceEm := q.inteiro("venceEmDias", 1, maximoDiasDeAviso)
	comoCobra := q.texto("comoCobra")
	pag := q.paginacao(ordenaveis, "numero,desc")
	if q.err != nil {
		return q.err
	}
	var err error
	if strings.TrimSpace(comoCobra) != "" {
		if comoCobra, err = enum(comoCobra, "como cobra", formasDeCobrar); err != nil {
			return err
		}
	}
	var rascunhos map[string]int64
	if comRascunho {
		if rascunhos, err = m.rascunhosPorContrato(r.Context(), empresa(r)); err != nil {
			return err
		}
	}
	if strings.TrimSpace(tipo) != "" {
		if tipo, err = enum(tipo, "tipo", tipos); err != nil {
			return err
		}
	}
	if strings.TrimSpace(situacao) != "" {
		if situacao, err = enum(situacao, "situação", situacoes); err != nil {
			return err
		}
	}
	busca = strings.ToLower(strings.TrimSpace(busca))
	todos, err := m.todosOsContratos(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	hoje := m.hoje()
	filtrados := todos[:0]
	for _, c := range todos {
		if (busca == "" || strings.Contains(strings.ToLower(c.Titulo), busca) ||
			strings.Contains(strings.ToLower(c.ParteNome), busca)) &&
			(centroDeCusto == "" || c.CentroDeCustoID == centroDeCusto) && (tipo == "" || c.Tipo == tipo) &&
			(situacao == "" || c.situacaoEm(hoje) == situacao) && (!ativos || c.ativo(hoje)) &&
			(venceEm == 0 || c.venceEm(hoje, venceEm)) && (!reajuste || c.reajusteParaAplicar(hoje)) &&
			(!comRascunho || rascunhos[c.ID] > 0) && (comoCobra == "" || c.comoCobra() == comoCobra) {
			filtrados = append(filtrados, c)
		}
	}
	ordenar(filtrados, pag)
	pagina := paginar(filtrados, pag)
	resposta := Pagina[respostaDoContrato]{Itens: make([]respostaDoContrato, 0, len(pagina.Itens)),
		Pagina: pagina.Pagina, Tamanho: pagina.Tamanho, TotalItens: pagina.TotalItens, TotalPaginas: pagina.TotalPaginas}
	for _, c := range pagina.Itens {
		resposta.Itens = append(resposta.Itens, deContrato(c, hoje))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// ordenar é o ORDER BY do Java: o campo (texto sem diferenciar maiúsculas; data de fim nula por último no crescente
// e primeiro no decrescente, como o Postgres) e o id crescente no empate.
func ordenar(lista []Contrato, p Paginacao) {
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		var c int
		switch p.Campo {
		case "titulo":
			c = compararTexto(a.Titulo, b.Titulo)
		case "parteNome":
			c = compararTexto(a.ParteNome, b.ParteNome)
		case "criadoEm":
			c = comparar(a.CriadoEm, b.CriadoEm)
		case "dataFim":
			switch {
			case a.DataFim == b.DataFim:
			case a.DataFim == "":
				c = 1 // nulo é o maior (NULLS LAST no crescente, FIRST no decrescente)
			case b.DataFim == "":
				c = -1
			default:
				c = strings.Compare(a.DataFim, b.DataFim)
			}
		default:
			c = comparar(a.Numero, b.Numero)
		}
		if p.Decrescente {
			c = -c
		}
		if c == 0 {
			return a.ID < b.ID
		}
		return c < 0
	})
}

func comparar(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
