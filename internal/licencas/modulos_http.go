package licencas

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Respostas, com os campos do Java (nulos inclusive).

type moduloDaPlataforma struct {
	Codigo               string     `json:"codigo"`
	Nome                 string     `json:"nome"`
	Descricao            string     `json:"descricao"`
	Tipo                 string     `json:"tipo"`
	Licenciavel          bool       `json:"licenciavel"`
	Ligado               bool       `json:"ligado"`
	DesligadoPorAmbiente bool       `json:"desligadoPorAmbiente"`
	PodeDesligar         bool       `json:"podeDesligar"`
	DesligadoEm          *time.Time `json:"desligadoEm"`
}

type moduloDisponivel struct {
	Codigo          string  `json:"codigo"`
	Nome            string  `json:"nome"`
	Descricao       string  `json:"descricao"`
	Licenciavel     bool    `json:"licenciavel"`
	Disponivel      bool    `json:"disponivel"`
	Status          *string `json:"status"`
	Validade        *string `json:"validade"`
	IncluidoNoPlano bool    `json:"incluidoNoPlano"`
}

type moduloDoCatalogo struct {
	Codigo      string `json:"codigo"`
	Nome        string `json:"nome"`
	Descricao   string `json:"descricao"`
	Licenciavel bool   `json:"licenciavel"`
}

func instante(millis int64) *time.Time {
	t := time.UnixMilli(millis).UTC()
	return &t
}

func opcional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// situacao do módulo para o operador: ligado, desligado pelo ambiente ou por ele.
func (m *Modulo) situacao(mod catalogo.Modulo, desligados map[string]desligado) moduloDaPlataforma {
	porAmbiente := m.ambiente[mod.Codigo]
	desligavel := mod.DesligavelPeloOperador()
	d, peloOperador := desligados[mod.Codigo]
	peloOperador = peloOperador && desligavel
	r := moduloDaPlataforma{
		Codigo: mod.Codigo, Nome: mod.Nome, Descricao: mod.Descricao, Tipo: mod.Tipo.String(),
		Licenciavel: mod.Licenciavel, Ligado: !porAmbiente && !peloOperador, DesligadoPorAmbiente: porAmbiente,
		PodeDesligar: desligavel && !porAmbiente,
	}
	if peloOperador {
		r.DesligadoEm = instante(d.DesligadoEm)
	}
	return r
}

// listarModulosDaPlataforma: todos os módulos do build (ligados e desligados), na ordem do catálogo.
func (m *Modulo) listarModulosDaPlataforma(w http.ResponseWriter, r *http.Request) error {
	desligados, err := m.s.listarDesligados(r.Context())
	if err != nil {
		return err
	}
	lista := []moduloDaPlataforma{}
	for _, mod := range catalogo.Modulos() {
		lista = append(lista, m.situacao(mod, desligados))
	}
	return web.JSON(w, http.StatusOK, lista)
}

type pedidoDeLigar struct {
	Ligado *bool `json:"ligado" validate:"required" msg:"required:ligado é obrigatório"`
}

var (
	errModuloNaoEncontrado = func(codigo string) error {
		return erros.Novo(erros.NaoEncontrado, "CONTRATO_LICENCA.MODULO_NAO_ENCONTRADO", "Módulo não encontrado: "+codigo)
	}
	errModuloNaoDesligavel = func(codigo string) error {
		return erros.Novo(erros.RegraDeNegocio, "CONTRATO_LICENCA.MODULO_NAO_DESLIGAVEL",
			"O módulo "+codigo+" não pode ser desligado: só módulos de negócio com rota própria.")
	}
	errDesligadoPorAmbiente = func(codigo string) error {
		return erros.Novo(erros.Conflito, "CONTRATO_LICENCA.MODULO_DESLIGADO_POR_AMBIENTE", "O módulo "+codigo+
			" está desligado na configuração do servidor (MODUL_MODULOS_DESLIGADOS) e não muda pela tela.")
	}
)

// ligarModulo liga ou desliga um módulo de negócio para todas as empresas, na hora. Idempotente: ligar o ligado ou
// desligar o desligado não muda nada (nem quem/quando desligou).
func (m *Modulo) ligarModulo(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeLigar
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	codigo := r.PathValue("codigo")
	mod, ok := catalogo.Buscar(codigo)
	if !ok {
		return errModuloNaoEncontrado(codigo)
	}
	if !mod.DesligavelPeloOperador() {
		return errModuloNaoDesligavel(mod.Codigo)
	}
	if m.ambiente[mod.Codigo] {
		return errDesligadoPorAmbiente(mod.Codigo)
	}
	desligados, err := m.s.listarDesligados(ctx)
	if err != nil {
		return err
	}
	_, estaDesligado := desligados[mod.Codigo]
	operador, _ := auth.UsuarioDoContexto(ctx)
	switch {
	case *pedido.Ligado && estaDesligado:
		if err := m.s.ligar(ctx, mod.Codigo); err != nil {
			return err
		}
		slog.InfoContext(ctx, "módulo ligado para todas as empresas", "modulo", mod.Codigo, "operador", operador.ID.String())
	case !*pedido.Ligado && !estaDesligado:
		d := desligado{Codigo: mod.Codigo, DesligadoEm: m.relogio.Agora().UnixMilli(), DesligadoPor: operador.ID.String()}
		if err := m.s.desligar(ctx, d); err != nil {
			return err
		}
		slog.InfoContext(ctx, "módulo desligado para todas as empresas", "modulo", mod.Codigo, "operador", operador.ID.String())
	default:
		return web.JSON(w, http.StatusOK, m.situacao(mod, desligados))
	}
	m.desligado.limpar()
	if desligados, err = m.s.listarDesligados(ctx); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, m.situacao(mod, desligados))
}

// meusModulos: os módulos de negócio ligados com a situação para a empresa do token (menu e "Minhas licenças").
func (m *Modulo) meusModulos(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	empresa, _ := tenant.DoContexto(ctx)
	negocio, err := m.negocioLigados(ctx)
	if err != nil {
		return err
	}
	c, _, err := m.s.lerContratacao(ctx, empresa, false)
	if err != nil {
		return err
	}
	plano, temPlano, err := m.planoDa(ctx, c)
	if err != nil {
		return err
	}
	hoje := m.hoje()
	lista := []moduloDisponivel{}
	for _, mod := range negocio {
		licenca, temLicenca := c.Licencas[mod.Codigo]
		noPlano := temPlano && plano.incluiModulo(mod.Codigo)
		item := moduloDisponivel{
			Codigo: mod.Codigo, Nome: mod.Nome, Descricao: mod.Descricao, Licenciavel: mod.Licenciavel,
			Disponivel:      !mod.Licenciavel || noPlano || (temLicenca && licenca.Vigente(hoje)),
			IncluidoNoPlano: noPlano,
		}
		if temLicenca {
			item.Status, item.Validade = &licenca.Status, opcional(licenca.Validade)
		}
		lista = append(lista, item)
	}
	return web.JSON(w, http.StatusOK, lista)
}

// catalogoDeModulos: os módulos de negócio ligados (gestão de licenças e vitrine).
func (m *Modulo) catalogoDeModulos(w http.ResponseWriter, r *http.Request) error {
	negocio, err := m.negocioLigados(r.Context())
	if err != nil {
		return err
	}
	lista := []moduloDoCatalogo{}
	for _, mod := range negocio {
		lista = append(lista, moduloDoCatalogo{mod.Codigo, mod.Nome, mod.Descricao, mod.Licenciavel})
	}
	return web.JSON(w, http.StatusOK, lista)
}
