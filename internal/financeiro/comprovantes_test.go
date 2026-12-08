package financeiro

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivostest"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

func updateDeTeste(m *Modulo, e tenant.EmpresaID, sk string) *dynamodb.UpdateItemInput {
	return &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: m.chave(e, sk),
		UpdateExpression:          aws.String("SET despesasPendentes = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":v": n(99_900)},
	}
}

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

var png = []byte("\x89PNG\r\n\x1a\n" + "resto-da-imagem")

func TestComprovantes(t *testing.T) {
	a := montar(t, arquivostest.Cliente(t))
	l := a.lancar(a.a, `{"tipo":"DESPESA","valor":1,"descricao":"x","categoria":"c","dataVencimento":"2026-12-10"}`)
	caminho := "/lancamentos/" + l.ID + "/comprovantes"

	rec := a.enviar(a.a, caminho, `C:\fotos\nota "fiscal".PNG`, png)
	if rec.Code != 201 {
		t.Fatalf("anexar: %d %s", rec.Code, rec.Body.String())
	}
	id := uuidNoTexto.FindString(rec.Body.String())
	esperado := `{"id":"` + id + `","nomeArquivo":"nota fiscal.PNG","tipoConteudo":"image/png","tamanho":23,` +
		`"sha256":"` + hexSha(png) + `","criadoEm":"2026-12-07T12:00:00Z"}`
	if corpo(rec) != esperado || rec.Header().Get("Location") != raiz+caminho+"/"+id {
		t.Fatalf("anexar:\n%s\n%s", rec.Body.String(), esperado)
	}
	if rec := a.enviar(a.a, caminho, "a.pdf", []byte("texto")); rec.Code != 422 || !strings.Contains(rec.Body.String(), "Anexe um PDF ou uma foto") {
		t.Fatalf("formato: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.enviar(a.a, caminho, "", nil); rec.Code != 422 || !strings.Contains(rec.Body.String(), "O arquivo está vazio.") {
		t.Fatalf("vazio: %d %s", rec.Code, rec.Body.String())
	}
	if rec := a.enviar(a.a, caminho, "grande.pdf", append([]byte("%PDF-"), make([]byte, 10<<20)...)); rec.Code != 413 {
		t.Fatalf("grande: %d %s", rec.Code, rec.Body.String())
	}

	var lista []comID
	a.ok(200, a.a, "GET", caminho, "", &lista)
	var l2 lanc
	a.ok(200, a.a, "POST", "/lancamentos/"+l.ID+"/pagar", "", &l2)
	if len(lista) != 1 || lista[0].ID != id || l2.QuantidadeDeAnexos != 1 {
		t.Fatalf("lista: %+v %+v", lista, l2)
	}

	baixado := a.chamar(a.a, "GET", caminho+"/"+id, "")
	if baixado.Code != 200 || !bytes.Equal(baixado.Body.Bytes(), png) ||
		baixado.Header().Get("Content-Type") != "image/png" || baixado.Header().Get("Content-Length") != "23" ||
		baixado.Header().Get("Content-Disposition") != "attachment; filename*=UTF-8''nota%20fiscal.PNG" ||
		baixado.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("baixar: %d %v", baixado.Code, baixado.Header())
	}
	// outra empresa não vê nem apaga
	a.erro(404, "GESTAO_FINANCEIRA.LANCAMENTO_NAO_ENCONTRADO", a.b, "POST", caminho, "")
	if rec := a.enviar(a.b, caminho, "a.png", png); rec.Code != 404 {
		t.Fatalf("anexar na outra empresa: %d", rec.Code)
	}
	a.erro(404, "GESTAO_FINANCEIRA.ANEXO_NAO_ENCONTRADO", a.b, "GET", caminho+"/"+id, "")

	for range 9 {
		if rec := a.enviar(a.a, caminho, "x.png", png); rec.Code != 201 {
			t.Fatalf("anexar: %d", rec.Code)
		}
	}
	if rec := a.enviar(a.a, caminho, "x.png", png); rec.Code != 422 || !strings.Contains(rec.Body.String(), "LIMITE_DE_ANEXOS") {
		t.Fatalf("limite: %d %s", rec.Code, rec.Body.String())
	}
	a.ok(204, a.a, "DELETE", caminho+"/"+id, "", nil)
	// trilha: 10 anexos criados (o 11º, recusado pelo limite, não grava) e o excluído
	if n := len(a.trilha.de(entAnexo, "")); n != 11 {
		t.Fatalf("registros dos anexos: %d", n)
	}
	criou := a.trilha.uma(entAnexo, id, auditoriaapi.Criou)
	exigirAlteracao(t, criou, "nomeArquivo", "<nil>", "nota fiscal.PNG")
	exigirAlteracao(t, criou, "lancamentoId", "<nil>", l.ID)
	exigirAlteracao(t, a.trilha.uma(entAnexo, id, auditoriaapi.Excluiu), "tamanho", "23", "<nil>")
	a.erro(404, "GESTAO_FINANCEIRA.ANEXO_NAO_ENCONTRADO", a.a, "GET", caminho+"/"+id, "")
	a.erro(404, "GESTAO_FINANCEIRA.ANEXO_NAO_ENCONTRADO", a.a, "DELETE", caminho+"/"+uuid.NewString(), "")
	if rec := a.enviar(a.a, caminho, "x.png", png); rec.Code != 201 {
		t.Fatalf("depois de excluir cabe mais um: %d", rec.Code)
	}
}

func TestNomeLimpo(t *testing.T) {
	casos := map[string]string{
		"":                       "comprovante.jpg",
		".jpg":                   "comprovante.jpg",
		"foto.jpeg":              "foto.jpeg",
		"../../etc/passwd":       "passwd.jpg",
		"nota\x00\x1f.JPG":       "nota.JPG",
		strings.Repeat("a", 300): strings.Repeat("a", 251) + ".jpg",
	}
	for original, esperado := range casos {
		if got := nomeLimpo(original, formatoJPEG); got != esperado {
			t.Errorf("nomeLimpo(%q) = %q, esperava %q", original, got, esperado)
		}
	}
}

func hexSha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
