package estoque

import (
	"context"
	"net/http"
	"sort"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Requisição da obra: alguém (o mestre de obra) pede materiais para um local de destino; o escritório aprova, escolhendo
// o local de origem, e a aprovação vira uma transferência por item (numa transação só com a mudança da requisição), ou
// recusa com o motivo. Quem pediu cancela enquanto está pendente. Pedir e cancelar só exigem ESTOQUE_VISUALIZAR;
// aprovar e recusar, ESTOQUE_EDITAR.

// Situações da requisição.
const (
	RequisicaoPendente  = "PENDENTE"
	RequisicaoAtendida  = "ATENDIDA"
	RequisicaoRecusada  = "RECUSADA"
	RequisicaoCancelada = "CANCELADA"
)

var situacoesDaRequisicao = []string{RequisicaoPendente, RequisicaoAtendida, RequisicaoRecusada, RequisicaoCancelada}

// maximoDeItensNaRequisicao cabe na transação da aprovação: 5 itens por material (material, uso, saída, chegada,
// movimento) + os dois locais, os dois usos e a requisição.
const maximoDeItensNaRequisicao = 15

// Requisicao é o item SK = REQUISICAO#<id> (os itens dentro dele: poucos e lidos juntos).
type Requisicao struct {
	ID              string             `dynamodbav:"id"`
	Numero          int64              `dynamodbav:"numero"`
	Situacao        string             `dynamodbav:"situacao"`
	LocalDestinoID  string             `dynamodbav:"localDestinoId"`
	LocalOrigemID   string             `dynamodbav:"localOrigemId,omitempty"`
	Itens           []ItemDaRequisicao `dynamodbav:"itens"`
	Observacao      string             `dynamodbav:"observacao,omitempty"`
	SolicitanteID   string             `dynamodbav:"solicitanteId"`
	SolicitanteNome string             `dynamodbav:"solicitanteNome,omitempty"`
	CriadoEm        int64              `dynamodbav:"criadoEm"`
	AtendidaEm      int64              `dynamodbav:"atendidaEm,omitempty"`
	RecusadaEm      int64              `dynamodbav:"recusadaEm,omitempty"`
	MotivoRecusa    string             `dynamodbav:"motivoRecusa,omitempty"`
	CanceladaEm     int64              `dynamodbav:"canceladaEm,omitempty"`
	// RespondidaPorNome é quem aprovou ou recusou (cópia do nome).
	RespondidaPorNome string `dynamodbav:"respondidaPorNome,omitempty"`
	Versao            int64  `dynamodbav:"versao"`
}

// ItemDaRequisicao é um material pedido; MovimentoID = a transferência que o atendeu.
type ItemDaRequisicao struct {
	MaterialID  string `dynamodbav:"materialId"`
	Quantidade  int64  `dynamodbav:"quantidade"`
	MovimentoID string `dynamodbav:"movimentoId,omitempty"`
}

func skRequisicao(id string) string { return "REQUISICAO#" + id }

const (
	prefixoDasRequisicoes = "REQUISICAO#"
	skSequenciaRequisicao = "SEQ#REQUISICAO"
)

type sequencia struct {
	Ultimo int64 `dynamodbav:"ultimo"`
}

func erroRequisicaoNaoEncontrada(id string) error {
	return naoEncontrado("REQUISICAO_NAO_ENCONTRADA", "Requisição "+id+" não existe.")
}

func erroRequisicaoNaoPendente(r Requisicao) error {
	return conflito("REQUISICAO_NAO_PENDENTE", "A requisição nº "+strconv.FormatInt(r.Numero, 10)+
		" não está mais pendente (situação: "+r.Situacao+").")
}

// ---------------------------------------------------------------------------------------------------------------
// Resposta

type respostaDoItemDaRequisicao struct {
	MaterialID   string     `json:"materialId"`
	MaterialNome string     `json:"materialNome"`
	Unidade      string     `json:"unidade"`
	Quantidade   Quantidade `json:"quantidade"`
	MovimentoID  *string    `json:"movimentoId"`
}

type respostaDaRequisicao struct {
	ID                string                       `json:"id"`
	Numero            int64                        `json:"numero"`
	Situacao          string                       `json:"situacao"`
	LocalDestinoID    string                       `json:"localDestinoId"`
	LocalDestinoNome  string                       `json:"localDestinoNome"`
	LocalOrigemID     *string                      `json:"localOrigemId"`
	LocalOrigemNome   *string                      `json:"localOrigemNome"`
	Itens             []respostaDoItemDaRequisicao `json:"itens"`
	Observacao        *string                      `json:"observacao"`
	SolicitanteID     string                       `json:"solicitanteId"`
	SolicitanteNome   *string                      `json:"solicitanteNome"`
	Minha             bool                         `json:"minha"`
	CriadoEm          Instante                     `json:"criadoEm"`
	AtendidaEm        *Instante                    `json:"atendidaEm"`
	RecusadaEm        *Instante                    `json:"recusadaEm"`
	MotivoRecusa      *string                      `json:"motivoRecusa"`
	CanceladaEm       *Instante                    `json:"canceladaEm"`
	RespondidaPorNome *string                      `json:"respondidaPorNome"`
	Versao            int64                        `json:"versao"`
}

func (c cadastrosLidos) requisicao(rq Requisicao, usuario string) respostaDaRequisicao {
	r := respostaDaRequisicao{ID: rq.ID, Numero: rq.Numero, Situacao: rq.Situacao, LocalDestinoID: rq.LocalDestinoID,
		LocalOrigemID: nulo(rq.LocalOrigemID), LocalOrigemNome: c.nomeDoLocal(rq.LocalOrigemID),
		Itens: make([]respostaDoItemDaRequisicao, 0, len(rq.Itens)), Observacao: nulo(rq.Observacao),
		SolicitanteID: rq.SolicitanteID, SolicitanteNome: nulo(rq.SolicitanteNome), Minha: rq.SolicitanteID == usuario,
		CriadoEm: Instante(rq.CriadoEm), AtendidaEm: instanteOuNulo(rq.AtendidaEm),
		RecusadaEm: instanteOuNulo(rq.RecusadaEm), MotivoRecusa: nulo(rq.MotivoRecusa),
		CanceladaEm: instanteOuNulo(rq.CanceladaEm), RespondidaPorNome: nulo(rq.RespondidaPorNome), Versao: rq.Versao}
	if nome := c.nomeDoLocal(rq.LocalDestinoID); nome != nil {
		r.LocalDestinoNome = *nome
	}
	for _, it := range rq.Itens {
		mat := c.materiais[it.MaterialID]
		r.Itens = append(r.Itens, respostaDoItemDaRequisicao{MaterialID: it.MaterialID, MaterialNome: mat.Nome,
			Unidade: mat.Unidade, Quantidade: Quantidade(it.Quantidade), MovimentoID: nulo(it.MovimentoID)})
	}
	return r
}

// usuarioDaRequisicao é quem chama (as rotas passam pelo Exigir).
func usuarioDaRequisicao(r *http.Request) auth.Usuario {
	u, _ := auth.UsuarioDoContexto(r.Context())
	return u
}

func (m *Modulo) nomeDoUsuario(ctx context.Context, id string) (string, error) {
	nome, _, err := m.usuarios.Nome(ctx, id)
	return nome, err
}

func (m *Modulo) requisicaoExistente(ctx context.Context, e tenant.EmpresaID, id string) (Requisicao, error) {
	var rq Requisicao
	ok, err := m.obter(ctx, e, skRequisicao(id), &rq)
	if err == nil && !ok {
		err = erroRequisicaoNaoEncontrada(id)
	}
	return rq, err
}

func (m *Modulo) responderRequisicao(w http.ResponseWriter, r *http.Request, status int, rq Requisicao) error {
	c, err := m.lerCadastros(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	return web.JSON(w, status, c.requisicao(rq, usuarioDaRequisicao(r).ID.String()))
}

// ---------------------------------------------------------------------------------------------------------------
// Pedir

type corpoDoItemDaRequisicao struct {
	MaterialID *idJSON  `json:"materialId"`
	Quantidade *decimal `json:"quantidade"`
}

type corpoDaRequisicao struct {
	LocalDestinoID *idJSON                   `json:"localDestinoId" validate:"required" msg:"required:localDestinoId é obrigatório"`
	Itens          []corpoDoItemDaRequisicao `json:"itens"`
	Observacao     *string                   `json:"observacao" validate:"omitempty,max=500" msg:"max:observação deve ter no máximo 500 caracteres"`
}

// criarRequisicao: POST /estoque/requisicoes (201). Local e materiais ativos, de 1 a 15 itens sem material repetido.
func (m *Modulo) criarRequisicao(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDaRequisicao
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e, u := r.Context(), empresa(r), usuarioDaRequisicao(r)
	destino, err := m.localAtivo(ctx, e, string(*corpo.LocalDestinoID))
	if err != nil {
		return err
	}
	if len(corpo.Itens) == 0 {
		return dadosInvalidos("Informe ao menos um material na requisição.")
	}
	if len(corpo.Itens) > maximoDeItensNaRequisicao {
		return dadosInvalidos("Uma requisição tem no máximo " + strconv.Itoa(maximoDeItensNaRequisicao) +
			" materiais. Faça mais de uma.")
	}
	rq := Requisicao{ID: uuid.NewString(), Situacao: RequisicaoPendente, LocalDestinoID: destino.ID,
		SolicitanteID: u.ID.String(), CriadoEm: m.agora().UnixMilli()}
	vistos := map[string]bool{}
	for i, it := range corpo.Itens {
		rotulo := "Item " + strconv.Itoa(i+1)
		if it.MaterialID == nil {
			return dadosInvalidos(rotulo + ": escolha o material.")
		}
		mat, err := m.materialAtivo(ctx, e, string(*it.MaterialID))
		if err != nil {
			return err
		}
		if vistos[mat.ID] {
			return dadosInvalidos("O material \"" + mat.Nome + "\" aparece mais de uma vez: junte as quantidades numa linha só.")
		}
		vistos[mat.ID] = true
		q, err := quantidadePositiva(it.Quantidade, rotulo+": quantidade")
		if err != nil {
			return err
		}
		rq.Itens = append(rq.Itens, ItemDaRequisicao{MaterialID: mat.ID, Quantidade: int64(q)})
	}
	if rq.Observacao, err = textoOpcional(corpo.Observacao, "Observação", tamanhoMaximoObservacao); err != nil {
		return err
	}
	if rq.SolicitanteNome, err = m.nomeDoUsuario(ctx, rq.SolicitanteID); err != nil {
		return err
	}
	for tentativa := 1; ; tentativa++ {
		var seq sequencia
		achou, err := m.obter(ctx, e, skSequenciaRequisicao, &seq)
		if err != nil {
			return err
		}
		rq.Numero = seq.Ultimo + 1
		valores := map[string]types.AttributeValue{":novo": n(rq.Numero)}
		cond := naoExiste
		if achou {
			cond, valores[":anterior"] = "ultimo = :anterior", n(seq.Ultimo)
		}
		t := m.novaTransacao()
		t.atualizar(m.chave(e, skSequenciaRequisicao), "SET ultimo = :novo", cond, valores)
		item, err := m.item(e, skRequisicao(rq.ID), rq)
		if err != nil {
			return err
		}
		t.gravar(item, naoExiste, nil)
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) && tentativa < 5 {
			continue // outro pegou o número
		}
		if err != nil {
			return err
		}
		break
	}
	w.Header().Set("Location", raiz+"/requisicoes/"+rq.ID)
	return m.responderRequisicao(w, r, http.StatusCreated, rq)
}

// ---------------------------------------------------------------------------------------------------------------
// Listar e buscar

// listarRequisicoes: as mais recentes primeiro. Filtros: situacao, localDestinoId e minhas=true (só as que eu pedi).
func (m *Modulo) listarRequisicoes(w http.ResponseWriter, r *http.Request) error {
	c := lerConsulta(r)
	situacaoPedida := c.texto("situacao")
	destino := c.uuid("localDestinoId")
	minhas := c.booleano("minhas")
	p := c.paginacao([]string{"criadoEm", "numero"}, "criadoEm,desc")
	if c.err != nil {
		return c.err
	}
	situacao := ""
	if situacaoPedida != "" {
		var err error
		if situacao, err = enumDe(situacaoPedida, "situacao", situacoesDaRequisicao); err != nil {
			return err
		}
	}
	ctx, e, eu := r.Context(), empresa(r), usuarioDaRequisicao(r).ID.String()
	todas, err := doTipo[Requisicao](ctx, m, e, prefixoDasRequisicoes)
	if err != nil {
		return err
	}
	cad, err := m.lerCadastros(ctx, e)
	if err != nil {
		return err
	}
	lista := todas[:0]
	for _, rq := range todas {
		switch {
		case situacao != "" && rq.Situacao != situacao,
			destino != "" && rq.LocalDestinoID != destino,
			minhas != nil && *minhas && rq.SolicitanteID != eu:
			continue
		}
		lista = append(lista, rq)
	}
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		cmp := comparar(a.CriadoEm, b.CriadoEm)
		if p.Campo == "numero" || cmp == 0 {
			cmp = comparar(a.Numero, b.Numero)
		}
		if cmp != 0 {
			if p.Decrescente {
				return cmp > 0
			}
			return cmp < 0
		}
		return a.ID < b.ID
	})
	return web.JSON(w, http.StatusOK, paginar(lista, p, func(rq Requisicao) respostaDaRequisicao {
		return cad.requisicao(rq, eu)
	}))
}

