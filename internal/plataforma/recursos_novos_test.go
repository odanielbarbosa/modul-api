package plataforma

import (
	"slices"
	"testing"
)

// tirarAcessos grava o usuário sem os acessos dados (como se ele fosse de antes do recurso).
func (a *ambiente) tirarAcessos(email string, tirar ...string) {
	a.t.Helper()
	u, existe, err := a.m.usuarios.buscarPorEmail(a.t.Context(), email)
	if err != nil || !existe {
		a.t.Fatalf("usuário %s: %v", email, err)
	}
	depois := u
	depois.Acessos = slices.DeleteFunc(slices.Clone(u.Acessos), func(x string) bool { return slices.Contains(tirar, x) })
	if _, err := a.m.salvarUsuario(a.t.Context(), u, depois); err != nil {
		a.t.Fatal(err)
	}
}

func (a *ambiente) acessosDe(email string) []string {
	a.t.Helper()
	u, _, err := a.m.usuarios.buscarPorEmail(a.t.Context(), email)
	if err != nil {
		a.t.Fatal(err)
	}
	return u.Acessos
}

func (a *ambiente) distribuir() int {
	a.t.Helper()
	n, err := a.m.DistribuirRecursosNovos(a.t.Context())
	if err != nil {
		a.t.Fatal(err)
	}
	return n
}

var dosModulosNovos = []string{"ORCAMENTOS_VISUALIZAR", "ORCAMENTOS_EDITAR", "COMPRAS_VISUALIZAR", "COMPRAS_EDITAR"}

// Orçamentos e Compras chegaram depois das contas: o operador e quem administra os usuários da empresa os recebem
// na subida; quem não administra, não; e o que foi tirado de propósito (antes ou depois) não volta.
func TestDistribuirRecursosNovos(t *testing.T) {
	a, _, ana, _ := duasEmpresas(t)
	a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia",
		"acessos":["FINANCEIRO_EDITAR"]}`)
	// As contas de antes: sem os recursos novos; a Ana ainda perdeu o Estoque de propósito.
	a.tirarAcessos("op@modul.com.br", dosModulosNovos...)
	a.tirarAcessos("ana@gmail.com", append([]string{"ESTOQUE_VISUALIZAR", "ESTOQUE_EDITAR"}, dosModulosNovos...)...)
	a.tirarAcessos("beto@gmail.com", dosModulosNovos...)

	if n := a.distribuir(); n != 3 {
		t.Fatalf("cadastros acertados: %d, quer 3 (operador, Ana, Beto)", n)
	}
	for _, email := range []string{"op@modul.com.br", "ana@gmail.com", "beto@gmail.com"} {
		acessos := a.acessosDe(email)
		for _, x := range dosModulosNovos {
			if !slices.Contains(acessos, x) {
				t.Fatalf("%s sem %s: %v", email, x, acessos)
			}
		}
	}
	if slices.Contains(a.acessosDe("ana@gmail.com"), "ESTOQUE_EDITAR") {
		t.Fatal("o Estoque tirado de propósito voltou")
	}
	if acessos := a.acessosDe("bia@alfa.com"); slices.Contains(acessos, "ORCAMENTOS_EDITAR") {
		t.Fatalf("a Bia não administra usuários e recebeu Orçamentos: %v", acessos)
	}

	// Já distribuídos: tirar de novo não volta no próximo deploy.
	a.tirarAcessos("beto@gmail.com", "COMPRAS_EDITAR")
	if n := a.distribuir(); n != 0 {
		t.Fatalf("segunda subida mexeu em %d cadastros", n)
	}
	if slices.Contains(a.acessosDe("beto@gmail.com"), "COMPRAS_EDITAR") {
		t.Fatal("o Compras tirado do Beto voltou")
	}
}
