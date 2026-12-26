package auth

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Situacao do usuário do token, conferida a cada requisição.
type Situacao int

// Situações possíveis.
const (
	// Vigente: o token vale.
	Vigente Situacao = iota
	// Desatualizado: acessos, senha ou situação mudaram depois da emissão; vale como token inválido.
	Desatualizado
	// UsuarioInativo: o usuário foi inativado ou excluído.
	UsuarioInativo
	// EmpresaInativa: a empresa do membro está inativa.
	EmpresaInativa
)

// Conferencia confere se o usuário do token ainda pode usá-lo (existe, está ativo, a versão é a do token, a empresa
// está ativa). Quem implementa é o módulo plataforma.
type Conferencia interface {
	Conferir(ctx context.Context, u Usuario) (Situacao, error)
}

// RotaComSenhaProvisoria diz se a rota aceita um token de senha provisória (trocar a senha, ler o próprio
// usuário, sair).
type RotaComSenhaProvisoria func(r *http.Request) bool

type chaveDoUsuario struct{}

type motivo int

const (
	semMotivo motivo = iota
	motivoEmpresaInativa
	motivoUsuarioInativo
	motivoSenhaProvisoria
	motivoSessaoRestrita
)

type estado struct {
	usuario *Usuario
	motivo  motivo
}

// UsuarioDoContexto devolve o usuário autenticado da requisição.
func UsuarioDoContexto(ctx context.Context) (Usuario, bool) {
	e, ok := ctx.Value(chaveDoUsuario{}).(*estado)
	if !ok || e.usuario == nil {
		return Usuario{}, false
	}
	return *e.usuario, true
}

// Autenticar lê o Bearer, valida e confere o token e põe o usuário e a empresa no contexto. Não recusa nada:
// rota pública segue funcionando; quem recusa é o Exigir das rotas protegidas, com o motivo certo.
func Autenticar(emissor *Emissor, conferencia Conferencia, senhaProvisoria RotaComSenhaProvisoria) web.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cabecalho := r.Header.Get("Authorization")
			token, temBearer := strings.CutPrefix(cabecalho, "Bearer ")
			if !temBearer {
				next.ServeHTTP(w, r)
				return
			}
			u, ok := emissor.Autenticar(token)
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			situacao, err := conferencia.Conferir(r.Context(), u)
			if err != nil {
				web.Responder(w, r, err)
				return
			}
			e := &estado{}
			switch {
			case situacao == EmpresaInativa:
				e.motivo = motivoEmpresaInativa
			case situacao == UsuarioInativo:
				e.motivo = motivoUsuarioInativo
			case situacao == Desatualizado:
				// como token inválido
			case u.SenhaProvisoria && (senhaProvisoria == nil || !senhaProvisoria(r)):
				e.motivo = motivoSenhaProvisoria
			case u.Escopo != "" && !rotaDoEscopo(u.Escopo, r):
				e.motivo = motivoSessaoRestrita
			default:
				e.usuario = &u
			}
			ctx := context.WithValue(r.Context(), chaveDoUsuario{}, e)
			if e.usuario != nil {
				logs.Adicionar(ctx, logs.UsuarioID, u.ID.String())
				if !u.Operador() {
					ctx = tenant.NoContexto(ctx, u.Empresa)
					logs.Adicionar(ctx, logs.EmpresaID, u.Empresa.String())
				}
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Exigir recusa a requisição sem usuário autenticado: 401 com o código do motivo (empresa inativa, usuário
// inativo, sem token) ou 403 COMUM.TROCA_DE_SENHA_OBRIGATORIA para a senha provisória e COMUM.SESSAO_RESTRITA para a
// sessão com escopo fora das rotas dele.
func Exigir(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := UsuarioDoContexto(r.Context()); ok {
			next.ServeHTTP(w, r)
			return
		}
		m := semMotivo
		if e, ok := r.Context().Value(chaveDoUsuario{}).(*estado); ok {
			m = e.motivo
		}
		caminho := r.URL.Path
		var p erros.Problema
		switch m {
		case motivoSenhaProvisoria:
			p = erros.PorStatus(http.StatusForbidden, "Troca de senha obrigatória",
				"Troque a senha provisória antes de continuar.", caminho)
			p.Codigo = "COMUM.TROCA_DE_SENHA_OBRIGATORIA"
		case motivoSessaoRestrita:
			p = erros.PorStatus(http.StatusForbidden, "Sessão restrita",
				"Este login só vale para o Comercial. Entre na Operação ou no Console com a verificação em duas etapas.", caminho)
			p.Codigo = "COMUM.SESSAO_RESTRITA"
		case motivoUsuarioInativo:
			p = erros.PorStatus(http.StatusUnauthorized, "Usuário inativo",
				"Este usuário foi inativado. Fale com o administrador da sua empresa.", caminho)
			p.Codigo = "COMUM.USUARIO_INATIVO"
		case motivoEmpresaInativa:
			p = erros.PorStatus(http.StatusUnauthorized, "Empresa inativa",
				"A empresa desta conta está inativa. Fale com o suporte.", caminho)
			p.Codigo = "COMUM.EMPRESA_INATIVA"
		default:
			p = erros.PorStatus(http.StatusUnauthorized, "Não autenticado",
				"Autenticação necessária: envie um token válido.", caminho)
		}
		if p.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		slog.InfoContext(r.Context(), "requisição recusada", "codigo", p.Codigo)
		web.Problema(w, p)
	})
}

