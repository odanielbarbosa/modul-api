// Package catalogo lista os módulos da plataforma e os recursos de acesso de cada um, igual ao CatalogoDeModulos do
// Java: é daqui que saem a matriz de acessos (GET /acessos/catalogo), os acessos do operador criado no setup e os do
// administrador de uma empresa nova.
//
// Os módulos que ainda não foram portados para o Go continuam aqui: os acessos deles estão gravados nos usuários e
// precisam continuar válidos.
package catalogo

import (
	"sort"
	"strings"
)

// Tipo de módulo. A ordem importa: a matriz de acessos lista PLATAFORMA antes de NEGOCIO.
type Tipo int

// Tipos de módulo.
const (
	Plataforma Tipo = iota
	Negocio
)

// Operações de cada recurso.
const (
	Visualizar = "VISUALIZAR"
	Editar     = "EDITAR"
)

// Recurso é uma tela ou área, com os acessos <codigo>_VISUALIZAR e <codigo>_EDITAR.
type Recurso struct {
	Codigo string
	Rotulo string
	// Ordem na matriz de acessos, dentro do tipo do módulo.
	Ordem int
	// ConcedidoAoAdminDaEmpresa: o administrador de uma empresa nova recebe os dois acessos; os outros são só do
	// operador da plataforma.
	ConcedidoAoAdminDaEmpresa bool
}

// AcessoVisualizar é o acesso de leitura (ex.: FINANCEIRO_VISUALIZAR).
func (r Recurso) AcessoVisualizar() string { return r.Codigo + "_" + Visualizar }

// AcessoEditar é o acesso de escrita (ex.: FINANCEIRO_EDITAR).
func (r Recurso) AcessoEditar() string { return r.Codigo + "_" + Editar }

// Modulo da plataforma.
type Modulo struct {
	Codigo    string
	Nome      string
	Descricao string
	Tipo      Tipo
	// Licenciavel: a empresa precisa de licença para usar.
	Licenciavel bool
	// IncluidoNoContratoPadrao: entra no contrato quando o setup não diz quais módulos.
	IncluidoNoContratoPadrao bool
	// PrefixoAPI das rotas do módulo (vazio = sem rota própria).
	PrefixoAPI string
	Recursos   []Recurso
}

