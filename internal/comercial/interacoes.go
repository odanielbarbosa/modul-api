package comercial

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Tipos de interação (a NOTA é um registro interno, sem contato).
var tiposDeInteracao = []string{"LIGACAO", "WHATSAPP", "INSTAGRAM", "EMAIL", "REUNIAO", "VISITA", "NOTA"}

const (
	tamanhoMaximoTexto = 2000
	tamanhoMaximoAutor = 200
	// toleranciaNoFuturo é a folga para o relógio de quem registra estar um pouco adiantado.
	toleranciaNoFuturo = 5 * time.Minute
)

// Interacao é o item SK = INTERACAO#<lead>#<id>: um contato (ou nota) na linha do tempo do lead. Não se edita; o nome
// do autor é uma foto de quando registrou.
type Interacao struct {
	ID        string `dynamodbav:"id"`
	LeadID    string `dynamodbav:"leadId"`
	Tipo      string `dynamodbav:"tipo"`
	DataHora  int64  `dynamodbav:"dataHora"`
	Texto     string `dynamodbav:"texto"`
	AutorID   string `dynamodbav:"autorId"`
	AutorNome string `dynamodbav:"autorNome"`
	CriadoEm  int64  `dynamodbav:"criadoEm"`
}

func prefixoDasInteracoes(lead string) string { return "INTERACAO#" + lead + "#" }
func skInteracao(lead, id string) string      { return prefixoDasInteracoes(lead) + id }

type respostaDaInteracao struct {
	ID        string   `json:"id"`
	LeadID    string   `json:"leadId"`
	Tipo      string   `json:"tipo"`
	DataHora  Instante `json:"dataHora"`
	Texto     string   `json:"texto"`
	AutorID   string   `json:"autorId"`
	AutorNome string   `json:"autorNome"`
	CriadoEm  Instante `json:"criadoEm"`
}

func deInteracao(i Interacao) respostaDaInteracao {
	return respostaDaInteracao{ID: i.ID, LeadID: i.LeadID, Tipo: i.Tipo, DataHora: Instante(i.DataHora), Texto: i.Texto,
		AutorID: i.AutorID, AutorNome: i.AutorNome, CriadoEm: Instante(i.CriadoEm)}
}

// tipoDeInteracao é o TiposDeInteracao.de do Java.
func tipoDeInteracao(texto string) (string, error) {
	t := strings.ToUpper(strings.TrimSpace(texto))
	for _, v := range tiposDeInteracao {
		if v == t {
			return v, nil
		}
	}
	return "", dadosInvalidos("Tipo de interação inválido: " + texto + ". Use " + strings.Join(tiposDeInteracao, ", ") + ".")
}

func (m *Modulo) interacoesDoLead(ctx context.Context, e tenant.EmpresaID, lead string) ([]Interacao, error) {
	itens, err := m.doTipo(ctx, e, prefixoDasInteracoes(lead))
	if err != nil {
		return nil, err
	}
	lista := make([]Interacao, 0, len(itens))
	for _, item := range itens {
		var i Interacao
		if err := attributevalue.UnmarshalMap(item, &i); err != nil {
			return nil, err
		}
		lista = append(lista, i)
	}
	return lista, nil
}

// datasDasConversas é o dia (no fuso do negócio) de cada interação da empresa que foi contato de verdade (sem a NOTA).
func (m *Modulo) datasDasConversas(ctx context.Context, e tenant.EmpresaID) ([]Data, error) {
	itens, err := m.doTipo(ctx, e, "INTERACAO#")
	if err != nil {
		return nil, err
	}
	var datas []Data
	for _, item := range itens {
		var i Interacao
		if err := attributevalue.UnmarshalMap(item, &i); err != nil {
			return nil, err
		}
		if i.Tipo != "NOTA" {
			datas = append(datas, hojeEm(time.UnixMilli(i.DataHora)))
		}
	}
	return datas, nil
}

// ultimaPorLead é a data/hora da interação mais recente de cada lead da empresa (para a exportação).
func (m *Modulo) ultimaPorLead(ctx context.Context, e tenant.EmpresaID) (map[string]int64, error) {
	itens, err := m.doTipo(ctx, e, "INTERACAO#")
	if err != nil {
		return nil, err
	}
	ultimas := map[string]int64{}
	for _, item := range itens {
		var i Interacao
		if err := attributevalue.UnmarshalMap(item, &i); err != nil {
			return nil, err
		}
		if atual, ok := ultimas[i.LeadID]; !ok || i.DataHora > atual {
			ultimas[i.LeadID] = i.DataHora
		}
	}
	return ultimas, nil
}

// listarInteracoes é a linha do tempo do lead, mais recente primeiro (padrão); lead de outra empresa = 404.
func (m *Modulo) listarInteracoes(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	q := lerConsulta(r)
	p := q.paginacao([]string{"dataHora"}, "dataHora,desc")
	if q.err != nil {
		return q.err
	}
	ctx, e := r.Context(), empresa(r)
	if _, err := m.leadExistente(ctx, e, id); err != nil {
		return err
	}
	lista, err := m.interacoesDoLead(ctx, e, id)
	if err != nil {
		return err
	}
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		c := comparar(a.DataHora, b.DataHora)
		if p.Decrescente {
			c = -c
		}
		if c == 0 {
			return a.ID < b.ID
		}
		return c < 0
	})
	return web.JSON(w, http.StatusOK, paginar(lista, p, deInteracao))
}

