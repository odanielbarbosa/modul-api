// Package api é a porta do módulo licencas para os outros módulos (no Java, ContratoLicencaApi e o
// ModuloLicenciadoInterceptor): perguntar se a empresa pode usar um módulo, bloquear as rotas de um módulo sem
// licença e montar as licenças de uma empresa nova na transação do setup.
//
// Quem implementa Licencas é o módulo licencas; o main entrega a implementação a quem precisa.
package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Licencas é o que os outros módulos usam do módulo licencas.
type Licencas interface {
	// EmpresaTemAcessoAoModulo: o módulo (código do catálogo, ex.: FINANCEIRO) está no plano da empresa ou ela
	// tem licença vigente dele hoje. Guarda a resposta por até 60 s, como o Java.
	EmpresaTemAcessoAoModulo(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error)
	// ModuloLigado: o módulo não está desligado (pelo ambiente nem pelo operador da plataforma).
	ModuloLigado(ctx context.Context, modulo string) (bool, error)
	// ItensDaEmpresaNova monta o que uma empresa nova passa a usar, para entrar na transação de quem a cria:
	//   - módulos informados → um contrato com eles e uma licença por módulo;
	//   - nenhum informado → o plano padrão, se houver;
	//   - sem plano padrão → o contrato padrão do catálogo (FINANCEIRO).
	// Módulo que não é de negócio → 422 CONTRATO_LICENCA.MODULO_INVALIDO.
	ItensDaEmpresaNova(ctx context.Context, empresa tenant.EmpresaID, modulos []string) (EmpresaNova, error)
	// ItensDoCadastro monta o trial do cadastro: um contrato com os módulos até fim (AAAA-MM-DD) e o plano padrão, se
	// houver. Modulos = os do trial mais os do plano.
	ItensDoCadastro(ctx context.Context, empresa tenant.EmpresaID, modulos []string, fim string) (EmpresaNova, error)
	// LimiteDeUsuarios é o teto de usuários ATIVOS da empresa, do plano dela; nil = sem limite.
	LimiteDeUsuarios(ctx context.Context, empresa tenant.EmpresaID) (*int, error)
	// LimiteDeEmpresas é quantas empresas a conta da empresa pode ter: as do plano da titular (sem plano: 1) mais as
	// empresas extras vigentes que o operador liberou para a titular (como os pacotes extras da Lia).
	LimiteDeEmpresas(ctx context.Context, empresa tenant.EmpresaID) (LimiteDeEmpresas, error)
}

// LimiteDeEmpresas é o limite de empresas da conta: DoPlano + Extras.
type LimiteDeEmpresas struct {
	// DoPlano: as empresas do plano da titular.
	DoPlano int
	// Extras: as empresas extras vigentes liberadas para a titular.
	Extras int
}

// Total é o limite efetivo.
func (l LimiteDeEmpresas) Total() int { return l.DoPlano + l.Extras }

// EmpresaNova é o resultado de ItensDaEmpresaNova.
type EmpresaNova struct {
	// Itens a gravar na mesma transação que cria a empresa (condicionados a não existirem).
	Itens []types.TransactWriteItem
	// Modulos liberados: os informados, os do plano padrão ou os do contrato padrão.
	Modulos []string
}

// Erros do bloqueio por módulo, os mesmos do Java.
var (
	// ErrModuloDesligado: rota de módulo desligado responde como rota que não existe.
	ErrModuloDesligado = func(modulo string) error {
		return erros.Novo(erros.NaoEncontrado, "COMUM.NAO_ENCONTRADO", "Módulo "+modulo+" desligado.")
	}
	// ErrModuloNaoLicenciado: a empresa não tem licença vigente nem o módulo no plano.
	ErrModuloNaoLicenciado = func(modulo string) error {
		return erros.Novo(erros.AcessoNegado, "COMUM.MODULO_NAO_LICENCIADO",
			"Empresa sem licença ativa para o módulo "+modulo+".")
	}
)

// ExigirModulo protege as rotas de um módulo de negócio, como o ModuloLicenciadoInterceptor do Java. Já inclui o
// auth.Exigir. Na ordem:
//   - sem usuário autenticado → 401 (auth.Exigir);
//   - módulo desligado → 404 COMUM.NAO_ENCONTRADO;
//   - módulo não licenciável (ex.: ATIVIDADE) → passa;
//   - operador da plataforma → 403 COMUM.OPERADOR_SEM_EMPRESA;
//   - sem licença vigente nem o módulo no plano → 403 COMUM.MODULO_NAO_LICENCIADO.
//
// A checagem de acesso da tela (auth.ExigirAcesso) vem depois, por dentro:
//
//	rt.Handle("GET /financeiro/contas",
//		api.ExigirModulo(l, "FINANCEIRO")(auth.ExigirAcesso("FINANCEIRO_VISUALIZAR")(h)))
func ExigirModulo(l Licencas, modulo string) web.Middleware {
	return func(next http.Handler) http.Handler {
		return auth.Exigir(web.Handler(func(w http.ResponseWriter, r *http.Request) error {
			if err := conferir(r.Context(), l, modulo, true); err != nil {
				return err
			}
			next.ServeHTTP(w, r)
			return nil
		}))
	}
}

// ExigirModuloLigado protege a parte gratuita de um módulo pago (no Java, rotasSemLicenca): só confere que o módulo
// está ligado (senão 404 COMUM.NAO_ENCONTRADO), sem olhar a licença. Já inclui o auth.Exigir.
func ExigirModuloLigado(l Licencas, modulo string) web.Middleware {
	return func(next http.Handler) http.Handler {
		return auth.Exigir(web.Handler(func(w http.ResponseWriter, r *http.Request) error {
			if err := conferir(r.Context(), l, modulo, false); err != nil {
				return err
			}
			next.ServeHTTP(w, r)
			return nil
		}))
	}
}

func conferir(ctx context.Context, l Licencas, modulo string, licenca bool) error {
	ligado, err := l.ModuloLigado(ctx, modulo)
	if err != nil {
		return err
	}
	if !ligado {
		return ErrModuloDesligado(modulo)
	}
	definicao, existe := catalogo.Buscar(modulo)
	if !licenca || !existe || !definicao.Licenciavel {
		return nil
	}
	empresa, temEmpresa := tenant.DoContexto(ctx)
	if !temEmpresa {
		return erros.OperadorSemEmpresa
	}
	pode, err := l.EmpresaTemAcessoAoModulo(ctx, empresa, definicao.Codigo)
	if err != nil {
		return err
	}
	if !pode {
		slog.InfoContext(ctx, "módulo sem licença", "modulo", definicao.Codigo)
		return ErrModuloNaoLicenciado(definicao.Codigo)
	}
	return nil
}
