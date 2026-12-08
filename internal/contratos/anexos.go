package contratos

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Anexo é o metadado de um PDF do contrato; o arquivo fica no serviço de arquivos (S3), na pasta "contratos".
type Anexo struct {
	ID          string `dynamodbav:"id"`
	ContratoID  string `dynamodbav:"contratoId"`
	NomeArquivo string `dynamodbav:"nomeArquivo"`
	Tamanho     int64  `dynamodbav:"tamanho"`
	Sha256      string `dynamodbav:"sha256"`
	CriadoEm    int64  `dynamodbav:"criadoEm"`
}

func skAnexo(contrato, id string) string { return "ANEXO#" + contrato + "#" + id }

// skQuantidadeDeAnexos é o contador dos anexos do contrato (o limite de 20 sem ler a lista).
func skQuantidadeDeAnexos(contrato string) string { return "ANEXOS#" + contrato }

// ehPdfInteiro é o ConteudoPdf.ehPdfInteiro do Java: começa com %PDF- e tem %%EOF nos últimos 2048 bytes (um PDF
// cortado ou só o cabeçalho é recusado).
func ehPdfInteiro(c []byte) bool {
	inicio, fim := []byte("%PDF-"), []byte("%%EOF")
	if !bytes.HasPrefix(c, inicio) {
		return false
	}
	desde := max(len(inicio), len(c)-2048)
	for i := len(c) - len(fim); i >= desde; i-- {
		if bytes.Equal(c[i:i+len(fim)], fim) {
			return true
		}
	}
	return false
}

var controleOuAspas = regexp.MustCompile(`[\x00-\x1f\x7f"]`)

