package catalogo

import "strings"

// Acesso por tela (acesso personalizado): dentro de um módulo, o administrador escolhe as telas que a pessoa vê e
// em quais ela mexe. O acesso de tela é <RECURSO>.<TELA>_VISUALIZAR ou _EDITAR (ex.: FINANCEIRO.CONTAS_EDITAR) e
// só estreita o do módulo (FINANCEIRO_VISUALIZAR/_EDITAR continua exigido pelas rotas):
//
//   - sem nenhum acesso de tela do recurso, vale o de hoje: o módulo inteiro;
//   - com algum, a pessoa só usa as telas listadas (EDITAR implica VISUALIZAR).
//
// Cada tela é um item do menu do módulo no front: o código é o caminho em maiúsculas com "_" no lugar de "-"
// (caminho "caixa-e-bancos" → CAIXA_E_BANCOS), que o front usa para esconder abas e proteger rotas sem pedir o
// catálogo. As rotas da API de cada tela ficam aqui, num lugar só, para não mexer nos arquivos de rotas dos módulos.

// Tela de um módulo, com as rotas da API que são dela.
type Tela struct {
	Codigo string
	Rotulo string
	// Caminho do item de menu no front (relativo à rota do módulo).
	Caminho string
	// Rotas da tela: prefixos dos caminhos da API, relativos ao PrefixoAPI do módulo ("" = a raiz do módulo;
	// "{}" vale um segmento qualquer). O prefixo mais longo que casa decide a tela.
	Rotas []string
	// Usa: leituras (GET) de outras telas de que esta precisa, casadas por inteiro (ex.: a lista de categorias no
	// formulário de contas).
	Usa []string
}

// TelasDoRecurso são as telas de cada recurso com acesso personalizado. Rota da API fora de todas as telas do
// módulo (rota nova, ainda não mapeada) pede, de quem tem acesso personalizado, alguma tela com a mesma operação.
var telasDoRecurso = map[string][]Tela{
	"FINANCEIRO": {
		{Codigo: "RESUMO", Rotulo: "Resumo", Caminho: "resumo",
			Rotas: []string{"/contas/fluxo-de-caixa", "/contas/por-categoria"},
			Usa:   []string{"/contas", "/centros-de-custo"}},
		{Codigo: "CONTAS", Rotulo: "Contas", Caminho: "contas",
			Rotas: []string{"/contas", "/contas-recorrentes"},
			Usa:   []string{"/categorias", "/centros-de-custo", "/contas-bancarias", "/fornecedores-e-clientes"}},
		{Codigo: "CAIXA_E_BANCOS", Rotulo: "Caixa e bancos", Caminho: "caixa-e-bancos",
			Rotas: []string{"/contas-bancarias", "/transferencias"},
			Usa:   []string{"/categorias"}},
		{Codigo: "CENTROS_DE_CUSTO", Rotulo: "Centros de custo", Caminho: "centros-de-custo",
			Rotas: []string{"/centros-de-custo"},
			Usa:   []string{"/categorias", "/contas"}},
		{Codigo: "FORNECEDORES_E_CLIENTES", Rotulo: "Fornecedores e clientes", Caminho: "fornecedores-e-clientes",
			Rotas: []string{"/fornecedores-e-clientes"}},
		{Codigo: "CATEGORIAS", Rotulo: "Categorias", Caminho: "categorias", Rotas: []string{"/categorias"}},
	},
	"ESTOQUE": {
		{Codigo: "MATERIAIS", Rotulo: "Materiais", Caminho: "materiais", Rotas: []string{"/materiais"},
			Usa: []string{"/saldos", "/locais"}},
		{Codigo: "SALDOS", Rotulo: "Saldos", Caminho: "saldos", Rotas: []string{"/saldos"},
			Usa: []string{"/materiais", "/materiais/{}", "/locais", "/locais/{}"}},
		{Codigo: "MOVIMENTACOES", Rotulo: "Movimentações", Caminho: "movimentacoes",
			Rotas: []string{"/movimentos", "/consumo"},
			Usa:   []string{"/materiais", "/materiais/{}", "/locais", "/locais/{}", "/saldos"}},
		{Codigo: "INVENTARIO", Rotulo: "Inventário", Caminho: "inventario", Rotas: []string{"/inventarios"},
			Usa: []string{"/materiais", "/locais", "/saldos"}},
		{Codigo: "LOCAIS", Rotulo: "Locais", Caminho: "locais", Rotas: []string{"/locais"}},
	},
	"CONTRATOS": {
		{Codigo: "CONTRATOS", Rotulo: "Contratos", Caminho: "contratos", Rotas: []string{""}},
		{Codigo: "VISAO_GERAL", Rotulo: "Visão geral", Caminho: "visao-geral", Rotas: []string{"/visao-geral"}},
	},
	"COMPRAS": {
		{Codigo: "PEDIDOS", Rotulo: "Pedidos", Caminho: "pedidos", Rotas: []string{"/pedidos", "/resumo"},
			Usa: []string{"/fornecedores"}},
		{Codigo: "COTACOES", Rotulo: "Cotações", Caminho: "cotacoes", Rotas: []string{"/cotacoes"},
			Usa: []string{"/fornecedores"}},
	},
	// Orçamentos: vale quando o módulo estiver no catálogo (até lá, nenhum caminho da API cai nele).
	"ORCAMENTOS": {
		{Codigo: "FUNIL", Rotulo: "Funil", Caminho: "funil", Rotas: []string{""},
			Usa: []string{"/modelo"}},
		{Codigo: "RESULTADOS", Rotulo: "Ganhos e perdas", Caminho: "resultados", Rotas: []string{"/resultados"},
			Usa: []string{"", "/responsaveis"}},
		{Codigo: "MODELO", Rotulo: "Modelo", Caminho: "modelo", Rotas: []string{"/modelo"}},
	},
}

