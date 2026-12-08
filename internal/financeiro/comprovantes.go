package financeiro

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

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

const (
	tamanhoMaximoDoAnexo = 10 << 20
	// maximoDaRequisicaoDeAnexo é o max-request-size do Spring (11 MB).
	maximoDaRequisicaoDeAnexo = 11 << 20
	anexosPorLancamento       = 10
	tamanhoMaximoDoNome       = 255
)

// Anexo é o metadado de um comprovante; o arquivo fica no serviço de arquivos (S3), na pasta do módulo.
type Anexo struct {
	ID           string `dynamodbav:"id"`
	LancamentoID string `dynamodbav:"lancamentoId"`
	NomeArquivo  string `dynamodbav:"nomeArquivo"`
	TipoConteudo string `dynamodbav:"tipoConteudo"`
	Tamanho      int64  `dynamodbav:"tamanho"`
	Sha256       string `dynamodbav:"sha256"`
	CriadoEm     int64  `dynamodbav:"criadoEm"`
}

func skAnexo(lancamento, id string) string { return "ANEXO#" + lancamento + "#" + id }

type formato struct{ tipo, extensao string }

var (
	formatoPDF  = formato{"application/pdf", ".pdf"}
	formatoJPEG = formato{"image/jpeg", ".jpg"}
	formatoPNG  = formato{"image/png", ".png"}
	formatoWEBP = formato{"image/webp", ".webp"}
)

// detectarFormato olha os primeiros bytes (não confia no nome nem no Content-Type do envio).
func detectarFormato(c []byte) (formato, bool) {
	switch {
	case bytes.HasPrefix(c, []byte("%PDF-")):
		return formatoPDF, true
	case bytes.HasPrefix(c, []byte{0xFF, 0xD8, 0xFF}):
		return formatoJPEG, true
	case bytes.HasPrefix(c, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}):
		return formatoPNG, true
	case len(c) >= 12 && bytes.HasPrefix(c, []byte("RIFF")) && string(c[8:12]) == "WEBP":
		return formatoWEBP, true
	}
	return formato{}, false
}

var controleOuAspas = regexp.MustCompile(`[\x00-\x1f\x7f"]`)