// ExigirAcesso recusa quem não tem o acesso: 403 COMUM.ACESSO_NEGADO. Já inclui o Exigir.
func ExigirAcesso(acesso string) web.Middleware {
	return func(next http.Handler) http.Handler {
		return Exigir(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u, _ := UsuarioDoContexto(r.Context())
			if !u.Tem(acesso) {
				slog.InfoContext(r.Context(), "acesso negado", "acesso", acesso)
				web.Problema(w, erros.PorStatus(http.StatusForbidden, "Acesso negado",
					"Seu usuário não tem permissão para esta operação.", r.URL.Path))
				return
			}
			next.ServeHTTP(w, r)
		}))
	}
}

// ExigirEmpresa recusa o operador da plataforma numa rota de uso de uma empresa: 403 COMUM.OPERADOR_SEM_EMPRESA.
// Já inclui o Exigir.
func ExigirEmpresa(next http.Handler) http.Handler {
	return Exigir(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := tenant.DoContexto(r.Context()); !ok {
			web.Responder(w, r, erros.OperadorSemEmpresa)
			return
		}
		next.ServeHTTP(w, r)
	}))
}

// RecusaTudo é a conferência enquanto o módulo plataforma não existe nesta API: nenhum token vale. Seguro por
// padrão; a fase 1 troca pela conferência de verdade.
type RecusaTudo struct{}

// Conferir trata todo token como desatualizado.
func (RecusaTudo) Conferir(context.Context, Usuario) (Situacao, error) { return Desatualizado, nil }

// ExigirTela aplica o acesso por tela (catalogo.PodeUsarRota) a toda rota de módulo com telas, para quem tem acesso
// personalizado nele: tela sem acesso = 403 COMUM.ACESSO_NEGADO. Sem usuário, operador ou sem acesso personalizado,
// segue (a rota confere o acesso do módulo). Vai logo depois do Autenticar.
func ExigirTela(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := UsuarioDoContexto(r.Context())
		leitura := r.Method == http.MethodGet || r.Method == http.MethodHead
		if ok && !u.Operador() && !catalogo.PodeUsarRota(u.Acessos, r.URL.Path, leitura) {
			slog.InfoContext(r.Context(), "acesso negado à tela", "caminho", r.URL.Path)
			web.Problema(w, erros.PorStatus(http.StatusForbidden, "Acesso negado",
				"Seu usuário não tem acesso a esta tela.", r.URL.Path))
			return
		}
		next.ServeHTTP(w, r)
	})
}
