package contratos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivostest"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

func (a *ambiente) enviar(token, caminho, nome string, conteudo []byte) *httptest.ResponseRecorder {
	a.t.Helper()
	var corpo bytes.Buffer
	w := multipart.NewWriter(&corpo)
	if conteudo != nil {
		parte, _ := w.CreateFormFile("arquivo", nome)
		_, _ = parte.Write(conteudo)
	}
	_ = w.Close()
	req := httptest.NewRequest("POST", raiz+caminho, &corpo)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

var pdf = []byte("%PDF-1.4\n1 0 obj << >> endobj\ntrailer << >>\n%%EOF\n")

func hexSha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func TestAnexos(t *testing.T) {
	arqs := arquivostest.Cliente(t)
	a := montar(t, arqs)
	c := a.criar(a.a, corpoCompleto)
	caminho := "/" + c.ID + "/anexos"

	rec := a.enviar(a.a, caminho, `C:\docs\contrato "assinado".pdf`, pdf)
	if rec.Code != 201 {
		t.Fatalf("anexar: %d %s", rec.Code, rec.Body.String())
	}
	id := uuidNoTexto.FindString(rec.Body.String())
	esperado := `{"id":"` + id + `","nomeArquivo":"contrato assinado.pdf","tamanho":` + strconv.Itoa(len(pdf)) + `,` +
		`"sha256":"` + hexSha(pdf) + `","criadoEm":"2026-12-07T12:00:00Z"}`
	if corpo(rec) != esperado || rec.Header().Get("Location") != raiz+caminho+"/"+id {
		t.Fatalf("anexo:\n%s\n%s", corpo(rec), rec.Header().Get("Location"))
	}
	if got := corpo(a.ok(200, a.leitor, "GET", caminho, "", nil)); got != "["+esperado+"]" {
		t.Fatalf("lista: %s", got)
	}
	rec = a.ok(200, a.leitor, "GET", caminho+"/"+id, "", nil)
	if !bytes.Equal(rec.Body.Bytes(), pdf) || rec.Header().Get("Content-Type") != "application/pdf" ||
		rec.Header().Get("Content-Disposition") != "attachment; filename*=UTF-8''contrato%20assinado.pdf" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Content-Length") != strconv.Itoa(len(pdf)) {
		t.Fatalf("baixar: %v", rec.Header())
	}

	for _, caso := range []struct {
		nome     string
		conteudo []byte
		mensagem string
	}{
		{"vazio.pdf", []byte{}, "O arquivo está vazio."},
		{"sem-arquivo", nil, "O arquivo está vazio."},
		{"foto.pdf", []byte("\x89PNG\r\n\x1a\nxxxx"), "Só arquivos PDF podem ser anexados."},
		{"cortado.pdf", []byte("%PDF-1.4\n" + strings.Repeat("x", 3000)), "Só arquivos PDF podem ser anexados."},
	} {
		rec := a.enviar(a.a, caminho, caso.nome, caso.conteudo)
		if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"codigo":"CONTRATOS.ANEXO_INVALIDO"`) ||
			!strings.Contains(rec.Body.String(), caso.mensagem) {
			t.Errorf("%s: %d %s", caso.nome, rec.Code, rec.Body.String())
		}
	}
	grande := append(append([]byte("%PDF-"), bytes.Repeat([]byte("x"), tamanhoMaximoDoAnexo)...), []byte("%%EOF")...)
	rec = a.enviar(a.a, caminho, "grande.pdf", grande)
	if rec.Code != 413 || corpo(rec) != `{"type":"about:blank","title":"Grande demais","status":413,`+
		`"detail":"O arquivo ou a requisição passa do tamanho máximo.","instance":"`+raiz+caminho+`","codigo":"COMUM.GRANDE_DEMAIS"}` {
		t.Fatalf("grande: %d %s", rec.Code, rec.Body.String())
	}

	// isolamento: a outra empresa não vê nem apaga
	if rec := a.enviar(a.b, caminho, "x.pdf", pdf); rec.Code != 404 || !strings.Contains(rec.Body.String(), "CONTRATOS.CONTRATO_NAO_ENCONTRADO") {
		t.Fatalf("B anexa: %d", rec.Code)
	}
	a.erro(404, "CONTRATOS.CONTRATO_NAO_ENCONTRADO", a.b, "GET", caminho, "")
	a.erro(404, "CONTRATOS.ANEXO_NAO_ENCONTRADO", a.b, "GET", caminho+"/"+id, "")
	a.erro(404, "CONTRATOS.ANEXO_NAO_ENCONTRADO", a.b, "DELETE", caminho+"/"+id, "")
	a.erro(404, "CONTRATOS.ANEXO_NAO_ENCONTRADO", a.a, "GET", "/"+uuid.NewString()+"/anexos/"+id, "")

	// limite de 20
	e := tenant.DaRotina(a.empresaA)
	_, err := a.m.c.API.UpdateItem(context.Background(), &dynamodb.UpdateItemInput{
		TableName: aws.String(a.m.tabela), Key: a.m.chave(e, skQuantidadeDeAnexos(c.ID)),
		UpdateExpression:          aws.String("SET quantidade = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":v": n(20)},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = a.enviar(a.a, caminho, "x.pdf", pdf)
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), `"detail":"O contrato já tem 20 anexos; exclua algum antes."`) {
		t.Fatalf("limite: %d %s", rec.Code, rec.Body.String())
	}

	// excluir o anexo; depois excluir o contrato leva os anexos e os arquivos junto
	a.ok(204, a.a, "DELETE", caminho+"/"+id, "", nil)
	var criou, excluiu registroLido
	for _, r := range a.trilha.registros(t) {
		if r.Entidade == "anexo" && r.EntidadeID == id {
			if r.Acao == "CRIOU" {
				criou = r
			} else {
				excluiu = r
			}
		}
	}
	if criou.valor("nomeArquivo") != "<nil> → contrato assinado.pdf" || criou.valor("contratoId") != "<nil> → "+c.ID ||
		excluiu.Acao != "EXCLUIU" || excluiu.valor("sha256") != hexSha(pdf)+" → <nil>" || excluiu.UsuarioID != a.usuarioA {
		t.Fatalf("trilha do anexo: %+v %+v", criou, excluiu)
	}
	if p := a.erro(404, "CONTRATOS.ANEXO_NAO_ENCONTRADO", a.a, "GET", caminho+"/"+id, ""); p.Detail != "Anexo "+id+" não existe." {
		t.Fatalf("anexo excluído: %q", p.Detail)
	}
	if _, err := arqs.Abrir(context.Background(), e, pastaDosArquivos, id); !errors.Is(err, arquivos.ErrNaoExiste) {
		t.Fatalf("arquivo ficou: %v", err)
	}
	rec = a.enviar(a.a, caminho, "", pdf)
	outro := uuidNoTexto.FindString(rec.Body.String())
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"nomeArquivo":"contrato.pdf"`) {
		t.Fatalf("anexo sem nome: %d %s", rec.Code, rec.Body.String())
	}
	a.ok(204, a.a, "DELETE", "/"+c.ID, "", nil)
	if _, err := arqs.Abrir(context.Background(), e, pastaDosArquivos, outro); !errors.Is(err, arquivos.ErrNaoExiste) {
		t.Fatalf("arquivo do contrato excluído ficou: %v", err)
	}
	if itens, _ := a.m.doTipo(context.Background(), e, "AN", false); len(itens) != 0 {
		t.Fatalf("sobrou item de anexo: %d", len(itens))
	}

	// exclusão da empresa: apaga tudo, em lotes, e os PDFs
	c2 := a.criar(a.a, corpoCompleto)
	a.ok(200, a.a, "POST", "/"+c2.ID+"/aditivos", `{"descricao":"x"}`, nil)
	rec = a.enviar(a.a, "/"+c2.ID+"/anexos", "a.pdf", pdf)
	ultimo := uuidNoTexto.FindString(rec.Body.String())
	total := 0
	for {
		apagados, err := a.m.LimparEmpresa(context.Background(), e, 2)
		if err != nil {
			t.Fatal(err)
		}
		if apagados == 0 {
			break
		}
		total += apagados
	}
	if total < 5 {
		t.Fatalf("limpeza apagou %d", total)
	}
	if lista, _ := a.m.todosOsContratos(context.Background(), e); len(lista) != 0 {
		t.Fatalf("sobrou contrato: %d", len(lista))
	}
	if _, err := arqs.Abrir(context.Background(), e, pastaDosArquivos, ultimo); !errors.Is(err, arquivos.ErrNaoExiste) {
		t.Fatalf("PDF ficou: %v", err)
	}
}

func TestNomeLimpo(t *testing.T) {
	for original, esperado := range map[string]string{
		"contrato.pdf":           "contrato.pdf",
		"/tmp/a/b.PDF":           "b.PDF",
		`C:\x\"c".pdf`:           "c.pdf",
		".pdf":                   "contrato.pdf",
		"  ":                     "contrato.pdf",
		"proposta":               "proposta.pdf",
		strings.Repeat("a", 300): strings.Repeat("a", 251) + ".pdf",
	} {
		if got := nomeLimpo(original); got != esperado {
			t.Errorf("nomeLimpo(%q) = %q, esperava %q", original, got, esperado)
		}
	}
}
