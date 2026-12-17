package atividade

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// fuso do sistema (o do RelogioConfig do Java): os dias dos filtros e dos períodos.
var fuso = func() *time.Location {
	l, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		return time.FixedZone("America/Sao_Paulo", -3*60*60)
	}
	return l
}()

const (
	diasPadrao       = 30
	diasMaximo       = 90
	linhasDeLoginErr = 200
	foraDeModulo     = "Instabilidade no sistema"
	tamanhoPadrao    = 20
	tamanhoMaximo    = 100
	paginaMaxima     = 10_000
)

// ---------------------------------------------------------------------------------------------------------------
// Erros (os do Java)

func dadosInvalidos(mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "ATIVIDADE.DADOS_INVALIDOS", mensagem)
}

var (
	errEmpresaObrigatoria = erros.Novo(erros.RequisicaoInvalida, "ATIVIDADE.EMPRESA_OBRIGATORIA",
		"Informe a empresa (parâmetro empresaId): o operador da plataforma não tem empresa própria.")
	errOutraEmpresa = erros.Novo(erros.AcessoNegado, "ATIVIDADE.OUTRA_EMPRESA",
		"Você só vê a atividade da sua empresa.")
)

func errRegistroNaoEncontrado(id uuid.UUID) error {
	return erros.Novo(erros.NaoEncontrado, "ATIVIDADE.REGISTRO_NAO_ENCONTRADO",
		"Registro de auditoria não encontrado: "+id.String())
}

func requisicaoInvalida(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", mensagem)
}

func parametroInvalido(mensagem string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.PARAMETRO_INVALIDO", mensagem)
}

// ---------------------------------------------------------------------------------------------------------------
// Parâmetros

// consulta lê a query string, guardando o primeiro erro.
type consulta struct {
	valores url.Values
	err     error
}

func (c *consulta) falhar(err error) {
	if c.err == nil {
		c.err = err
	}
}

func invalido(nome, v string) error {
	return requisicaoInvalida("Valor inválido para o parâmetro '" + nome + "': " + v)
}

func (c *consulta) uuid(nome string) uuid.UUID {
	v := c.valores.Get(nome)
	if v == "" {
		return uuid.Nil
	}
	id, err := uuid.Parse(v)
	if err != nil || len(v) != 36 {
		c.falhar(invalido(nome, v))
	}
	return id
}

func (c *consulta) inteiro(nome string) *int {
	v := c.valores.Get(nome)
	if v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		c.falhar(invalido(nome, v))
		return nil
	}
	return &n
}

func (c *consulta) dia(nome string) time.Time {
	v := c.valores.Get(nome)
	if v == "" {
		return time.Time{}
	}
	d, err := time.ParseInLocation(time.DateOnly, v, fuso)
	if err != nil {
		c.falhar(invalido(nome, v))
	}
	return d
}

// empresaDaConsulta: o membro vê só a própria (empresaId, se vier, tem de ser ela: senão 403
// ATIVIDADE.OUTRA_EMPRESA); o operador escolhe qualquer uma pelo parâmetro (sem ele, 400 ATIVIDADE.EMPRESA_OBRIGATORIA).
func empresaDaConsulta(r *http.Request, c *consulta) (tenant.EmpresaID, error) {
	pedida := c.uuid("empresaId")
	if c.err != nil {
		return tenant.EmpresaID{}, c.err
	}
	u, _ := auth.UsuarioDoContexto(r.Context())
	if u.Operador() {
		if pedida == uuid.Nil {
			return tenant.EmpresaID{}, errEmpresaObrigatoria
		}
		return tenant.ParaOperador(pedida), nil
	}
	if pedida != uuid.Nil && pedida != u.Empresa.UUID() {
		return tenant.EmpresaID{}, errOutraEmpresa
	}
	return u.Empresa, nil
}

// periodo são os últimos dias (1 a 90; nil = 30) até hoje, inclusive.
type periodo struct {
	primeiroDia, hoje time.Time // meia-noite, no fuso
}

func (m *Modulo) ultimosDias(dias *int) (periodo, error) {
	quantos := diasPadrao
	if dias != nil {
		quantos = *dias
	}
	if quantos < 1 || quantos > diasMaximo {
		texto := "null"
		if dias != nil {
			texto = strconv.Itoa(*dias)
		}
		return periodo{}, dadosInvalidos("dias deve ser de 1 a " + strconv.Itoa(diasMaximo) + ": " + texto)
	}
	agora := m.d.Relogio.Agora().In(fuso)
	hoje := time.Date(agora.Year(), agora.Month(), agora.Day(), 0, 0, 0, 0, fuso)
	return periodo{primeiroDia: hoje.AddDate(0, 0, -(quantos - 1)), hoje: hoje}, nil
}

