package operacao

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/email"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// As filas do internal/comum/fila vistas pelo Console: no Java eram duas (outbox de e-mails e eventos duráveis); aqui
// é uma fila só, e o e-mail é o tipo email.Tipo. O resto (eventos entre módulos, rotinas) é a fila de eventos, uma
// entrega por mensagem (o ouvinte é o tipo).

// registrosDaFila lê as mensagens de todos os estados.
func (m *Modulo) registrosDaFila(ctx context.Context) ([]fila.Registro, error) {
	var todos []fila.Registro
	for _, estado := range []string{fila.Pendente, fila.Processando, fila.Concluida, fila.Falhou} {
		lista, err := m.fila.Listar(ctx, estado)
		if err != nil {
			return nil, err
		}
		todos = append(todos, lista...)
	}
	return todos, nil
}

func ehEmail(r fila.Registro) bool { return r.Tipo == email.Tipo }

// situacaoNaFila: Processando conta como pendente (vai sair ou voltar); Concluida é ENVIADO ou PROCESSADO.
func situacaoNaFila(r fila.Registro, concluida string) string {
	switch r.Estado {
	case fila.Concluida:
		return concluida
	case fila.Falhou:
		return "FALHOU"
	}
	return "PENDENTE"
}

type resumoDaFila struct {
	Pendentes            int64     `json:"pendentes"`
	Falhas               int64     `json:"falhas"`
	ConcluidosUltimas24h int64     `json:"-"`
	FalhasUltimas24h     int64     `json:"falhasUltimas24h"`
	PendenteMaisAntigoEm *Instante `json:"pendenteMaisAntigoEm"`
	UltimaFalhaEm        *Instante `json:"ultimaFalhaEm"`
}

func resumir(registros []fila.Registro, agora time.Time) resumoDaFila {
	var r resumoDaFila
	var maisAntigo, ultimaFalha time.Time
	desde := agora.Add(-24 * time.Hour)
	for _, reg := range registros {
		switch reg.Estado {
		case fila.Concluida:
			if !reg.FinalizadoEm.Before(desde) {
				r.ConcluidosUltimas24h++
			}
		case fila.Falhou:
			r.Falhas++
			if !reg.FinalizadoEm.Before(desde) {
				r.FalhasUltimas24h++
			}
			if reg.FinalizadoEm.After(ultimaFalha) {
				ultimaFalha = reg.FinalizadoEm
			}
		default:
			r.Pendentes++
			criado := reg.CriadoEm
			if criado.IsZero() {
				criado = reg.ProximaEm
			}
			if maisAntigo.IsZero() || criado.Before(maisAntigo) {
				maisAntigo = criado
			}
		}
	}
	r.PendenteMaisAntigoEm, r.UltimaFalhaEm = instante(maisAntigo), instante(ultimaFalha)
	return r
}

type resumoDosEmails struct {
	Pendentes            int64     `json:"pendentes"`
	Falhas               int64     `json:"falhas"`
	EnviadosUltimas24h   int64     `json:"enviadosUltimas24h"`
	FalhasUltimas24h     int64     `json:"falhasUltimas24h"`
	PendenteMaisAntigoEm *Instante `json:"pendenteMaisAntigoEm"`
	UltimaFalhaEm        *Instante `json:"ultimaFalhaEm"`
}

type resumoDosEventos struct {
	Pendentes             int64     `json:"pendentes"`
	Falhas                int64     `json:"falhas"`
	ProcessadosUltimas24h int64     `json:"processadosUltimas24h"`
	FalhasUltimas24h      int64     `json:"falhasUltimas24h"`
	PendenteMaisAntigoEm  *Instante `json:"pendenteMaisAntigoEm"`
	UltimaFalhaEm         *Instante `json:"ultimaFalhaEm"`
}

