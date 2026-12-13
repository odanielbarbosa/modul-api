package plataforma

import (
	"strings"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// Acessos que decidem o que o operador da plataforma pode fazer nas empresas.
const (
	acessoEmpresasVisualizar = "EMPRESAS_VISUALIZAR"
	acessoEmpresasEditar     = "EMPRESAS_EDITAR"
	acessoUsuariosVisualizar = "USUARIOS_VISUALIZAR"
	acessoUsuariosEditar     = "USUARIOS_EDITAR"
)

// chamador é quem pede uma operação sobre usuários (o Chamador do Java): o isolamento entre empresas e a
// hierarquia de acessos. empresa vazia = operador da plataforma (e, no alvo, "é um operador").
type chamador struct {
	id      string
	empresa string
	acessos map[string]bool
	// sistema: fluxo interno (provisionar empresa, criar o administrador), sem as conferências de quem pede.
	sistema bool
}

// chamadorDoSistema é o Chamador.sistema() do Java.
var chamadorDoSistema = chamador{sistema: true}

func chamadorDe(u auth.Usuario) chamador {
	c := chamador{id: u.ID.String(), acessos: u.Acessos}
	if !u.Operador() {
		c.empresa = u.Empresa.String()
	}
	return c
}

func (c chamador) operador() bool { return c.empresa == "" }

// operadorPlataforma: operador com EMPRESAS_VISUALIZAR, que enxerga usuários de qualquer empresa.
func (c chamador) operadorPlataforma() bool {
	return c.operador() && c.acessos[acessoEmpresasVisualizar]
}

func errAcessoNegado(codigo, mensagem string) error {
	return erros.Novo(erros.AcessoNegado, "IDENTIDADE_ACESSO."+codigo, mensagem)
}

func errDadosInvalidos(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "IDENTIDADE_ACESSO."+codigo, mensagem)
}

var errDeOutraEmpresa = errAcessoNegado("USUARIO_DE_OUTRA_EMPRESA", "Acesso negado: usuário de outra empresa.")

// exigirPodeVer: leitura de usuário de outra empresa só pelo operador com EMPRESAS_VISUALIZAR.
func (c chamador) exigirPodeVer(empresaAlvo string) error {
	if !c.operadorPlataforma() && empresaAlvo != c.empresa {
		return errDeOutraEmpresa
	}
	return nil
}

func (c chamador) podeEscreverEm(empresaAlvo string) bool {
	return empresaAlvo == c.empresa || (c.operador() && c.acessos[acessoEmpresasEditar])
}

// exigirPodeAlterar: escrita em usuário de outra empresa só pelo operador com EMPRESAS_EDITAR.
func (c chamador) exigirPodeAlterar(empresaAlvo string) error {
	if !c.podeEscreverEm(empresaAlvo) {
		return errDeOutraEmpresa
	}
	return nil
}

func (c chamador) exigirPodeCriarEm(empresaAlvo string) error {
	if !c.sistema && !c.podeEscreverEm(empresaAlvo) {
		return errAcessoNegado("USUARIO_DE_OUTRA_EMPRESA", "Apenas o operador de plataforma pode criar usuários em outra empresa.")
	}
	return nil
}

// exigirPodeGerenciar: além do isolamento, o alvo não pode ter acesso que o chamador não tem (salvo ele mesmo).
func (c chamador) exigirPodeGerenciar(alvo Usuario) error {
	if err := c.exigirPodeAlterar(alvo.EmpresaID); err != nil {
		return err
	}
	if alvo.ID == c.id {
		return nil
	}
	for _, a := range alvo.Acessos {
		if !c.tem(a) {
			return errAcessoNegado("USUARIO_COM_MAIS_ACESSOS", "Acesso negado: este usuário tem acessos que você não possui.")
		}
	}
	return nil
}

// tem diz se o chamador tem o acesso (para conceder ou gerenciar quem o tem). Acesso de tela: tem o do módulo com a
// mesma operação e, se tiver acesso personalizado no módulo, a própria tela.
func (c chamador) tem(acesso string) bool {
	if c.acessos[acesso] {
		return true
	}
	recurso, _, operacao, ok := catalogo.AcessoDeTela(acesso)
	return ok && c.acessos[recurso+"_"+operacao] && !catalogo.Personalizado(c.acessos, recurso)
}

// exigirPodeConceder: só concede o acesso que tem.
func (c chamador) exigirPodeConceder(concedidos []string) error {
	if c.sistema {
		return nil
	}
	for _, a := range concedidos {
		if catalogo.Retirado(a) {
			continue // acessosValidados tira
		}
		if !c.tem(strings.ToUpper(strings.TrimSpace(a))) {
			return errAcessoNegado("ACESSO_NAO_CONCEDIVEL", "Você não pode conceder um acesso que não possui: "+a)
		}
	}
	return nil
}

// acessosValidados confere os códigos no catálogo (AcessosValidados do Java): desconhecido → ACESSO_INVALIDO; de
// operador para usuário de empresa → ACESSO_SO_DO_OPERADOR. Devolve normalizados (EDITAR implica VISUALIZAR).
func acessosValidados(codigos []string, operador bool) ([]string, error) {
	doAdmin := map[string]bool{}
	for _, a := range catalogo.AcessosDoAdminDaEmpresa() {
		doAdmin[a] = true
	}
	var validos []string
	for _, codigo := range codigos {
		if strings.TrimSpace(codigo) == "" {
			continue
		}
		normalizado := strings.ToUpper(strings.TrimSpace(codigo))
		if catalogo.Retirado(normalizado) {
			continue // gravado no usuário antes de o módulo sair do catálogo: some ao salvar
		}
		if !catalogo.AcessoValido(normalizado) {
			return nil, errDadosInvalidos("ACESSO_INVALIDO", "Acesso inválido: "+codigo)
		}
		doRecurso := normalizado
		if recurso, _, operacao, ok := catalogo.AcessoDeTela(normalizado); ok {
			doRecurso = recurso + "_" + operacao
		}
		if !operador && !doAdmin[doRecurso] {
			return nil, errDadosInvalidos("ACESSO_SO_DO_OPERADOR",
				"Acesso exclusivo do operador da plataforma (não vale para usuário de empresa): "+codigo)
		}
		validos = append(validos, normalizado)
	}
	validos = NormalizarAcessos(validos)
	tem := map[string]bool{}
	for _, a := range validos {
		tem[a] = true
	}
	// A tela só estreita o módulo: o acesso de tela pede o do módulo com a mesma operação.
	for _, a := range validos {
		if recurso, _, operacao, ok := catalogo.AcessoDeTela(a); ok && !tem[recurso+"_"+operacao] {
			return nil, errDadosInvalidos("ACESSO_DE_TELA_SEM_MODULO",
				"O acesso "+a+" precisa do acesso "+recurso+"_"+operacao+" ao módulo.")
		}
	}
	return validos, nil
}
