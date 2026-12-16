package lia

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

type acaoResposta struct {
	Codigo    string `json:"codigo"`
	Modulo    string `json:"modulo"`
	Descricao string `json:"descricao"`
}

func acaoDe(a Acao) acaoResposta { return acaoResposta{a.Codigo, a.Modulo, a.Descricao} }

type statusResposta struct {
	Ativo      bool           `json:"ativo"`
	Acoes      []acaoResposta `json:"acoes"`
	Licenciado bool           `json:"licenciado"`
	Saldo      *Saldo         `json:"saldo"`
}

type telaResposta struct {
	Rotulo  string `json:"rotulo"`
	Caminho string `json:"caminho"`
}

type propostaResposta struct {
	Acao              *acaoResposta `json:"acao"`
	Valores           Valores       `json:"valores"`
	Faltando          []string      `json:"faltando"`
	Mensagem          string        `json:"mensagem"`
	Tipo              string        `json:"tipo"`
	Tela              *telaResposta `json:"tela"`
	LicencaNecessaria bool          `json:"licencaNecessaria"`
	Continua          bool          `json:"continua,omitempty"`
	Resto             string        `json:"resto,omitempty"`
}

func respostaDe(p Proposta) propostaResposta {
	r := propostaResposta{Valores: p.Valores, Faltando: p.Faltando, Mensagem: p.Mensagem, Tipo: p.Tipo,
		LicencaNecessaria: p.LicencaNecessaria, Continua: p.Continua, Resto: p.Resto}
	if p.Acao != nil {
		a := acaoDe(*p.Acao)
		r.Acao = &a
	}
	if p.Tela != nil {
		r.Tela = &telaResposta{p.Tela.Rotulo, p.Tela.Caminho}
	}
	return r
}

func quem(r *http.Request) (tenant.EmpresaID, map[string]bool) {
	e, _ := tenant.DoContexto(r.Context())
	u, _ := auth.UsuarioDoContexto(r.Context())
	return e, u.Acessos
}