func (m *Modulo) buscarRequisicao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	rq, err := m.requisicaoExistente(r.Context(), empresa(r), id)
	if err != nil {
		return err
	}
	return m.responderRequisicao(w, r, http.StatusOK, rq)
}

// ---------------------------------------------------------------------------------------------------------------
// Responder

type corpoDaAprovacao struct {
	LocalOrigemID *idJSON `json:"localOrigemId" validate:"required" msg:"required:localOrigemId é obrigatório"`
	Data          Data    `json:"data"`
	Versao        *int64  `json:"versao"`
}

// aprovarRequisicao: transfere cada item do local de origem para o destino da requisição (sem saldo suficiente →
// 422 ESTOQUE.SALDO_INSUFICIENTE, nada muda) e marca a requisição ATENDIDA, numa transação só.
func (m *Modulo) aprovarRequisicao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaAprovacao
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e, u := r.Context(), empresa(r), usuarioDaRequisicao(r)
	nome, err := m.nomeDoUsuario(ctx, u.ID.String())
	if err != nil {
		return err
	}
	var atendida Requisicao
	_, err = comTentativas(func() (respostaDoMovimento, error) {
		rq, err := m.requisicaoExistente(ctx, e, id)
		if err != nil {
			return respostaDoMovimento{}, err
		}
		if err := exigirVersao(corpo.Versao, rq.Versao); err != nil {
			return respostaDoMovimento{}, err
		}
		if rq.Situacao != RequisicaoPendente {
			return respostaDoMovimento{}, erroRequisicaoNaoPendente(rq)
		}
		origem, err := m.localAtivo(ctx, e, string(*corpo.LocalOrigemID))
		if err != nil {
			return respostaDoMovimento{}, err
		}
		destino, err := m.localAtivo(ctx, e, rq.LocalDestinoID)
		if err != nil {
			return respostaDoMovimento{}, err
		}
		if origem.ID == destino.ID {
			return respostaDoMovimento{}, regra("LOCAIS_IGUAIS", "Escolha um local de origem diferente do destino da requisição.")
		}
		base := Movimento{}
		if err := m.comum(&base, corpo.Data, nil); err != nil {
			return respostaDoMovimento{}, err
		}
		base.Observacao = "Requisição nº " + strconv.FormatInt(rq.Numero, 10)
		materiais := map[string]Material{}
		for _, it := range rq.Itens {
			mat, err := m.materialAtivo(ctx, e, it.MaterialID)
			if err != nil {
				return respostaDoMovimento{}, err
			}
			materiais[mat.ID] = mat
		}
		ativo := map[string]types.AttributeValue{":ativo": verdadeiro()}
		t := m.novaTransacao()
		posLocais := map[int]string{}
		for _, l := range []string{origem.ID, destino.ID} {
			posLocais[t.proximo()] = l
			t.conferir(m.chave(e, skLocal(l)), existe+" AND ativo = :ativo", ativo)
			t.gravar(m.chave(e, skUsoLocal(l)), "", nil)
		}
		posMateriais, posSaldos := map[int]string{}, map[int]ItemDaRequisicao{}
		novo := rq
		novo.Itens = make([]ItemDaRequisicao, len(rq.Itens))
		for i, it := range rq.Itens {
			mv := base
			mv.ID, mv.Tipo, mv.MaterialID, mv.Quantidade = uuid.NewString(), TipoTransferencia, it.MaterialID, it.Quantidade
			mv.LocalOrigemID, mv.LocalDestinoID, mv.RequisicaoID = origem.ID, destino.ID, rq.ID
			posMateriais[t.proximo()] = it.MaterialID
			t.conferir(m.chave(e, skMaterial(it.MaterialID)), existe+" AND ativo = :ativo", ativo)
			t.gravar(m.chave(e, skUsoMaterial(it.MaterialID)), "", nil)
			posSaldos[t.proximo()] = it
			t.atualizar(m.chave(e, skSaldo(it.MaterialID, origem.ID)), "SET quantidade = quantidade - :q", "quantidade >= :q",
				map[string]types.AttributeValue{":q": n(it.Quantidade)})
			t.atualizar(m.chave(e, skSaldo(it.MaterialID, destino.ID)), "ADD quantidade :q SET materialId = :m, localId = :l", "",
				map[string]types.AttributeValue{":q": n(it.Quantidade), ":m": s(it.MaterialID), ":l": s(destino.ID)})
			item, err := m.item(e, skMovimento(mv.ID), mv)
			if err != nil {
				return respostaDoMovimento{}, err
			}
			t.gravar(item, naoExiste, nil)
			novo.Itens[i] = ItemDaRequisicao{MaterialID: it.MaterialID, Quantidade: it.Quantidade, MovimentoID: mv.ID}
		}
		novo.Situacao, novo.LocalOrigemID, novo.AtendidaEm = RequisicaoAtendida, origem.ID, m.agora().UnixMilli()
		novo.RespondidaPorNome, novo.Versao = nome, rq.Versao+1
		posRequisicao := t.proximo()
		if err := m.porRequisicao(t, e, novo, rq.Versao); err != nil {
			return respostaDoMovimento{}, err
		}
		if err := m.executar(ctx, t); err != nil {
			rec := recusados(err)
			if rec[posRequisicao] {
				return respostaDoMovimento{}, errSaldoMudou{} // lê de novo: outra resposta chegou antes?
			}
			for pos, l := range posLocais {
				if rec[pos] {
					_, err := m.localAtivo(ctx, e, l)
					return respostaDoMovimento{}, ouOriginal(err)
				}
			}
			for pos, mat := range posMateriais {
				if rec[pos] {
					_, err := m.materialAtivo(ctx, e, mat)
					return respostaDoMovimento{}, ouOriginal(err)
				}
			}
			for pos, it := range posSaldos {
				if rec[pos] {
					saldo, _, err := m.saldoNoLocal(ctx, e, it.MaterialID, origem.ID)
					if err != nil {
						return respostaDoMovimento{}, err
					}
					return respostaDoMovimento{}, erroSaldoInsuficiente(materiais[it.MaterialID].Nome, origem.Nome, saldo,
						Quantidade(it.Quantidade))
				}
			}
			return respostaDoMovimento{}, err
		}
		atendida = novo
		return respostaDoMovimento{}, nil
	})
	if err != nil {
		return err
	}
	return m.responderRequisicao(w, r, http.StatusOK, atendida)
}