func (p periodo) inicio() time.Time { return p.primeiroDia }
func (p periodo) fim() time.Time    { return p.hoje.AddDate(0, 0, 1) }

// ---------------------------------------------------------------------------------------------------------------
// Auditoria

type quemFez struct {
	UsuarioID *string `json:"usuarioId"`
	Nome      *string `json:"nome"`
	Email     *string `json:"email"`
	Operador  bool    `json:"operador"`
}

type mudanca struct {
	ID              string    `json:"id"`
	Quando          time.Time `json:"quando"`
	Quem            quemFez   `json:"quem"`
	Modulo          string    `json:"modulo"`
	Entidade        string    `json:"entidade"`
	EntidadeID      string    `json:"entidadeId"`
	Acao            string    `json:"acao"`
	CamposAlterados []string  `json:"camposAlterados"`
	RequestID       *string   `json:"requestId"`
}

type mudancaDetalhe struct {
	ID         string           `json:"id"`
	Quando     time.Time        `json:"quando"`
	Quem       quemFez          `json:"quem"`
	Modulo     string           `json:"modulo"`
	Entidade   string           `json:"entidade"`
	EntidadeID string           `json:"entidadeId"`
	Acao       string           `json:"acao"`
	Alteracoes map[string][]any `json:"alteracoes"`
	RequestID  *string          `json:"requestId"`
}

type pagina[T any] struct {
	Itens        []T   `json:"itens"`
	Pagina       int   `json:"pagina"`
	Tamanho      int   `json:"tamanho"`
	TotalItens   int64 `json:"totalItens"`
	TotalPaginas int   `json:"totalPaginas"`
}

func opcional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// resolvedor de quem fez: os usuários da empresa são lidos uma vez; o e-mail sai mascarado (a trilha mostra quem,
// não o contato); o operador não é da empresa e aparece só como operador.
func (m *Modulo) resolvedor(r *http.Request, e tenant.EmpresaID) (func(auditoriaapi.RegistroAuditado) quemFez, error) {
	usuarios, err := m.d.Usuarios.UsuariosComUltimoAcesso(r.Context(), e)
	if err != nil {
		return nil, err
	}
	porID := make(map[uuid.UUID]Usuario, len(usuarios))
	for _, u := range usuarios {
		porID[u.ID] = u
	}
	return func(reg auditoriaapi.RegistroAuditado) quemFez {
		q := quemFez{Operador: reg.Operador}
		if reg.UsuarioID != uuid.Nil {
			q.UsuarioID = opcional(reg.UsuarioID.String())
		}
		if u, ok := porID[reg.UsuarioID]; ok && !reg.Operador && reg.UsuarioID != uuid.Nil {
			email := auditoriaapi.MascararEmail(u.Email)
			q.Nome, q.Email = &u.Nome, &email
		}
		return q
	}, nil
}

func lerPaginacao(c *consulta) (pagina, tamanho int, decrescente bool, err error) {
	inteiro := func(nome string, padrao int) (int, error) {
		v := strings.TrimSpace(c.valores.Get(nome))
		if v == "" {
			return padrao, nil
		}
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, parametroInvalido(nome + " deve ser um número inteiro.")
		}
		return n, nil
	}
	if pagina, err = inteiro("pagina", 0); err != nil {
		return
	}
	if pagina < 0 || pagina > paginaMaxima {
		return 0, 0, false, parametroInvalido("pagina deve estar entre 0 e " + strconv.Itoa(paginaMaxima) + ".")
	}
	if tamanho, err = inteiro("tamanho", tamanhoPadrao); err != nil {
		return
	}
	if tamanho < 1 {
		return 0, 0, false, parametroInvalido("tamanho deve ser maior ou igual a 1.")
	}
	ordenar := c.valores.Get("ordenar")
	if strings.TrimSpace(ordenar) == "" {
		ordenar = "quando,desc"
	}
	partes := strings.Split(ordenar, ",")
	if len(partes) > 2 || strings.TrimSpace(partes[0]) == "" {
		return 0, 0, false, parametroInvalido("ordenar deve ser 'campo' ou 'campo,asc|desc'.")
	}
	direcao := "ASC"
	if len(partes) == 2 {
		direcao = strings.ToUpper(strings.TrimSpace(partes[1]))
	}
	if direcao != "ASC" && direcao != "DESC" {
		return 0, 0, false, parametroInvalido("Direção de ordenação inválida: use asc ou desc.")
	}
	if campo := strings.TrimSpace(partes[0]); campo != "quando" {
		return 0, 0, false, parametroInvalido("Não é possível ordenar por '" + campo + "'. Campos aceitos: quando.")
	}
	return pagina, min(tamanho, tamanhoMaximo), direcao == "DESC", nil
}