// modulos são os do Java, com os mesmos códigos e textos.
var modulos = []Modulo{
	{Codigo: "ATIVIDADE", Nome: "Atividade da empresa",
		Descricao: "Quem mudou o quê, acessos, uso e plano e os erros que afetaram a empresa.",
		Tipo:      Negocio, PrefixoAPI: "/atividade",
		Recursos: []Recurso{{"ATIVIDADE", "Atividade da empresa", 20, true}}},
	{Codigo: "AUDITORIA", Nome: "Auditoria", Descricao: "Trilha de auditoria das mudanças em cada empresa.",
		Tipo: Plataforma},
	{Codigo: "LIA", Nome: "LIA",
		Descricao: "Assistente: peça em texto (\"adicionar uma despesa de R$ 130\") e o formulário do módulo abre preenchido.",
		Tipo:      Negocio, Licenciavel: true, PrefixoAPI: "/lia",
		Recursos: []Recurso{{"LIA", "LIA", 40, true}}},
	{Codigo: "COMPRAS", Nome: "Compras",
		Descricao: "Cotação de preços com vários fornecedores, pedido de compra com aprovação e o recebimento, que dá entrada no estoque e gera a conta a pagar.",
		Tipo:      Negocio, Licenciavel: true, PrefixoAPI: "/compras",
		Recursos: []Recurso{{"COMPRAS", "Compras", 36, true}}},
	{Codigo: "CONTRATO_LICENCA", Nome: "Contratos e Licenças", Descricao: "Contratos e licenças de módulos por empresa.",
		Tipo: Plataforma, Recursos: []Recurso{{"LICENCAS", "Licenças", 20, false}}},
	{Codigo: "CONTRATOS", Nome: "Contratos",
		Descricao: "Contratos com clientes, fornecedores e parceiros: vigência, reajuste, medição com retenção, aviso de vencimento por e-mail e PDF anexado.",
		Tipo:      Negocio, Licenciavel: true, PrefixoAPI: "/contratos",
		Recursos: []Recurso{{"CONTRATOS", "Contratos", 30, true}}},
	{Codigo: "EMPRESA", Nome: "Empresas", Descricao: "Cadastro das empresas (tenants) da plataforma.",
		Tipo: Plataforma, Recursos: []Recurso{{"EMPRESAS", "Empresas", 10, false}, {"MINHA_EMPRESA", "Minha Empresa", 40, true}}},
	{Codigo: "ESTOQUE", Nome: "Estoque",
		Descricao: "Materiais, locais e saldo de cada um: entradas, saídas, transferências, contagem e alerta de estoque baixo.",
		Tipo:      Negocio, Licenciavel: true, PrefixoAPI: "/estoque",
		Recursos: []Recurso{{"ESTOQUE", "Estoque", 60, true}}},
	{Codigo: "FINANCEIRO", Nome: "Financeiro",
		Descricao: "Contas a pagar e a receber, caixa e bancos, centros de custo (obras), DRE e resumo do mês.",
		Tipo:      Negocio, Licenciavel: true, IncluidoNoContratoPadrao: true, PrefixoAPI: "/financeiro",
		Recursos: []Recurso{{"FINANCEIRO", "Financeiro", 10, true}}},
	{Codigo: "IDENTIDADE_ACESSO", Nome: "Identidade e Acesso", Descricao: "Usuários, autenticação e acessos.",
		Tipo: Plataforma, Recursos: []Recurso{{"USUARIOS", "Usuários", 30, true}}},
	{Codigo: "ORCAMENTOS", Nome: "Orçamentos",
		Descricao: "Orçamentos para os seus clientes com proposta em PDF, o funil da negociação (Kanban) e o motivo de cada perda; o orçamento ganho vira contrato.",
		Tipo:      Negocio, Licenciavel: true, PrefixoAPI: "/orcamentos",
		Recursos: []Recurso{{"ORCAMENTOS", "Orçamentos", 35, true}}},
	{Codigo: "OPERACAO", Nome: "Operação",
		Descricao: "Console de Operação: erros, desempenho, segurança, backups e deploys da plataforma.",
		Tipo:      Plataforma, PrefixoAPI: "/operacao",
		Recursos: []Recurso{{"OPERACAO", "Operação", 50, false},
			// GESTAO_DO_NEGOCIO: a gestão do ModuLIA (operacao.modul.ia.br), como no Java; hoje, o saldo da Lia das empresas.
			{"GESTAO_DO_NEGOCIO", "Gestão do ModuLIA", 55, false}}},
	{Codigo: "PLATAFORMA", Nome: "Plataforma", Descricao: "Fluxos de onboarding e ciclo de vida das empresas.",
		Tipo: Plataforma},
}

// retirados são os módulos que saíram do catálogo mas ainda podem estar gravados (licenças, planos, acessos dos
// usuários, MODUL_MODULOS_DESLIGADOS): quem valida um código os ignora em vez de recusar. COMERCIAL (dez/2026) virou
// área do operador, em /operacao/comercial (internal/comercial), sem licença nem acesso próprio.
var retirados = []string{"COMERCIAL"}

// Retirado diz se o código (de módulo, ou de acesso <MODULO>_VISUALIZAR / _EDITAR) é de um módulo retirado do
// catálogo. Sem diferença de caixa nem espaços nas pontas.
func Retirado(codigo string) bool {
	codigo = strings.ToUpper(strings.TrimSpace(codigo))
	for _, r := range retirados {
		if codigo == r || codigo == r+"_"+Visualizar || codigo == r+"_"+Editar {
			return true
		}
	}
	return false
}

type recursoDoModulo struct {
	tipo    Tipo
	recurso Recurso
}

var recursos = ordenar()

// ordenar põe os recursos na ordem da matriz: tipo do módulo, ordem, código.
func ordenar() []Recurso {
	var todos []recursoDoModulo
	for _, m := range modulos {
		for _, r := range m.Recursos {
			todos = append(todos, recursoDoModulo{m.Tipo, r})
		}
	}
	sort.SliceStable(todos, func(i, j int) bool {
		a, b := todos[i], todos[j]
		if a.tipo != b.tipo {
			return a.tipo < b.tipo
		}
		if a.recurso.Ordem != b.recurso.Ordem {
			return a.recurso.Ordem < b.recurso.Ordem
		}
		return a.recurso.Codigo < b.recurso.Codigo
	})
	lista := make([]Recurso, len(todos))
	for i, r := range todos {
		lista[i] = r.recurso
	}
	return lista
}