// livresDoRecurso são as rotas que nunca dependem da tela (só do acesso ao módulo): escolhas da pessoa sobre ela
// mesma.
var livresDoRecurso = map[string][]string{
	"FINANCEIRO": {"/avisos/meu"},
}

// TelasDoRecurso devolve as telas do recurso (nil = sem acesso personalizado).
func TelasDoRecurso(recurso string) []Tela { return append([]Tela(nil), telasDoRecurso[recurso]...) }

// AcessoVisualizar da tela no recurso (ex.: FINANCEIRO.CONTAS_VISUALIZAR).
func (t Tela) AcessoVisualizar(recurso string) string {
	return recurso + "." + t.Codigo + "_" + Visualizar
}

// AcessoEditar da tela no recurso (ex.: FINANCEIRO.CONTAS_EDITAR).
func (t Tela) AcessoEditar(recurso string) string { return recurso + "." + t.Codigo + "_" + Editar }

// AcessoDeTela separa um acesso de tela (FINANCEIRO.CONTAS_EDITAR → FINANCEIRO, CONTAS, EDITAR). ok = é de uma tela
// conhecida.
func AcessoDeTela(acesso string) (recurso, tela, operacao string, ok bool) {
	recurso, resto, temPonto := strings.Cut(acesso, ".")
	if !temPonto {
		return "", "", "", false
	}
	for _, op := range []string{Visualizar, Editar} {
		if t, achou := strings.CutSuffix(resto, "_"+op); achou {
			tela, operacao = t, op
			break
		}
	}
	for _, t := range telasDoRecurso[recurso] {
		if t.Codigo == tela && operacao != "" && recursoExiste(recurso) {
			return recurso, tela, operacao, true
		}
	}
	return "", "", "", false
}

func recursoExiste(codigo string) bool {
	for _, r := range recursos {
		if r.Codigo == codigo {
			return true
		}
	}
	return false
}

// Personalizado diz se os acessos têm algum de tela do recurso (então valem só as telas listadas).
func Personalizado(acessos map[string]bool, recurso string) bool {
	prefixo := recurso + "."
	for a, tem := range acessos {
		if tem && strings.HasPrefix(a, prefixo) {
			return true
		}
	}
	return false
}

// recursoDoModuloDoCaminho acha o módulo dono do caminho e o recurso dele com telas.
func recursoDoModuloDoCaminho(caminho string) (recurso, resto string, ok bool) {
	codigo := ModuloDoCaminho(caminho)
	if codigo == "" {
		return "", "", false
	}
	m, _ := Buscar(codigo)
	for _, r := range m.Recursos {
		if len(telasDoRecurso[r.Codigo]) > 0 {
			return r.Codigo, strings.TrimPrefix(caminho, m.PrefixoAPI), true
		}
	}
	return "", "", false
}

// segmentos de um caminho ("" = nenhum).
func segmentos(caminho string) []string {
	caminho = strings.Trim(caminho, "/")
	if caminho == "" {
		return nil
	}
	return strings.Split(caminho, "/")
}

// casa diz se o padrão casa com o começo do caminho (prefixo) ou com o caminho inteiro.
func casa(padrao, caminho []string, inteiro bool) bool {
	if len(padrao) > len(caminho) || (inteiro && len(padrao) != len(caminho)) {
		return false
	}
	for i, p := range padrao {
		if p != "{}" && p != caminho[i] {
			return false
		}
	}
	return true
}

// PodeUsarRota decide a rota para quem tem acesso personalizado no módulo dela. Fora de módulo com telas ou sem
// acesso personalizado: true (vale só o acesso do módulo, que a rota confere). leitura = GET/HEAD.
func PodeUsarRota(acessos map[string]bool, caminho string, leitura bool) bool {
	recurso, resto, ok := recursoDoModuloDoCaminho(caminho)
	if !ok || !Personalizado(acessos, recurso) {
		return true
	}
	partes := segmentos(resto)
	for _, livre := range livresDoRecurso[recurso] {
		if casa(segmentos(livre), partes, true) {
			return true
		}
	}
	pode := func(t Tela) bool {
		if leitura {
			return acessos[t.AcessoVisualizar(recurso)] || acessos[t.AcessoEditar(recurso)]
		}
		return acessos[t.AcessoEditar(recurso)]
	}
	telas := telasDoRecurso[recurso]
	var dona *Tela
	maior := -1
	for i, t := range telas {
		for _, r := range t.Rotas {
			if p := segmentos(r); len(p) > maior && casa(p, partes, false) {
				dona, maior = &telas[i], len(p)
			}
		}
	}
	if dona != nil && pode(*dona) {
		return true
	}
	if leitura {
		for _, t := range telas {
			if !pode(t) {
				continue
			}
			for _, u := range t.Usa {
				if casa(segmentos(u), partes, true) {
					return true
				}
			}
		}
	}
	if dona != nil {
		return false
	}
	// Rota ainda sem tela: basta alguma tela com a mesma operação.
	for _, t := range telas {
		if pode(t) {
			return true
		}
	}
	return false
}