func acaoDoFiltro(texto string) (auditoriaapi.Acao, error) {
	t := strings.ToUpper(strings.TrimSpace(texto))
	switch auditoriaapi.Acao(t) {
	case "":
		return "", nil
	case auditoriaapi.Criou, auditoriaapi.Alterou, auditoriaapi.Excluiu:
		return auditoriaapi.Acao(t), nil
	}
	return "", dadosInvalidos("acao deve ser CRIOU, ALTEROU ou EXCLUIU: " + texto)
}

// listarAuditoria: filtros opcionais (usuário, entidade, ação e período em dias inclusive), mais recente primeiro.
func (m *Modulo) listarAuditoria(w http.ResponseWriter, r *http.Request) error {
	c := &consulta{valores: r.URL.Query()}
	empresa, err := empresaDaConsulta(r, c)
	if err != nil {
		return err
	}
	f := auditoriaapi.Filtro{UsuarioID: c.uuid("usuarioId"), Entidade: strings.TrimSpace(c.valores.Get("entidade"))}
	de, ate := c.dia("de"), c.dia("ate")
	if c.err != nil {
		return c.err
	}
	pag, tamanho, decrescente, err := lerPaginacao(c)
	if err != nil {
		return err
	}
	if !de.IsZero() && !ate.IsZero() && de.After(ate) {
		return dadosInvalidos("de deve ser antes de ate: " + de.Format(time.DateOnly) + " > " + ate.Format(time.DateOnly))
	}
	if f.Acao, err = acaoDoFiltro(c.valores.Get("acao")); err != nil {
		return err
	}
	f.De = de
	if !ate.IsZero() {
		f.Ate = ate.AddDate(0, 0, 1)
	}
	lida, err := m.d.Auditoria.Listar(r.Context(), empresa, f, pag, tamanho, decrescente)
	if err != nil {
		return err
	}
	quem, err := m.resolvedor(r, empresa)
	if err != nil {
		return err
	}
	itens := make([]mudanca, 0, len(lida.Itens))
	for _, reg := range lida.Itens {
		itens = append(itens, mudanca{ID: reg.ID.String(), Quando: reg.Quando, Quem: quem(reg), Modulo: reg.Modulo,
			Entidade: reg.Entidade, EntidadeID: reg.EntidadeID, Acao: string(reg.Acao), CamposAlterados: reg.Campos,
			RequestID: opcional(reg.RequestID)})
	}
	return web.JSON(w, http.StatusOK, pagina[mudanca]{Itens: itens, Pagina: pag, Tamanho: tamanho,
		TotalItens: lida.TotalItens, TotalPaginas: int((lida.TotalItens + int64(tamanho) - 1) / int64(tamanho))})
}

// buscarMudanca: um registro da trilha da empresa com as alterações; de outra empresa (ou inexistente) → 404.
func (m *Modulo) buscarMudanca(w http.ResponseWriter, r *http.Request) error {
	v := r.PathValue("id")
	id, err := uuid.Parse(v)
	if err != nil || len(v) != 36 {
		return invalido("id", v)
	}
	c := &consulta{valores: r.URL.Query()}
	empresa, err := empresaDaConsulta(r, c)
	if err != nil {
		return err
	}
	reg, ok, err := m.d.Auditoria.Buscar(r.Context(), empresa, id)
	if err != nil {
		return err
	}
	if !ok {
		return errRegistroNaoEncontrado(id)
	}
	quem, err := m.resolvedor(r, empresa)
	if err != nil {
		return err
	}
	alteracoes := make(map[string][]any, len(reg.Alteracoes))
	for campo, a := range reg.Alteracoes {
		alteracoes[campo] = []any{a.Antes, a.Depois}
	}
	return web.JSON(w, http.StatusOK, mudancaDetalhe{ID: reg.ID.String(), Quando: reg.Quando, Quem: quem(reg),
		Modulo: reg.Modulo, Entidade: reg.Entidade, EntidadeID: reg.EntidadeID, Acao: string(reg.Acao),
		Alteracoes: alteracoes, RequestID: opcional(reg.RequestID)})
}