// Recursos na ordem da matriz de acessos.
func Recursos() []Recurso { return append([]Recurso(nil), recursos...) }

// TodosOsAcessos são os acessos de todos os recursos (o operador criado no setup recebe todos).
func TodosOsAcessos() []string {
	var acessos []string
	for _, r := range recursos {
		acessos = append(acessos, r.AcessoVisualizar(), r.AcessoEditar())
	}
	return acessos
}

// AcessosDoAdminDaEmpresa são os que o administrador de uma empresa nova recebe.
func AcessosDoAdminDaEmpresa() []string {
	var acessos []string
	for _, r := range recursos {
		if r.ConcedidoAoAdminDaEmpresa {
			acessos = append(acessos, r.AcessoVisualizar(), r.AcessoEditar())
		}
	}
	return acessos
}

// AcessoValido diz se o código é um acesso conhecido (já normalizado: maiúsculo, sem espaços), de recurso ou de
// tela (ver telas.go).
func AcessoValido(codigo string) bool {
	if _, _, _, ok := AcessoDeTela(codigo); ok {
		return true
	}
	for _, r := range recursos {
		if codigo == r.AcessoVisualizar() || codigo == r.AcessoEditar() {
			return true
		}
	}
	return false
}

// Licenciaveis são os códigos dos módulos que exigem licença, em ordem (o trial do cadastro libera todos).
func Licenciaveis() []string {
	var codigos []string
	for _, m := range modulos {
		if m.Licenciavel {
			codigos = append(codigos, m.Codigo)
		}
	}
	sort.Strings(codigos)
	return codigos
}

// String é o nome do tipo no JSON, como o enum do Java (PLATAFORMA, NEGOCIO).
func (t Tipo) String() string {
	if t == Negocio {
		return "NEGOCIO"
	}
	return "PLATAFORMA"
}

var modulosOrdenados = ordenarModulos()

// ordenarModulos põe os módulos na ordem do catálogo do Java: tipo (PLATAFORMA antes) e código.
func ordenarModulos() []Modulo {
	lista := append([]Modulo(nil), modulos...)
	sort.SliceStable(lista, func(i, j int) bool {
		if lista[i].Tipo != lista[j].Tipo {
			return lista[i].Tipo < lista[j].Tipo
		}
		return lista[i].Codigo < lista[j].Codigo
	})
	return lista
}

// Modulos são todos os módulos do build, ligados ou não, na ordem do catálogo (tipo, código).
func Modulos() []Modulo { return append([]Modulo(nil), modulosOrdenados...) }

// Buscar acha o módulo pelo código (sem diferença de caixa nem espaços nas pontas).
func Buscar(codigo string) (Modulo, bool) {
	codigo = strings.ToUpper(strings.TrimSpace(codigo))
	for _, m := range modulosOrdenados {
		if m.Codigo == codigo {
			return m, true
		}
	}
	return Modulo{}, false
}

// PadraoNoContrato são os códigos dos módulos que entram no contrato quando o setup não diz quais.
func PadraoNoContrato() []string {
	var codigos []string
	for _, m := range modulosOrdenados {
		if m.IncluidoNoContratoPadrao {
			codigos = append(codigos, m.Codigo)
		}
	}
	return codigos
}

// DesligavelPeloOperador diz se o operador pode desligar o módulo: só módulo de NEGÓCIO com rota própria; os de plataforma e o núcleo ficam sempre ligados.
func (m Modulo) DesligavelPeloOperador() bool { return m.Tipo == Negocio && m.PrefixoAPI != "" }

// DoContratoPadrao são os módulos que entram no contrato quando ninguém diz quais (setup, empresa provisionada), em
// ordem alfabética.
func DoContratoPadrao() []string {
	codigos := PadraoNoContrato()
	sort.Strings(codigos)
	return codigos
}

// ModuloDoCaminho é o código do módulo dono do caminho pelo prefixo das rotas (o mais longo; vazio = nenhum), como
// o "modulo" do MDC do Java: vai nos logs da requisição e nas métricas do Console de Operação.
func ModuloDoCaminho(caminho string) string {
	melhor, tamanho := "", 0
	for _, m := range modulos {
		p := m.PrefixoAPI
		if p != "" && len(p) > tamanho && (caminho == p || strings.HasPrefix(caminho, p+"/")) {
			melhor, tamanho = m.Codigo, len(p)
		}
	}
	return melhor
}