// nomeLimpo é o Anexo.nomeLimpo do Java: sem pasta, sem caracteres de controle nem aspas, com .pdf no fim e no
// máximo 255 caracteres.
func nomeLimpo(original string) string {
	nome := original[strings.LastIndexAny(original, `/\`)+1:]
	nome = strings.TrimSpace(controleOuAspas.ReplaceAllString(nome, ""))
	if nome == "" || nome == ".pdf" {
		nome = "contrato.pdf"
	}
	if !strings.HasSuffix(strings.ToLower(nome), ".pdf") {
		nome += ".pdf"
	}
	if tamanho(nome) > tamanhoMaximoDoNomeDoPDF {
		u := utf16.Encode([]rune(nome))
		nome = string(utf16.Decode(u[:tamanhoMaximoDoNomeDoPDF-4])) + ".pdf"
	}
	return nome
}

type respostaDoAnexo struct {
	ID          string   `json:"id"`
	NomeArquivo string   `json:"nomeArquivo"`
	Tamanho     int64    `json:"tamanho"`
	Sha256      string   `json:"sha256"`
	CriadoEm    Instante `json:"criadoEm"`
}

func deAnexo(a Anexo) respostaDoAnexo {
	return respostaDoAnexo{ID: a.ID, NomeArquivo: a.NomeArquivo, Tamanho: a.Tamanho, Sha256: a.Sha256,
		CriadoEm: Instante(a.CriadoEm)}
}

// anexosDoContrato lista os anexos, do mais novo ao mais antigo.
func (m *Modulo) anexosDoContrato(ctx context.Context, e tenant.EmpresaID, contrato string) ([]Anexo, error) {
	itens, err := m.doTipo(ctx, e, "ANEXO#"+contrato+"#", false)
	if err != nil {
		return nil, err
	}
	var lista []Anexo
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return nil, err
	}
	sort.SliceStable(lista, func(i, j int) bool { return lista[i].CriadoEm > lista[j].CriadoEm })
	return lista, nil
}

func (m *Modulo) listarAnexos(w http.ResponseWriter, r *http.Request) error {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return err
	}
	lista, err := m.anexosDoContrato(r.Context(), empresa(r), c.ID)
	if err != nil {
		return err
	}
	resposta := make([]respostaDoAnexo, 0, len(lista))
	for _, a := range lista {
		resposta = append(resposta, deAnexo(a))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// grandeDemais é o 413 do Spring quando o upload passa do tamanho máximo (com o código do Java).
func grandeDemais(w http.ResponseWriter, r *http.Request) error {
	web.Problema(w, erros.Problema{Type: "about:blank", Title: "Grande demais", Status: http.StatusRequestEntityTooLarge,
		Detail: "O arquivo ou a requisição passa do tamanho máximo.", Instance: r.URL.Path, Codigo: "COMUM.GRANDE_DEMAIS"})
	return nil
}

// lerArquivo lê a parte "arquivo" do multipart (ausente = vazio, como o Java).
func lerArquivo(w http.ResponseWriter, r *http.Request) (nome string, conteudo []byte, grande bool, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, maximoDaRequisicaoDeAnexo)
	leitor, err := r.MultipartReader()
	if err != nil {
		return "", nil, false, requisicaoInvalida("A requisição precisa ser multipart/form-data.")
	}
	for {
		parte, err := leitor.NextPart()
		if errors.Is(err, io.EOF) {
			return nome, conteudo, false, nil
		}
		var maior *http.MaxBytesError
		if errors.As(err, &maior) {
			return "", nil, true, nil
		}
		if err != nil {
			return "", nil, false, requisicaoInvalida("Não foi possível ler o arquivo enviado.")
		}
		if parte.FormName() != "arquivo" || conteudo != nil {
			_, _ = io.Copy(io.Discard, parte)
			continue
		}
		nome = parte.FileName()
		conteudo, err = io.ReadAll(io.LimitReader(parte, tamanhoMaximoDoAnexo+1))
		if errors.As(err, &maior) || len(conteudo) > tamanhoMaximoDoAnexo {
			return "", nil, true, nil
		}
		if err != nil {
			return "", nil, false, requisicaoInvalida("Não foi possível ler o arquivo enviado.")
		}
		if conteudo == nil {
			conteudo = []byte{}
		}
	}
}

func limiteDeAnexos() error {
	return regra("LIMITE_DE_ANEXOS", "O contrato já tem "+strconv.Itoa(maximoDeAnexosNoContrato)+" anexos; exclua algum antes.")
}

type quantidadeDeAnexos struct {
	Quantidade int64 `dynamodbav:"quantidade"`
}

func (m *Modulo) contarAnexos(ctx context.Context, e tenant.EmpresaID, contrato string) (int64, error) {
	var q quantidadeDeAnexos
	_, err := m.obter(ctx, e, skQuantidadeDeAnexos(contrato), &q)
	return q.Quantidade, err
}

// anexar guarda o PDF no S3 e o metadado no DynamoDB, contando no contrato (até 20). 201 com Location.
func (m *Modulo) anexar(w http.ResponseWriter, r *http.Request) error {
	c, err := m.contratoDoCaminho(r)
	if err != nil {
		return err
	}
	devolverVaga, err := arquivos.ReservarEnvio(r.Context())
	if err != nil {
		return err
	}
	defer devolverVaga()
	nome, conteudo, grande, err := lerArquivo(w, r)
	if err != nil {
		return err
	}
	if grande {
		return grandeDemais(w, r)
	}
	ctx, e := r.Context(), empresa(r)
	quantos, err := m.contarAnexos(ctx, e, c.ID)
	if err != nil {
		return err
	}
	if quantos >= maximoDeAnexosNoContrato {
		return limiteDeAnexos()
	}
	if len(conteudo) == 0 {
		return regra("ANEXO_INVALIDO", "O arquivo está vazio.")
	}
	if !ehPdfInteiro(conteudo) {
		return regra("ANEXO_INVALIDO", "Só arquivos PDF podem ser anexados.")
	}
	soma := sha256.Sum256(conteudo)
	a := Anexo{ID: uuid.NewString(), ContratoID: c.ID, NomeArquivo: nomeLimpo(nome), Tamanho: int64(len(conteudo)),
		Sha256: hex.EncodeToString(soma[:]), CriadoEm: m.agora().UnixMilli()}
	if err := m.arquivos.Gravar(ctx, e, pastaDosArquivos, a.ID, conteudo, "application/pdf"); err != nil {
		return err
	}
	if err := m.gravarAnexo(ctx, e, a); err != nil {
		_ = m.arquivos.Apagar(ctx, e, pastaDosArquivos, a.ID)
		return err
	}
	w.Header().Set("Location", raiz+"/"+c.ID+"/anexos/"+a.ID)
	return web.JSON(w, http.StatusCreated, deAnexo(a))
}

// gravarAnexo grava o metadado e soma 1 no contador, com o contrato ainda existindo, numa transação.
func (m *Modulo) gravarAnexo(ctx context.Context, e tenant.EmpresaID, a Anexo) error {
	item, err := m.item(e, skAnexo(a.ContratoID, a.ID), a, nil)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	t.atualizar(m.chave(e, skQuantidadeDeAnexos(a.ContratoID)), "ADD quantidade :um",
		"attribute_not_exists(quantidade) OR quantidade < :maximo",
		map[string]types.AttributeValue{":um": n(1), ":maximo": n(maximoDeAnexosNoContrato)})
	t.conferir(m.chave(e, skContrato(a.ContratoID)), existe, nil)
	if err := m.auditar(ctx, t, e, entidadeAnexo, a.ID, auditoriaapi.Criou,
		auditoriaapi.Criacao(a.naTrilha())); err != nil {
		return err
	}
	err = m.executar(ctx, t)
	if !dynamo.CondicaoFalhou(err) {
		return err
	}
	if _, errLer := m.contratoExistente(ctx, e, a.ContratoID); errLer != nil {
		return errLer
	}
	return limiteDeAnexos()
}

// anexoDoCaminho lê {contratoId} e {anexoId} e o anexo do contrato da empresa (404 CONTRATOS.ANEXO_NAO_ENCONTRADO).
func (m *Modulo) anexoDoCaminho(r *http.Request) (Anexo, error) {
	contrato, err := idDoCaminho(r, "contratoId")
	if err != nil {
		return Anexo{}, err
	}
	id, err := idDoCaminho(r, "anexoId")
	if err != nil {
		return Anexo{}, err
	}
	var a Anexo
	ok, err := m.obter(r.Context(), empresa(r), skAnexo(contrato, id), &a)
	if err != nil {
		return Anexo{}, err
	}
	if !ok {
		return Anexo{}, erroAnexoNaoEncontrado(id)
	}
	return a, nil
}

// baixarAnexo devolve o PDF para baixar (Content-Disposition: attachment, nome em RFC 5987).
func (m *Modulo) baixarAnexo(w http.ResponseWriter, r *http.Request) error {
	a, err := m.anexoDoCaminho(r)
	if err != nil {
		return err
	}
	conteudo, err := m.arquivos.Abrir(r.Context(), empresa(r), pastaDosArquivos, a.ID)
	if err != nil {
		return err
	}
	defer func() { _ = conteudo.Close() }()
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Length", strconv.FormatInt(a.Tamanho, 10))
	w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+rfc5987(a.NomeArquivo))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, err = io.Copy(w, conteudo)
	return err
}

// rfc5987 codifica o nome como o ContentDisposition do Spring: tudo fora de attr-char vira %XX.
func rfc5987(nome string) string {
	var b strings.Builder
	for _, c := range []byte(nome) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			strings.IndexByte("!#$&+-.^_`|~", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{c})))
	}
	return b.String()
}

// excluirAnexo apaga o metadado (descontando no contador) e depois o arquivo. 204.
func (m *Modulo) excluirAnexo(w http.ResponseWriter, r *http.Request) error {
	a, err := m.anexoDoCaminho(r)
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	t := m.novaTransacao()
	t.excluir(m.chave(e, skAnexo(a.ContratoID, a.ID)), existe)
	t.atualizar(m.chave(e, skQuantidadeDeAnexos(a.ContratoID)), "ADD quantidade :menos", "quantidade > :zero",
		map[string]types.AttributeValue{":menos": n(-1), ":zero": n(0)})
	if err := m.auditar(ctx, t, e, entidadeAnexo, a.ID, auditoriaapi.Excluiu,
		auditoriaapi.Exclusao(a.naTrilha())); err != nil {
		return err
	}
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return erroAnexoNaoEncontrado(a.ID)
	}
	if err != nil {
		return err
	}
	if err := m.arquivos.Apagar(ctx, e, pastaDosArquivos, a.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
