package plataforma

import (
	"bytes"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivostest"
)

var (
	pngDeTeste  = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 100)...)
	webpDeTeste = append([]byte("RIFF\x10\x00\x00\x00WEBPVP8 "), bytes.Repeat([]byte{2}, 50)...)
)

// pedidoDoLogo monta o PUT multipart com a parte "arquivo".
func pedidoDoLogo(empresa, token string, conteudo []byte) pedido {
	var corpo bytes.Buffer
	w := multipart.NewWriter(&corpo)
	parte, _ := w.CreateFormFile("arquivo", "logo.png")
	_, _ = parte.Write(conteudo)
	_ = w.Close()
	return pedido{metodo: "PUT", caminho: "/empresas/" + empresa + "/logo", corpo: corpo.String(), token: token,
		cabecalhos: map[string]string{"Content-Type": w.FormDataContentType()}}
}

func TestLogoDaEmpresa(t *testing.T) {
	a, _, ana, beto := duasEmpresas(t)
	a.m.arquivos = arquivostest.Cliente(t)

	// sem logo: 404 e logoAtualizadoEm null
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/minha-empresa/logo", token: ana.Token}); rec.Code != 404 ||
		codigo(t, rec) != "EMPRESA.LOGO_NAO_ENCONTRADO" {
		t.Fatalf("sem logo: %d %s", rec.Code, rec.Body.String())
	}
	rec := a.chamar(pedidoDoLogo(ana.EmpresaID, ana.Token, pngDeTeste))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"logoAtualizadoEm":null`) {
		t.Fatalf("enviar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas/" + ana.EmpresaID, token: ana.Token}); !strings.Contains(
		rec.Body.String(), `"logoAtualizadoEm":"2026-12-07T12:00:00Z"`) {
		t.Fatalf("empresa com logo: %s", rec.Body.String())
	}
	rec = a.chamar(pedido{metodo: "GET", caminho: "/minha-empresa/logo", token: ana.Token})
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rec.Body.Bytes(), pngDeTeste) {
		t.Fatalf("ler: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}

	// qualquer membro lê o logo da própria empresa, mas só quem tem MINHA_EMPRESA_EDITAR troca
	a.criarUsuarioPelaAPI(ana.Token, `{"nome":"Bia","email":"bia@alfa.com","senha":"senha-da-bia","acessos":["FINANCEIRO_VISUALIZAR"]}`)
	bia, _ := a.entrar("bia@alfa.com", "senha-da-bia")
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/minha-empresa/logo", token: bia.Token}); rec.Code != 200 {
		t.Fatalf("membro lê: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedidoDoLogo(ana.EmpresaID, bia.Token, pngDeTeste)); rec.Code != 403 {
		t.Fatalf("membro troca: %d %s", rec.Code, rec.Body.String())
	}

	// isolamento: a Beta não tem logo e não mexe no da Alfa
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/minha-empresa/logo", token: beto.Token}); rec.Code != 404 {
		t.Fatalf("logo da outra: %d %s", rec.Code, rec.Body.String())
	}
	for _, p := range []pedido{
		pedidoDoLogo(ana.EmpresaID, beto.Token, webpDeTeste),
		{metodo: "DELETE", caminho: "/empresas/" + ana.EmpresaID + "/logo", token: beto.Token},
	} {
		if rec := a.chamar(p); rec.Code != 403 || codigo(t, rec) != "EMPRESA.ACESSO_NEGADO" {
			t.Fatalf("%s de outra: %d %s", p.metodo, rec.Code, rec.Body.String())
		}
	}

	// tipo e tamanho
	for nome, c := range map[string][]byte{
		"texto":  []byte("não sou imagem"),
		"vazio":  {},
		"grande": append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, tamanhoMaximoDoLogo)...),
	} {
		esperado := "EMPRESA.LOGO_INVALIDO"
		if nome == "grande" {
			esperado = "EMPRESA.LOGO_GRANDE_DEMAIS"
		}
		if rec := a.chamar(pedidoDoLogo(ana.EmpresaID, ana.Token, c)); rec.Code != 422 || codigo(t, rec) != esperado {
			t.Fatalf("%s: %d %s", nome, rec.Code, rec.Body.String())
		}
	}

	// trocar por WebP e remover
	if rec := a.chamar(pedidoDoLogo(ana.EmpresaID, ana.Token, webpDeTeste)); rec.Code != 200 {
		t.Fatalf("trocar: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/minha-empresa/logo", token: ana.Token}); rec.Header().Get("Content-Type") != "image/webp" {
		t.Fatalf("trocado: %q", rec.Header().Get("Content-Type"))
	}
	if rec := a.chamar(pedido{metodo: "DELETE", caminho: "/empresas/" + ana.EmpresaID + "/logo", token: ana.Token}); rec.Code != 204 {
		t.Fatalf("remover: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/minha-empresa/logo", token: ana.Token}); rec.Code != 404 {
		t.Fatalf("removido: %d", rec.Code)
	}
	if rec := a.chamar(pedido{metodo: "GET", caminho: "/empresas/" + ana.EmpresaID, token: ana.Token}); !strings.Contains(
		rec.Body.String(), `"logoAtualizadoEm":null`) {
		t.Fatalf("empresa sem logo: %s", rec.Body.String())
	}
	// remover de novo: 204, nada muda
	if rec := a.chamar(pedido{metodo: "DELETE", caminho: "/empresas/" + ana.EmpresaID + "/logo", token: ana.Token}); rec.Code != 204 {
		t.Fatalf("remover sem logo: %d", rec.Code)
	}
}