// status: ligado (há chave do provedor)? A empresa tem a licença? Quais ações este usuário pode pedir (vazia = o
// assistente só ajuda)? E o saldo da Lia (nulo sem a licença: aí vale a cota diária de ajuda).
func (m *Modulo) status(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	e, acessos := quem(r)
	c := m.consulta(ctx, e)
	licenciado, err := c.licenciado()
	if err != nil {
		return err
	}
	resposta := statusResposta{Acoes: []acaoResposta{}, Licenciado: licenciado}
	if licenciado {
		s, err := m.saldo(ctx, e, m.hoje(), nil)
		if err != nil {
			return err
		}
		resposta.Saldo = &s
	}
	if m.interpretador != nil && m.interpretador.Ativo() {
		resposta.Ativo = true
		lista, err := c.acoesDoStatus(acessos, licenciado)
		if err != nil {
			return err
		}
		for _, a := range lista {
			resposta.Acoes = append(resposta.Acoes, acaoDe(a))
		}
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type pedidoDeInterpretar struct {
	Texto string `json:"texto" validate:"naovazio" msg:"naovazio:escreva o pedido"`
	// Contexto é opcional: a conversa e a última ação do chat (conversa.go).
	Contexto *contextoDoPedido `json:"contexto"`
}

// interpretar: texto → resposta (ajuda ou proposta de ação). Desligado: 422 LIA.DESLIGADO; texto grande: 422
// LIA.TEXTO_INVALIDO; cota do dia: 422 LIA.COTA_ESGOTADA; saldo zerado: 422 LIA.SALDO_ESGOTADO;
// provedor fora: 503 LIA.INDISPONIVEL.
func (m *Modulo) interpretar(w http.ResponseWriter, r *http.Request) error {
	var corpo pedidoDeInterpretar
	if err := web.LerJSON(r, &corpo); err != nil {
		return err
	}
	e, acessos := quem(r)
	p, err := m.Interpretar(r.Context(), e, acessos, corpo.Texto, corpo.Contexto.contexto())
	var falha *Indisponivel
	if errors.As(err, &falha) {
		w.Header().Set("Retry-After", strconv.Itoa(segundosParaTentarDeNovo))
		web.Problema(w, indisponivelProblema(r.URL.Path))
		return nil
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDe(p))
}

// segundosParaTentarDeNovo vai no Retry-After do 503 do provedor.
const segundosParaTentarDeNovo = 30

func indisponivelProblema(caminho string) erros.Problema {
	p := erros.PorStatus(http.StatusServiceUnavailable, "Assistente indisponível",
		"O assistente não conseguiu falar com o provedor agora. Tente de novo em instantes.", caminho)
	p.Codigo = "LIA.INDISPONIVEL"
	return p
}

// Interpretar responde ao pedido (nunca grava dado de negócio): confere o texto, monta o repertório de quem pede,
// RESERVA o pedido na cota do dia (gravação condicional; devolvido se o provedor falhar), gasta 1 do saldo da Lia
// (com a licença), manda ao modelo, limpa a resposta contra o repertório e soma os tokens.
//
// Da reserva em diante o contexto não é cancelado pelo tempo limite da requisição (20 s): o Gemini pode levar
// 12 s + 1 s + 12 s (principal e reserva, como no Java, abaixo dos 30 s do front) e a cota e o saldo precisam ser
// devolvidos mesmo se a requisição passar do tempo.
func (m *Modulo) Interpretar(ctx context.Context, e tenant.EmpresaID, acessos map[string]bool, texto string,
	contexto Contexto) (Proposta, error) {
	if m.interpretador == nil || !m.interpretador.Ativo() {
		return Proposta{}, regra("DESLIGADO", "A Lia não está ligada neste ambiente.")
	}
	texto = strings.TrimSpace(texto)
	if texto == "" || tamanhoJava(texto) > m.cfg.TamanhoMaximoDoTexto {
		return Proposta{}, regra("TEXTO_INVALIDO",
			"Escreva o pedido com até "+strconv.Itoa(m.cfg.TamanhoMaximoDoTexto)+" caracteres.")
	}
	repertorio, err := m.consulta(ctx, e).repertorio(acessos)
	if err != nil {
		return Proposta{}, err
	}
	if m.categorias != nil && repertorio.usaCategorias() {
		// Sem o cadastro, a Lia ainda lança (deduz a categoria pelo assunto): não derruba o pedido.
		lista, err := m.categorias.CategoriasAtivas(ctx, e)
		if err != nil {
			slog.WarnContext(ctx, "lia: categorias da empresa não lidas", "erro", err.Error())
		}
		repertorio.Categorias = lista[:min(len(lista), maximoDeCategorias)]
	}
	repertorio.Contexto = contexto.limpar(repertorio)
	ctx = context.WithoutCancel(ctx)
	hoje := m.hoje()
	if err := m.reservarCota(ctx, e, hoje, repertorio.Licenciado); err != nil {
		return Proposta{}, err
	}
	var g *gasto
	if repertorio.Licenciado {
		gastou, ok, err := m.gastar(ctx, e, hoje)
		if err == nil && !ok {
			renova := maisMeses(primeiroDoMes(hoje), 1).Format("02/01")
			err = regra("SALDO_ESGOTADO", "Os pedidos da Lia deste mês acabaram. O saldo renova em "+renova+
				"; para continuar antes disso, compre um pacote de pedidos.")
		}
		if err != nil {
			m.devolverTudo(ctx, e, hoje, nil)
			return Proposta{}, err
		}
		g = &gastou
	}
	resposta, err := m.interpretador.Interpretar(ctx, texto, hoje, repertorio)
	if err != nil {
		m.devolverTudo(ctx, e, hoje, g)
		return Proposta{}, err
	}
	if err := m.somarTokens(ctx, e, hoje, resposta.TokensEntrada, resposta.TokensSaida); err != nil {
		return Proposta{}, err
	}
	return propostaDe(resposta, repertorio), nil
}

// devolverTudo devolve a reserva do dia e o gasto do saldo (pedido que não foi respondido). Falha aqui só vai para o
// log: o erro que importa é o do pedido.
func (m *Modulo) devolverTudo(ctx context.Context, e tenant.EmpresaID, hoje time.Time, g *gasto) {
	if err := m.devolverPedido(ctx, e, hoje); err != nil {
		slog.WarnContext(ctx, "lia: pedido não devolvido à cota", "erro", err.Error())
	}
	if err := m.devolverAoTeto(ctx, hoje); err != nil {
		slog.WarnContext(ctx, "lia: pedido não devolvido ao teto do dia", "erro", err.Error())
	}
	if g != nil {
		if err := m.devolver(ctx, e, *g); err != nil {
			slog.WarnContext(ctx, "lia: pedido não devolvido ao saldo", "erro", err.Error())
		}
	}
}

// reservarNoTeto conta o pedido no teto global do dia, depois da cota da empresa. Estourou → devolve a cota da
// empresa e recusa: os limites por empresa não seguram quem cria muitas empresas em trial.
func (m *Modulo) reservarNoTeto(ctx context.Context, e tenant.EmpresaID, hoje time.Time) error {
	ok, err := m.reservarPedidoGlobal(ctx, hoje, m.cfg.PedidosGlobaisPorDia)
	if err == nil && ok {
		return nil
	}
	if errDev := m.devolverPedido(ctx, e, hoje); errDev != nil {
		slog.WarnContext(ctx, "lia: pedido não devolvido à cota", "erro", errDev.Error())
	}
	if err != nil {
		return err
	}
	slog.WarnContext(ctx, "lia: teto diário de pedidos ao provedor atingido", "teto", m.cfg.PedidosGlobaisPorDia)
	return regra("TETO_DIARIO", "A Lia atingiu o limite de pedidos de hoje. Amanhã libera de novo.")
}

// reservarCota reserva o pedido ANTES de chamar o provedor. Com a licença, o limite é a trava técnica; sem, a cota
// da ajuda (menor). Depois, o teto global do dia (reservarNoTeto).
func (m *Modulo) reservarCota(ctx context.Context, e tenant.EmpresaID, hoje time.Time, licenciado bool) error {
	limite := m.cfg.PedidosDeAjudaPorDia
	if licenciado {
		limite = m.cfg.PedidosPorDia
	}
	ok, err := m.reservarPedido(ctx, e, hoje, limite)
	if err != nil {
		return err
	}
	if ok {
		return m.reservarNoTeto(ctx, e, hoje)
	}
	if licenciado {
		return regra("COTA_ESGOTADA", "A empresa já fez "+strconv.Itoa(limite)+
			" pedidos à Lia hoje, o máximo por dia. Amanhã libera de novo.")
	}
	return regra("COTA_ESGOTADA", "A empresa já usou os "+strconv.Itoa(limite)+
		" pedidos de ajuda de hoje do assistente. Amanhã a cota renova; com a licença da Lia o limite é maior.")
}