// nomeLimpo é o AnexoDoLancamento.nomeLimpo do Java: sem caminho, sem caracteres de controle e aspas, com a
// extensão do formato e no máximo 255 caracteres.
func nomeLimpo(original string, f formato) string {
	nome := original[strings.LastIndexAny(original, `/\`)+1:]
	nome = strings.TrimSpace(controleOuAspas.ReplaceAllString(nome, ""))
	minusculo := strings.ToLower(nome)
	certa := strings.HasSuffix(minusculo, f.extensao) || (f == formatoJPEG && strings.HasSuffix(minusculo, ".jpeg"))
	switch {
	case nome == "" || minusculo == f.extensao:
		nome = "comprovante" + f.extensao
	case !certa:
		nome += f.extensao
	}
	if tamanho(nome) > tamanhoMaximoDoNome {
		u := utf16.Encode([]rune(nome))
		nome = string(utf16.Decode(u[:tamanhoMaximoDoNome-len(f.extensao)])) + f.extensao
	}
	return nome
}

func erroAnexoNaoEncontrado(id string) error {
	return naoEncontrado("ANEXO_NAO_ENCONTRADO", "Anexo não encontrado: "+id)
}

type respostaDoComprovante struct {
	ID           string   `json:"id"`
	NomeArquivo  string   `json:"nomeArquivo"`
	TipoConteudo string   `json:"tipoConteudo"`
	Tamanho      int64    `json:"tamanho"`
	Sha256       string   `json:"sha256"`
	CriadoEm     Instante `json:"criadoEm"`
}

func deAnexo(a Anexo) respostaDoComprovante {
	return respostaDoComprovante{ID: a.ID, NomeArquivo: a.NomeArquivo, TipoConteudo: a.TipoConteudo, Tamanho: a.Tamanho,
		Sha256: a.Sha256, CriadoEm: Instante(a.CriadoEm)}
}

func (m *Modulo) anexos(ctx context.Context, e tenant.EmpresaID, lancamento string) ([]Anexo, error) {
	itens, err := m.doTipo(ctx, e, "ANEXO#"+lancamento+"#")
	if err != nil {
		return nil, err
	}
	var lista []Anexo
	if err := attributevalue.UnmarshalListOfMaps(itens, &lista); err != nil {
		return nil, err
	}
	sort.SliceStable(lista, func(i, j int) bool {
		if lista[i].CriadoEm != lista[j].CriadoEm {
			return lista[i].CriadoEm < lista[j].CriadoEm
		}
		return lista[i].ID < lista[j].ID
	})
	return lista, nil
}

// lancamentoDoCaminho lê {lancamentoId} e confere que o lançamento é da empresa.
func (m *Modulo) lancamentoDoCaminho(r *http.Request) (Lancamento, error) {
	id, err := idDoCaminho(r, "lancamentoId")
	if err != nil {
		return Lancamento{}, err
	}
	l, ok, err := m.lancamento(r.Context(), empresa(r), id)
	if err != nil {
		return Lancamento{}, err
	}
	if !ok {
		return Lancamento{}, erroLancamentoNaoEncontrado(id)
	}
	return l, nil
}

func (m *Modulo) listarComprovantes(w http.ResponseWriter, r *http.Request) error {
	l, err := m.lancamentoDoCaminho(r)
	if err != nil {
		return err
	}
	lista, err := m.anexos(r.Context(), empresa(r), l.ID)
	if err != nil {
		return err
	}
	resposta := make([]respostaDoComprovante, 0, len(lista))
	for _, a := range lista {
		resposta = append(resposta, deAnexo(a))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// grandeDemais é o 413 do Spring quando o upload passa do max-file-size.
func grandeDemais(w http.ResponseWriter, r *http.Request) error {
	web.Problema(w, erros.PorStatus(http.StatusRequestEntityTooLarge, "", "Maximum upload size exceeded", r.URL.Path))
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

// anexarComprovante guarda o arquivo no S3 e o metadado no DynamoDB, contando no lançamento (até 10).
func (m *Modulo) anexarComprovante(w http.ResponseWriter, r *http.Request) error {
	l, err := m.lancamentoDoCaminho(r)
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
	if l.QuantidadeDeAnexos >= anexosPorLancamento {
		return limiteDeAnexos()
	}
	if len(conteudo) == 0 {
		return regra("ANEXO_INVALIDO", "O arquivo está vazio.")
	}
	f, ok := detectarFormato(conteudo)
	if !ok {
		return regra("ANEXO_INVALIDO", "Anexe um PDF ou uma foto (JPG, PNG ou WebP).")
	}
	soma := sha256.Sum256(conteudo)
	a := Anexo{ID: uuid.NewString(), LancamentoID: l.ID, NomeArquivo: nomeLimpo(nome, f), TipoConteudo: f.tipo,
		Tamanho: int64(len(conteudo)), Sha256: hex.EncodeToString(soma[:]), CriadoEm: m.agora().UnixMilli()}
	e := empresa(r)
	ctx := r.Context()
	if err := m.arquivos.Gravar(ctx, e, pastaDosArquivos, a.ID, conteudo, f.tipo); err != nil {
		return err
	}
	if err := m.contarAnexo(ctx, e, l, &a); err != nil {
		_ = m.arquivos.Apagar(ctx, e, pastaDosArquivos, a.ID)
		return err
	}
	w.Header().Set("Location", raiz+"/lancamentos/"+l.ID+"/comprovantes/"+a.ID)
	return web.JSON(w, http.StatusCreated, deAnexo(a))
}

func limiteDeAnexos() error {
	return regra("LIMITE_DE_ANEXOS", "O lançamento já tem "+strconv.Itoa(anexosPorLancamento)+" anexos; exclua algum antes.")
}

// contarAnexo grava o metadado e soma 1 na contagem do lançamento, na mesma transação.
func (m *Modulo) contarAnexo(ctx context.Context, e tenant.EmpresaID, l Lancamento, a *Anexo) error {
	return m.ajustarAnexos(ctx, e, l, func(t *transacao) error {
		item, err := m.item(e, skAnexo(l.ID, a.ID), a, nil)
		if err != nil {
			return err
		}
		t.gravar(item, naoExiste, nil)
		return m.auditar(ctx, t, e, entAnexo, a.ID, nil, camposDoAnexo(*a))
	}, 1)
}

// ajustarAnexos põe a mudança e o ADD na contagem numa transação. A edição do lançamento pode mudar a SK dele no
// meio: lê de novo e tenta outra vez.
func (m *Modulo) ajustarAnexos(ctx context.Context, e tenant.EmpresaID, l Lancamento, mudar func(*transacao) error, sinal int64) error {
	for tentativa := 1; ; tentativa++ {
		t := m.novaTransacao()
		if err := mudar(t); err != nil {
			return err
		}
		cond := "attribute_exists(PK)"
		valores := map[string]types.AttributeValue{":d": n(sinal)}
		if sinal > 0 {
			cond += " AND quantidadeDeAnexos < :maximo"
			valores[":maximo"] = n(anexosPorLancamento)
		}
		t.atualizar(m.chave(e, skLancamento(l.DataVencimento, l.ID)), "ADD quantidadeDeAnexos :d", cond, nil, valores)
		err := m.executar(ctx, t)
		if !dynamo.CondicaoFalhou(err) {
			return err
		}
		atual, ok, errLer := m.lancamento(ctx, e, l.ID)
		if errLer != nil {
			return errLer
		}
		if !ok {
			return erroLancamentoNaoEncontrado(l.ID)
		}
		if sinal > 0 && atual.QuantidadeDeAnexos >= anexosPorLancamento {
			return limiteDeAnexos()
		}
		if tentativa >= tentativas {
			return err
		}
		l = atual
	}
}

func (m *Modulo) anexoDoCaminho(r *http.Request) (Lancamento, Anexo, error) {
	lancamentoID, err := idDoCaminho(r, "lancamentoId")
	if err != nil {
		return Lancamento{}, Anexo{}, err
	}
	anexoID, err := idDoCaminho(r, "anexoId")
	if err != nil {
		return Lancamento{}, Anexo{}, err
	}
	e := empresa(r)
	var a Anexo
	ok, err := m.obter(r.Context(), e, skAnexo(lancamentoID, anexoID), &a)
	if err != nil {
		return Lancamento{}, Anexo{}, err
	}
	if !ok {
		return Lancamento{}, Anexo{}, erroAnexoNaoEncontrado(anexoID)
	}
	l, ok, err := m.lancamento(r.Context(), e, lancamentoID)
	if err != nil {
		return Lancamento{}, Anexo{}, err
	}
	if !ok {
		return Lancamento{}, Anexo{}, erroAnexoNaoEncontrado(anexoID)
	}
	return l, a, nil
}

// baixarComprovante devolve o arquivo com o tipo detectado no envio e o nome original (RFC 5987).
func (m *Modulo) baixarComprovante(w http.ResponseWriter, r *http.Request) error {
	_, a, err := m.anexoDoCaminho(r)
	if err != nil {
		return err
	}
	conteudo, err := m.arquivos.Abrir(r.Context(), empresa(r), pastaDosArquivos, a.ID)
	if err != nil {
		return err
	}
	defer func() { _ = conteudo.Close() }()
	w.Header().Set("Content-Type", a.TipoConteudo)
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

func (m *Modulo) excluirComprovante(w http.ResponseWriter, r *http.Request) error {
	l, a, err := m.anexoDoCaminho(r)
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	err = m.ajustarAnexos(ctx, e, l, func(t *transacao) error {
		t.excluir(m.chave(e, skAnexo(l.ID, a.ID)), "attribute_exists(PK)")
		return m.auditar(ctx, t, e, entAnexo, a.ID, camposDoAnexo(a), nil)
	}, -1)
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