type corpoDaInteracao struct {
	Tipo           string       `json:"tipo" validate:"naovazio" msg:"naovazio:tipo é obrigatório"`
	DataHora       instanteJSON `json:"dataHora"`
	Texto          string       `json:"texto" validate:"naovazio,max=2000" msg:"naovazio:texto é obrigatório|max:texto deve ter no máximo 2000 caracteres"`
	ProximoContato Data         `json:"proximoContato"`
	Etapa          *string      `json:"etapa"`
}

// registrarInteracao registra um contato ou nota com o autor (quem está logado) e, se vierem, a etapa e o próximo
// contato novos do lead, tudo numa transação.
func (m *Modulo) registrarInteracao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDaInteracao
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	l, err := m.leadExistente(ctx, e, id)
	if err != nil {
		return err
	}
	usuario := usuarioDaRequisicao(r)
	autor, _, err := m.usuarios.Nome(ctx, usuario)
	if err != nil {
		return err
	}
	tipo, err := tipoDeInteracao(corpo.Tipo)
	if err != nil {
		return err
	}
	agora := m.agora().UnixMilli()
	i, err := novaInteracao(id, tipo, corpo.DataHora, corpo.Texto, usuario, autor, agora)
	if err != nil {
		return err
	}
	etapa := ""
	if corpo.Etapa != nil && strings.TrimSpace(*corpo.Etapa) != "" {
		if etapa, err = etapaDe(*corpo.Etapa); err != nil {
			return err
		}
	}
	t := m.novaTransacao()
	antes := l
	if l.atualizarFunil(etapa, corpo.ProximoContato) {
		if err := m.salvarLead(ctx, t, e, antes, &l); err != nil {
			return err
		}
	} else {
		cond, valores := versaoIgual(antes.Versao)
		t.conferir(m.chave(e, skLead(id)), cond, valores)
	}
	item, err := m.item(e, skInteracao(id, i.ID), i)
	if err != nil {
		return err
	}
	t.gravar(item, naoExiste, nil)
	if err := m.auditar(ctx, t, e, entidadeInteracao, i.ID, auditoriaapi.Criou,
		auditoriaapi.Criacao(i.naTrilha())); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			// O lead mudou (ou foi excluído) entre a leitura e a gravação.
			if _, errLead := m.leadExistente(ctx, e, id); errLead != nil {
				return errLead
			}
			return erros.VersaoDesatualizada
		}
		return err
	}
	w.Header().Set("Location", raizDa(r)+"/empresas/"+id+"/interacoes/"+i.ID)
	return web.JSON(w, http.StatusCreated, deInteracao(i))
}

// novaInteracao é o Interacao.registrar do Java: texto obrigatório até 2000 caracteres, data/hora vazia = agora e
// nunca no futuro (além da folga), autor sem nome = "Usuário".
func novaInteracao(lead, tipo string, dataHora instanteJSON, texto, autorID, autorNome string, agora int64) (Interacao, error) {
	limpo := strings.TrimSpace(texto)
	if limpo == "" {
		return Interacao{}, dadosInvalidos("Descreva a interação.")
	}
	if tamanho(limpo) > tamanhoMaximoTexto {
		return Interacao{}, dadosInvalidos("A interação deve ter no máximo 2000 caracteres.")
	}
	quando := agora
	if dataHora.presente {
		quando = dataHora.ms
	}
	if quando > agora+toleranciaNoFuturo.Milliseconds() {
		return Interacao{}, dadosInvalidos("A interação não pode ser no futuro; para agendar, use o próximo contato.")
	}
	autor := strings.TrimSpace(autorNome)
	if autor == "" {
		autor = "Usuário"
	}
	autor = cortar(autor, tamanhoMaximoAutor)
	return Interacao{ID: uuid.NewString(), LeadID: lead, Tipo: tipo, DataHora: quando, Texto: limpo, AutorID: autorID,
		AutorNome: autor, CriadoEm: agora}, nil
}

// excluirInteracao apaga (de verdade) uma interação do lead; de outro lead, de outra empresa ou inexistente = 404.
func (m *Modulo) excluirInteracao(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	interacao, err := idDoCaminho(r, "interacaoId")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	var i Interacao
	ok, err := m.obter(ctx, e, skInteracao(id, interacao), &i)
	if err != nil {
		return err
	}
	if !ok {
		return erroInteracaoNaoEncontrada(interacao)
	}
	t := m.novaTransacao()
	t.excluir(m.chave(e, skInteracao(id, interacao)), existe, nil)
	if err := m.auditar(ctx, t, e, entidadeInteracao, i.ID, auditoriaapi.Excluiu,
		auditoriaapi.Exclusao(i.naTrilha())); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroInteracaoNaoEncontrada(interacao)
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