// porRequisicao põe na transação a gravação da requisição, se ela ainda está pendente e na versão lida.
func (m *Modulo) porRequisicao(t *transacao, e tenant.EmpresaID, rq Requisicao, versaoLida int64) error {
	item, err := m.item(e, skRequisicao(rq.ID), rq)
	if err != nil {
		return err
	}
	cond, valores := versaoIgual(versaoLida)
	valores[":pendente"] = s(RequisicaoPendente)
	t.gravar(item, cond+" AND situacao = :pendente", valores)
	return nil
}

// fecharRequisicao muda uma requisição pendente (recusar, cancelar), relendo se outra mudança chegou no meio.
func (m *Modulo) fecharRequisicao(ctx context.Context, e tenant.EmpresaID, id string, versao *int64,
	mudar func(rq *Requisicao) error) (Requisicao, error) {
	for tentativa := 1; ; tentativa++ {
		rq, err := m.requisicaoExistente(ctx, e, id)
		if err != nil {
			return Requisicao{}, err
		}
		if err := exigirVersao(versao, rq.Versao); err != nil {
			return Requisicao{}, err
		}
		if rq.Situacao != RequisicaoPendente {
			return Requisicao{}, erroRequisicaoNaoPendente(rq)
		}
		novo := rq
		if err := mudar(&novo); err != nil {
			return Requisicao{}, err
		}
		novo.Versao = rq.Versao + 1
		t := m.novaTransacao()
		if err := m.porRequisicao(t, e, novo, rq.Versao); err != nil {
			return Requisicao{}, err
		}
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) {
			if tentativa < 5 {
				continue
			}
			return Requisicao{}, erros.VersaoDesatualizada
		}
		return novo, err
	}
}