// ---------------------------------------------------------------------------------------------------------------
// Acessos

type ultimoAcesso struct {
	ID             string     `json:"id"`
	Nome           string     `json:"nome"`
	Email          string     `json:"email"`
	Ativo          bool       `json:"ativo"`
	UltimoAcessoEm *time.Time `json:"ultimoAcessoEm"`
}

type loginFalho struct {
	Hora       time.Time `json:"hora"`
	IP         string    `json:"ip"`
	Email      string    `json:"email"`
	Quantidade int64     `json:"quantidade"`
}

type acessosResposta struct {
	De                  string         `json:"de"`
	Ate                 string         `json:"ate"`
	Usuarios            []ultimoAcesso `json:"usuarios"`
	TotalDeLoginsFalhos int64          `json:"totalDeLoginsFalhos"`
	LoginsFalhos        []loginFalho   `json:"loginsFalhos"`
}

// acessos: usuários com o último login (quem entrou por último primeiro; quem nunca entrou no fim) e os logins
// falhos nas contas da empresa no período (até 200 linhas, mais recentes primeiro, e o total).
func (m *Modulo) acessos(w http.ResponseWriter, r *http.Request) error {
	c := &consulta{valores: r.URL.Query()}
	empresa, err := empresaDaConsulta(r, c)
	if err != nil {
		return err
	}
	dias := c.inteiro("dias")
	if c.err != nil {
		return c.err
	}
	p, err := m.ultimosDias(dias)
	if err != nil {
		return err
	}
	usuarios, err := m.d.Usuarios.UsuariosComUltimoAcesso(r.Context(), empresa)
	if err != nil {
		return err
	}
	slices.SortStableFunc(usuarios, func(a, b Usuario) int {
		switch {
		case a.UltimoAcessoEm == nil && b.UltimoAcessoEm == nil:
		case a.UltimoAcessoEm == nil:
			return 1
		case b.UltimoAcessoEm == nil:
			return -1
		default:
			if n := b.UltimoAcessoEm.Compare(*a.UltimoAcessoEm); n != 0 {
				return n
			}
		}
		return cmp.Or(strings.Compare(a.Nome, b.Nome), strings.Compare(a.Email, b.Email))
	})
	falhos, err := m.d.Operacao.LoginsFalhos(r.Context(), empresa, p.inicio(), p.fim(), linhasDeLoginErr)
	if err != nil {
		return err
	}
	resp := acessosResposta{De: p.primeiroDia.Format(time.DateOnly), Ate: p.hoje.Format(time.DateOnly),
		Usuarios: make([]ultimoAcesso, 0, len(usuarios)), TotalDeLoginsFalhos: falhos.Total,
		LoginsFalhos: make([]loginFalho, 0, len(falhos.Linhas))}
	for _, u := range usuarios {
		resp.Usuarios = append(resp.Usuarios, ultimoAcesso{ID: u.ID.String(), Nome: u.Nome, Email: u.Email,
			Ativo: u.Ativo, UltimoAcessoEm: u.UltimoAcessoEm})
	}
	for _, l := range falhos.Linhas {
		resp.LoginsFalhos = append(resp.LoginsFalhos, loginFalho(l))
	}
	return web.JSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------------------------------------------
// Uso e plano

type planoDaEmpresa struct {
	Codigo           string   `json:"codigo"`
	Nome             string   `json:"nome"`
	LimiteDeUsuarios *int     `json:"limiteDeUsuarios"`
	Modulos          []string `json:"modulos"`
}

type moduloLiberado struct {
	Codigo            string  `json:"codigo"`
	Nome              string  `json:"nome"`
	DoPlano           bool    `json:"doPlano"`
	LicencaVigente    bool    `json:"licencaVigente"`
	ValidadeDaLicenca *string `json:"validadeDaLicenca"`
}

type licencaDaEmpresa struct {
	Modulo   string  `json:"modulo"`
	Nome     string  `json:"nome"`
	Status   string  `json:"status"`
	Validade *string `json:"validade"`
	Vigente  bool    `json:"vigente"`
	Avulsa   bool    `json:"avulsa"`
}

type usoEPlanoResposta struct {
	Plano            *planoDaEmpresa    `json:"plano"`
	UsuariosAtivos   int64              `json:"usuariosAtivos"`
	LimiteDeUsuarios *int               `json:"limiteDeUsuarios"`
	Modulos          []moduloLiberado   `json:"modulos"`
	Licencas         []licencaDaEmpresa `json:"licencas"`
}

// usoEPlano: plano, módulos (do plano e avulsos), licenças e vencimentos, usuários ativos × limite do plano (os da
// conta inteira: a contagem que o limite usa).
func (m *Modulo) usoEPlano(w http.ResponseWriter, r *http.Request) error {
	c := &consulta{valores: r.URL.Query()}
	empresa, err := empresaDaConsulta(r, c)
	if err != nil {
		return err
	}
	contratado, err := m.d.Contratado.PlanoELicencas(r.Context(), empresa)
	if err != nil {
		return err
	}
	usuarios, err := m.d.Usuarios.UsuariosNoLimite(r.Context(), empresa)
	if err != nil {
		return err
	}
	resp := usoEPlanoResposta{UsuariosAtivos: int64(usuarios), Modulos: []moduloLiberado{}, Licencas: []licencaDaEmpresa{}}
	if p := contratado.Plano; p != nil {
		resp.Plano = &planoDaEmpresa{Codigo: p.Codigo, Nome: p.Nome, LimiteDeUsuarios: p.LimiteDeUsuarios,
			Modulos: p.Modulos}
		resp.LimiteDeUsuarios = p.LimiteDeUsuarios
	}
	for _, mod := range contratado.Modulos {
		resp.Modulos = append(resp.Modulos, moduloLiberado{Codigo: mod.Codigo, Nome: mod.Nome, DoPlano: mod.DoPlano,
			LicencaVigente: mod.LicencaVigente, ValidadeDaLicenca: opcional(mod.ValidadeDaLicenca)})
	}
	for _, l := range contratado.Licencas {
		resp.Licencas = append(resp.Licencas, licencaDaEmpresa{Modulo: l.Modulo, Nome: l.Nome, Status: l.Status,
			Validade: opcional(l.Validade), Vigente: l.Vigente, Avulsa: l.Avulsa})
	}
	return web.JSON(w, http.StatusOK, resp)
}

// ---------------------------------------------------------------------------------------------------------------
// Erros

type erroDoDia struct {
	Dia          string  `json:"dia"`
	Modulo       string  `json:"modulo"`
	NomeDoModulo *string `json:"nomeDoModulo"`
	Quantidade   int64   `json:"quantidade"`
	Mensagem     string  `json:"mensagem"`
}

// erros: por dia e módulo nos últimos dias, mais recente primeiro, com uma mensagem genérica (nunca a técnica).
func (m *Modulo) erros(w http.ResponseWriter, r *http.Request) error {
	c := &consulta{valores: r.URL.Query()}
	empresa, err := empresaDaConsulta(r, c)
	if err != nil {
		return err
	}
	dias := c.inteiro("dias")
	if c.err != nil {
		return c.err
	}
	p, err := m.ultimosDias(dias)
	if err != nil {
		return err
	}
	lidos, err := m.d.Operacao.ErrosPorDia(r.Context(), empresa, p.primeiroDia.Format(time.DateOnly),
		p.hoje.Format(time.DateOnly))
	if err != nil {
		return err
	}
	slices.SortStableFunc(lidos, func(a, b ErrosDoDia) int {
		return cmp.Or(strings.Compare(b.Dia, a.Dia), strings.Compare(a.Modulo, b.Modulo))
	})
	lista := make([]erroDoDia, 0, len(lidos))
	for _, e := range lidos {
		item := erroDoDia{Dia: e.Dia, Modulo: e.Modulo, Quantidade: e.Quantidade, Mensagem: foraDeModulo}
		if e.Modulo != "" {
			nome := e.Modulo
			if def, ok := catalogo.Buscar(e.Modulo); ok {
				nome = def.Nome
			}
			item.NomeDoModulo, item.Mensagem = &nome, "Instabilidade em "+nome
		}
		lista = append(lista, item)
	}
	return web.JSON(w, http.StatusOK, lista)
}
