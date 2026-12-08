// Package erros define o erro de negócio (com código estável MODULO.CODIGO) e a resposta de erro no formato
// ProblemDetail (RFC 9457), idêntica à do backend em Java: o front decide pelo campo "codigo", nunca pelo texto.
//
//	{ "type": "about:blank", "title": "Violação de regra de negócio", "status": 422,
//	  "detail": "Lançamento já está pago.", "instance": "/gestao-financeira/lancamentos/…/pagar",
//	  "codigo": "GESTAO_FINANCEIRA.LANCAMENTO_JA_PAGO" }
package erros

import (
	"errors"
	"net/http"
)

// Tipo do erro de negócio: define o status HTTP.
type Tipo int

// Tipos, os mesmos do DomainException do Java.
const (
	NaoEncontrado Tipo = iota + 1
	Conflito
	NaoAutorizado
	AcessoNegado
	RegraDeNegocio
	RequisicaoInvalida
	// MuitasTentativas: limite de tentativas estourado (429, com Retry-After).
	MuitasTentativas
	// Indisponivel: falha temporária de um terceiro (503, com Retry-After), nunca 500.
	Indisponivel
)

// Erro é um erro de negócio com código estável. Código publicado não muda de significado.
type Erro struct {
	Tipo     Tipo
	Codigo   string
	Mensagem string
	// TentarDeNovoEm vai no Retry-After (segundos), quando maior que zero.
	TentarDeNovoEm int
	// Titulo troca o título padrão do tipo, quando não vazio.
	Titulo string
	// Dados que o front precisa para seguir (ex.: o desafio do MFA no login); vão no campo "dados" da resposta.
	Dados map[string]string
}

func (e *Erro) Error() string { return e.Codigo + ": " + e.Mensagem }

// Novo cria um erro de negócio.
func Novo(tipo Tipo, codigo, mensagem string) *Erro {
	return &Erro{Tipo: tipo, Codigo: codigo, Mensagem: mensagem}
}

// Como devolve o erro de negócio dentro de err, se houver.
func Como(err error) (*Erro, bool) {
	var e *Erro
	ok := errors.As(err, &e)
	return e, ok
}

// Erros comuns a todos os módulos.
var (
	// VersaoDesatualizada: alguém gravou o registro antes (controle otimista pela versão).
	VersaoDesatualizada = Novo(Conflito, "COMUM.CONFLITO_DE_VERSAO",
		"O registro foi alterado por outra pessoa. Recarregue e tente de novo.")
	// OperadorSemEmpresa: o operador da plataforma chamou uma rota de uso de uma empresa.
	OperadorSemEmpresa = Novo(AcessoNegado, "COMUM.OPERADOR_SEM_EMPRESA",
		"O operador da plataforma não pertence a uma empresa: esta rota é de uso de uma empresa.")
)

// CampoInvalido é um erro de validação de um campo do corpo.
type CampoInvalido struct {
	Campo    string `json:"campo"`
	Mensagem string `json:"mensagem"`
}

// Problema é a resposta de erro (ProblemDetail).
type Problema struct {
	Type     string          `json:"type"`
	Title    string          `json:"title"`
	Status   int             `json:"status"`
	Detail   string          `json:"detail,omitempty"`
	Instance string          `json:"instance,omitempty"`
	Codigo   string          `json:"codigo"`
	Campos   []CampoInvalido `json:"campos,omitempty"`
	// Motivo de uma indisponibilidade temporária (ex.: BANCO_INDISPONIVEL).
	Motivo string `json:"motivo,omitempty"`
	// Dados do erro de negócio que o front usa para seguir (Erro.Dados).
	Dados map[string]string `json:"dados,omitempty"`
}

// DoErro monta o Problema de um erro de negócio.
func DoErro(e *Erro, caminho string) Problema {
	return Problema{
		Type:     "about:blank",
		Title:    tituloDo(e),
		Status:   status(e.Tipo),
		Detail:   e.Mensagem,
		Instance: caminho,
		Codigo:   e.Codigo,
		Dados:    e.Dados,
	}
}

// PorStatus monta um Problema genérico, com o código pelo status (mesma tabela do Java).
func PorStatus(st int, titulo, detalhe, caminho string) Problema {
	if titulo == "" {
		titulo = http.StatusText(st)
	}
	return Problema{
		Type: "about:blank", Title: titulo, Status: st, Detail: detalhe, Instance: caminho, Codigo: CodigoPorStatus(st),
	}
}

// CodigoPorStatus é o código de um erro que ninguém nomeou.
func CodigoPorStatus(st int) string {
	switch st {
	case 400:
		return "COMUM.REQUISICAO_INVALIDA"
	case 401:
		return "COMUM.NAO_AUTENTICADO"
	case 403:
		return "COMUM.ACESSO_NEGADO"
	case 404:
		return "COMUM.NAO_ENCONTRADO"
	case 405:
		return "COMUM.METODO_NAO_PERMITIDO"
	case 406, 415:
		return "COMUM.FORMATO_NAO_SUPORTADO"
	case 409:
		return "COMUM.CONFLITO"
	}
	if st >= 500 {
		return "COMUM.ERRO_INTERNO"
	}
	return "COMUM.REQUISICAO_INVALIDA"
}

func status(t Tipo) int {
	switch t {
	case NaoEncontrado:
		return http.StatusNotFound
	case Conflito:
		return http.StatusConflict
	case NaoAutorizado:
		return http.StatusUnauthorized
	case AcessoNegado:
		return http.StatusForbidden
	case RegraDeNegocio:
		return http.StatusUnprocessableEntity
	case MuitasTentativas:
		return http.StatusTooManyRequests
	case Indisponivel:
		return http.StatusServiceUnavailable
	default:
		return http.StatusBadRequest
	}
}

func tituloDo(e *Erro) string {
	if e.Titulo != "" {
		return e.Titulo
	}
	return titulo(e.Tipo)
}

func titulo(t Tipo) string {
	switch t {
	case NaoEncontrado:
		return "Não encontrado"
	case Conflito:
		return "Conflito"
	case NaoAutorizado:
		return "Não autenticado"
	case AcessoNegado:
		return "Acesso negado"
	case RegraDeNegocio:
		return "Violação de regra de negócio"
	case MuitasTentativas:
		return "Muitas tentativas"
	case Indisponivel:
		return "Serviço indisponível"
	default:
		return "Requisição inválida"
	}
}