type corpoDaRecusa struct {
	Motivo *string `json:"motivo"`
	Versao *int64  `json:"versao"`
}

// recusarRequisicao: a requisição pendente vira RECUSADA, com o motivo (obrigatório).
func (m *Modulo) recusarRequisicao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaRecusa
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	motivo := ""
	if corpo.Motivo != nil {
		motivo = *corpo.Motivo
	}
	if motivo, err = textoObrigatorio(motivo, "Motivo", tamanhoMaximoObservacao); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	nome, err := m.nomeDoUsuario(ctx, usuarioDaRequisicao(r).ID.String())
	if err != nil {
		return err
	}
	rq, err := m.fecharRequisicao(ctx, e, id, corpo.Versao, func(rq *Requisicao) error {
		rq.Situacao, rq.MotivoRecusa, rq.RecusadaEm = RequisicaoRecusada, motivo, m.agora().UnixMilli()
		rq.RespondidaPorNome = nome
		return nil
	})
	if err != nil {
		return err
	}
	return m.responderRequisicao(w, r, http.StatusOK, rq)
}

type corpoDoCancelamento struct {
	Versao *int64 `json:"versao"`
}

// cancelarRequisicao: quem pediu (ou quem tem ESTOQUE_EDITAR) cancela a requisição enquanto está pendente.
func (m *Modulo) cancelarRequisicao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoCancelamento
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	u := usuarioDaRequisicao(r)
	rq, err := m.fecharRequisicao(r.Context(), empresa(r), id, corpo.Versao, func(rq *Requisicao) error {
		if rq.SolicitanteID != u.ID.String() && !u.Tem(AcessoEditar) {
			return erros.Novo(erros.AcessoNegado, prefixoDosCodigos+"REQUISICAO_DE_OUTRO",
				"Só quem pediu a requisição pode cancelá-la.")
		}
		rq.Situacao, rq.CanceladaEm = RequisicaoCancelada, m.agora().UnixMilli()
		return nil
	})
	if err != nil {
		return err
	}
	return m.responderRequisicao(w, r, http.StatusOK, rq)
}
