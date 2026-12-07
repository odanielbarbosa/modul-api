package internal_test

// Teste de arquitetura: as regras que protegem o isolamento entre empresas e as fronteiras entre módulos. Lê o
// código-fonte (go/parser), não precisa de nada rodando.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulo = "github.com/odanielbarbosa/modul-api/internal/"

type arquivo struct {
	caminho string // relativo a internal/, com "/"
	ast     *ast.File
}

func arquivos(t *testing.T) []arquivo {
	t.Helper()
	var lista []arquivo
	conjunto := token.NewFileSet()
	err := filepath.WalkDir(".", func(caminho string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(caminho, ".go") {
			return err
		}
		f, err := parser.ParseFile(conjunto, caminho, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		lista = append(lista, arquivo{caminho: filepath.ToSlash(caminho), ast: f})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(lista) == 0 {
		t.Fatal("nenhum arquivo lido")
	}
	return lista
}

func teste(a arquivo) bool { return strings.HasSuffix(a.caminho, "_test.go") }

// O texto "EMPRESA#" só existe no arquivo das chaves: toda chave de dado de cliente nasce do dynamo.DaEmpresa, que
// exige a empresa da requisição. É o que substitui o RLS.
func TestPrefixoDaEmpresaSoNoArquivoDasChaves(t *testing.T) {
	for _, a := range arquivos(t) {
		if a.caminho == "comum/dynamo/chave.go" || teste(a) {
			continue
		}
		ast.Inspect(a.ast, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if v, _ := strconv.Unquote(lit.Value); strings.Contains(v, "EMPRESA#") {
					t.Errorf("%s: chave de empresa montada à mão (%s); use dynamo.DaEmpresa", a.caminho, lit.Value)
				}
			}
			return true
		})
	}
}

// A empresa do token só nasce no pacote auth, e a do cadastro só no módulo plataforma. Ninguém fabrica um tenant com
// um id do corpo da requisição.
func TestEmpresaDoTokenSoNoAuth(t *testing.T) {
	donos := map[string]string{"DoToken": "comum/auth/", "DoCadastro": "plataforma/"}
	for _, a := range arquivos(t) {
		if strings.HasPrefix(a.caminho, "comum/tenant/") {
			continue
		}
		ast.Inspect(a.ast, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				dono, vigiado := donos[sel.Sel.Name]
				if id, ok := sel.X.(*ast.Ident); vigiado && ok && id.Name == "tenant" && !strings.HasPrefix(a.caminho, dono) {
					t.Errorf("%s: tenant.%s fora de %s", a.caminho, sel.Sel.Name, dono)
				}
			}
			return true
		})
	}
}

// Fronteira entre módulos: internal/<modulo>/... só importa de outro módulo o pacote api dele
// (internal/<outro>/api). O comum é de todos; o comum não importa módulo nenhum.
func TestFronteiraEntreModulos(t *testing.T) {
	for _, a := range arquivos(t) {
		dono, _, _ := strings.Cut(a.caminho, "/")
		if !strings.Contains(a.caminho, "/") {
			continue // arquivos soltos em internal/ (este teste)
		}
		for _, imp := range a.ast.Imports {
			caminho, _ := strconv.Unquote(imp.Path.Value)
			resto, interno := strings.CutPrefix(caminho, modulo)
			if !interno {
				continue
			}
			alvo, sub, _ := strings.Cut(resto, "/")
			switch {
			case alvo == dono || alvo == "comum":
				continue
			case dono == "comum":
				t.Errorf("%s: o comum não pode importar o módulo %s", a.caminho, alvo)
			case dono == "app":
				continue // a montagem conhece todos os módulos
			case alvo == "app" && strings.HasSuffix(a.caminho, "_test.go"):
				continue // o teste de um módulo monta a API inteira, como o main
			case sub != "api":
				t.Errorf("%s: importa %s; de outro módulo só o pacote api", a.caminho, caminho)
			}
		}
	}
}

// Nenhum código lê a hora direto: tudo pelo relogio.Relogio, para os testes controlarem o tempo.
func TestHoraSoPeloRelogio(t *testing.T) {
	for _, a := range arquivos(t) {
		if teste(a) || strings.HasPrefix(a.caminho, "comum/relogio/") {
			continue
		}
		ast.Inspect(a.ast, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "Now" {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" && !permitidoMedirDuracao(a.caminho) {
					t.Errorf("%s: time.Now fora do relogio", a.caminho)
				}
			}
			return true
		})
	}
}

// O log de acesso mede a duração com o relógio do sistema (não é regra de negócio).
func permitidoMedirDuracao(caminho string) bool { return caminho == "comum/web/middleware.go" }