// resumoDasFilas é o FilaDeEmails.resumo e o FilaDeEventos.resumo do Java.
func (m *Modulo) resumoDasFilas(ctx context.Context, agora time.Time) (resumoDosEmails, resumoDosEventos, error) {
	todos, err := m.registrosDaFila(ctx)
	if err != nil {
		return resumoDosEmails{}, resumoDosEventos{}, err
	}
	var emails, eventos []fila.Registro
	for _, r := range todos {
		if ehEmail(r) {
			emails = append(emails, r)
		} else {
			eventos = append(eventos, r)
		}
	}
	e, v := resumir(emails, agora), resumir(eventos, agora)
	return resumoDosEmails{Pendentes: e.Pendentes, Falhas: e.Falhas, EnviadosUltimas24h: e.ConcluidosUltimas24h,
			FalhasUltimas24h: e.FalhasUltimas24h, PendenteMaisAntigoEm: e.PendenteMaisAntigoEm,
			UltimaFalhaEm: e.UltimaFalhaEm},
		resumoDosEventos{Pendentes: v.Pendentes, Falhas: v.Falhas, ProcessadosUltimas24h: v.ConcluidosUltimas24h,
			FalhasUltimas24h: v.FalhasUltimas24h, PendenteMaisAntigoEm: v.PendenteMaisAntigoEm,
			UltimaFalhaEm: v.UltimaFalhaEm}, nil
}

func lerSituacao(texto string, aceitas []string, mensagem string) (string, error) {
	if vazio(texto) {
		return "", nil
	}
	v := strings.ToUpper(strings.TrimSpace(texto))
	for _, a := range aceitas {
		if a == v {
			return v, nil
		}
	}
	return "", dadosInvalidos(mensagem)
}

func compararNaFila(a, b fila.Registro, campo string) int {
	switch campo {
	case "proximaTentativaEm":
		return compararNulo(ms(proximaTentativa(a)), ms(proximaTentativa(b)))
	case "finalizadoEm":
		return compararNulo(ms(a.FinalizadoEm), ms(b.FinalizadoEm))
	}
	return compararInt(ms(a.CriadoEm), ms(b.CriadoEm))
}

func proximaTentativa(r fila.Registro) time.Time {
	if r.Estado == fila.Pendente || r.Estado == fila.Processando {
		return r.ProximaEm
	}
	return time.Time{}
}

func desempateNaFila(a, b fila.Registro) int { return strings.Compare(a.ID, b.ID) }

func ultimoErro(r fila.Registro) *string {
	if r.UltimoErro == "" {
		return nil
	}
	v := cortar(mascarar(email.Mascarar(r.UltimoErro)), 1000)
	return &v
}

func instanteNulo(t time.Time) *Instante {
	if t.IsZero() {
		return nil
	}
	return instante(t)
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/emails e POST /operacao/emails/{id}/reenviar

type respostaDeEmailNaFila struct {
	ID                 string    `json:"id"`
	ParaMascarado      string    `json:"paraMascarado"`
	Assunto            string    `json:"assunto"`
	Situacao           string    `json:"situacao"`
	Tentativas         int       `json:"tentativas"`
	CriadoEm           *Instante `json:"criadoEm"`
	ProximaTentativaEm *Instante `json:"proximaTentativaEm"`
	FinalizadoEm       *Instante `json:"finalizadoEm"`
	UltimoErro         *string   `json:"ultimoErro"`
}

func respostaDoEmail(r fila.Registro) respostaDeEmailNaFila {
	var msg email.Mensagem
	_ = json.Unmarshal(r.Dados, &msg)
	return respostaDeEmailNaFila{ID: r.ID, ParaMascarado: mascararEmail(msg.Para), Assunto: msg.Assunto,
		Situacao: situacaoNaFila(r, "ENVIADO"), Tentativas: r.Tentativas, CriadoEm: instanteNulo(r.CriadoEm),
		ProximaTentativaEm: instanteNulo(proximaTentativa(r)), FinalizadoEm: instanteNulo(r.FinalizadoEm),
		UltimoErro: ultimoErro(r)}
}

func (m *Modulo) listarDaFila(r *http.Request, doTipo func(fila.Registro) bool, concluida, mensagem string) (
	[]fila.Registro, paginacao, error) {
	situacao, err := lerSituacao(r.URL.Query().Get("situacao"), []string{"PENDENTE", concluida, "FALHOU"}, mensagem)
	if err != nil {
		return nil, paginacao{}, err
	}
	p, err := lerPaginacao(r.URL.Query(), "criadoEm,desc", "criadoEm", "proximaTentativaEm", "finalizadoEm")
	if err != nil {
		return nil, p, err
	}
	todos, err := m.registrosDaFila(r.Context())
	if err != nil {
		return nil, p, err
	}
	var lista []fila.Registro
	for _, reg := range todos {
		if doTipo(reg) && (situacao == "" || situacaoNaFila(reg, concluida) == situacao) {
			lista = append(lista, reg)
		}
	}
	return lista, p, nil
}

func (m *Modulo) listarEmails(w http.ResponseWriter, r *http.Request) error {
	lista, p, err := m.listarDaFila(r, ehEmail, "ENVIADO", "situacao deve ser PENDENTE, ENVIADO ou FALHOU")
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, paginar(lista, p, compararNaFila, desempateNaFila, respostaDoEmail))
}

// reenviarDaFila põe de volta uma falha definitiva do tipo certo; falso se não há.
func (m *Modulo) reenviarDaFila(ctx context.Context, id string, doTipo func(fila.Registro) bool) (bool, error) {
	falhas, err := m.fila.Listar(ctx, fila.Falhou)
	if err != nil {
		return false, err
	}
	for _, f := range falhas {
		if f.ID == id && doTipo(f) {
			return m.fila.Reenviar(ctx, id)
		}
	}
	return false, nil
}

func (m *Modulo) reenviarEmail(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ok, err := m.reenviarDaFila(r.Context(), id, ehEmail)
	if err != nil {
		return err
	}
	if !ok {
		return naoEncontrado("EMAIL_NAO_ENCONTRADO", "E-mail com falha não encontrado na fila: "+id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// GET /operacao/eventos e POST /operacao/eventos/{id}/reprocessar

type respostaDeEntrega struct {
	ID                 string    `json:"id"`
	EventoID           string    `json:"eventoId"`
	Tipo               string    `json:"tipo"`
	EmpresaID          *string   `json:"empresaId"`
	Ouvinte            string    `json:"ouvinte"`
	Situacao           string    `json:"situacao"`
	Tentativas         int       `json:"tentativas"`
	CriadoEm           *Instante `json:"criadoEm"`
	ProximaTentativaEm *Instante `json:"proximaTentativaEm"`
	FinalizadoEm       *Instante `json:"finalizadoEm"`
	UltimoErro         *string   `json:"ultimoErro"`
}

// empresaDosDados procura empresaId (ou empresa) no JSON da mensagem.
func empresaDosDados(dados json.RawMessage) *string {
	var campos map[string]any
	if json.Unmarshal(dados, &campos) != nil {
		return nil
	}
	for _, nome := range []string{"empresaId", "EmpresaID", "empresa"} {
		if v, ok := campos[nome].(string); ok && v != "" {
			return &v
		}
	}
	return nil
}

func respostaDaEntrega(r fila.Registro) respostaDeEntrega {
	return respostaDeEntrega{ID: r.ID, EventoID: r.ID, Tipo: r.Tipo, EmpresaID: empresaDosDados(r.Dados),
		Ouvinte: r.Tipo, Situacao: situacaoNaFila(r, "PROCESSADO"), Tentativas: r.Tentativas,
		CriadoEm: instanteNulo(r.CriadoEm), ProximaTentativaEm: instanteNulo(proximaTentativa(r)),
		FinalizadoEm: instanteNulo(r.FinalizadoEm), UltimoErro: ultimoErro(r)}
}

func ehEvento(r fila.Registro) bool { return !ehEmail(r) }

func (m *Modulo) listarEventos(w http.ResponseWriter, r *http.Request) error {
	lista, p, err := m.listarDaFila(r, ehEvento, "PROCESSADO", "situacao deve ser PENDENTE, PROCESSADO ou FALHOU")
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, paginar(lista, p, compararNaFila, desempateNaFila, respostaDaEntrega))
}

func (m *Modulo) reprocessarEvento(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ok, err := m.reenviarDaFila(r.Context(), id, ehEvento)
	if err != nil {
		return err
	}
	if !ok {
		return naoEncontrado("ENTREGA_NAO_ENCONTRADA", "Entrega de evento com falha não encontrada na fila: "+id)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
