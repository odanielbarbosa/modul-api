package plataforma

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Logo da empresa: um arquivo só por empresa, no serviço de arquivos (S3) em <empresa>/plataforma/logo. O cadastro
// da empresa guarda o tipo e quando mudou (logoTipo, logoAtualizadoEm), que vão na resposta da empresa e servem de
// "versão" para o front não mostrar o logo velho do cache.
const (
	pastaDoLogo         = "plataforma"
	idDoLogo            = "logo"
	tamanhoMaximoDoLogo = 512 * 1024
	// a requisição multipart inteira (o arquivo + cabeçalhos das partes)
	maximoDaRequisicaoDoLogo = tamanhoMaximoDoLogo + 64*1024
)

// tipoDaImagem reconhece PNG, JPEG e WebP pelos primeiros bytes (o Content-Type do navegador não vale).
func tipoDaImagem(c []byte) string {
	switch {
	case bytes.HasPrefix(c, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(c, []byte{0xFF, 0xD8, 0xFF}):
		return "image/jpeg"
	case len(c) >= 12 && bytes.Equal(c[:4], []byte("RIFF")) && bytes.Equal(c[8:12], []byte("WEBP")):
		return "image/webp"
	}
	return ""
}

func errLogo(codigo, mensagem string) error {
	return erros.Novo(erros.RegraDeNegocio, "EMPRESA."+codigo, mensagem)
}

var (
	errLogoInvalido = errLogo("LOGO_INVALIDO", "Envie uma imagem PNG, JPG ou WebP.")
	errLogoGrande   = errLogo("LOGO_GRANDE_DEMAIS", "O logo pode ter no máximo 500 KB.")
	errSemArquivos  = erros.Novo(erros.Indisponivel, "EMPRESA.ARQUIVOS_INDISPONIVEIS",
		"O envio de arquivos está indisponível no momento. Tente de novo mais tarde.")
	errSemLogo = erros.Novo(erros.NaoEncontrado, "EMPRESA.LOGO_NAO_ENCONTRADO", "A empresa não tem logo.")
)

func (m *Modulo) rotasDoLogo(rt *web.Roteador, escrever web.Middleware) {
	rt.Handle("PUT /empresas/{id}/logo", escrever(web.Handler(m.enviarLogo)))
	rt.Handle("DELETE /empresas/{id}/logo", escrever(web.Handler(m.removerLogo)))
	// Qualquer membro lê o logo da PRÓPRIA empresa (vai nos documentos: proposta, recibo...), sem MINHA_EMPRESA_*.
	rt.Handle("GET /minha-empresa/logo", auth.Exigir(web.Handler(m.lerLogo)))
}

// lerLogoEnviado lê a parte "arquivo" do multipart; grande = passou de 500 KB.
func lerLogoEnviado(w http.ResponseWriter, r *http.Request) (conteudo []byte, grande bool, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, maximoDaRequisicaoDoLogo)
	leitor, err := r.MultipartReader()
	if err != nil {
		return nil, false, erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA",
			"A requisição precisa ser multipart/form-data com o campo arquivo.")
	}
	var maior *http.MaxBytesError
	for {
		parte, err := leitor.NextPart()
		if errors.Is(err, io.EOF) {
			return conteudo, false, nil
		}
		if errors.As(err, &maior) {
			return nil, true, nil
		}
		if err != nil {
			return nil, false, errLogoInvalido
		}
		if parte.FormName() != "arquivo" || conteudo != nil {
			_, _ = io.Copy(io.Discard, parte)
			continue
		}
		conteudo, err = io.ReadAll(io.LimitReader(parte, tamanhoMaximoDoLogo+1))
		if errors.As(err, &maior) || len(conteudo) > tamanhoMaximoDoLogo {
			return nil, true, nil
		}
		if err != nil {
			return nil, false, errLogoInvalido
		}
	}
}

// enviarLogo grava (ou troca) o logo: 200 com a empresa atualizada.
func (m *Modulo) enviarLogo(w http.ResponseWriter, r *http.Request) error {
	e, err := m.empresaAlvo(r, acessoEmpresasEditar)
	if err != nil {
		return err
	}
	if m.arquivos == nil {
		return errSemArquivos
	}
	devolverVaga, err := arquivos.ReservarEnvio(r.Context())
	if err != nil {
		return err
	}
	defer devolverVaga()
	conteudo, grande, err := lerLogoEnviado(w, r)
	if err != nil {
		return err
	}
	if grande {
		return errLogoGrande
	}
	tipo := tipoDaImagem(conteudo)
	if tipo == "" {
		return errLogoInvalido
	}
	ctx, empresa := r.Context(), idDaEmpresa(e.ID)
	if err := m.arquivos.Gravar(ctx, empresa, pastaDoLogo, idDoLogo, conteudo, tipo); err != nil {
		return err
	}
	agora := m.relogio.Agora().UnixMilli()
	if err := m.marcarLogo(ctx, empresa, tipo, agora); err != nil {
		return err
	}
	e.LogoTipo, e.LogoAtualizadoEm = tipo, agora
	return web.JSON(w, http.StatusOK, daEmpresa(e))
}

// removerLogo apaga o logo (sem logo, não faz nada): 204.
func (m *Modulo) removerLogo(w http.ResponseWriter, r *http.Request) error {
	e, err := m.empresaAlvo(r, acessoEmpresasEditar)
	if err != nil {
		return err
	}
	if e.LogoTipo != "" {
		if m.arquivos == nil {
			return errSemArquivos
		}
		ctx, empresa := r.Context(), idDaEmpresa(e.ID)
		if err := m.arquivos.Apagar(ctx, empresa, pastaDoLogo, idDoLogo); err != nil {
			return err
		}
		if err := m.marcarLogo(ctx, empresa, "", 0); err != nil {
			return err
		}
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// lerLogo devolve a imagem do logo da empresa de quem chama (404 EMPRESA.LOGO_NAO_ENCONTRADO sem logo).
func (m *Modulo) lerLogo(w http.ResponseWriter, r *http.Request) error {
	quem, _ := auth.UsuarioDoContexto(r.Context())
	if quem.Operador() {
		return errSemLogo
	}
	return m.escreverLogo(w, r, quem.Empresa)
}

// escreverLogo responde com a imagem do logo da empresa (404 EMPRESA.LOGO_NAO_ENCONTRADO sem logo). Quem chama já
// conferiu que a pessoa é membro dela.
func (m *Modulo) escreverLogo(w http.ResponseWriter, r *http.Request, empresa tenant.EmpresaID) error {
	e, existe, err := m.empresas.buscar(r.Context(), empresa.String())
	if err != nil {
		return err
	}
	if !existe || e.LogoTipo == "" || m.arquivos == nil {
		return errSemLogo
	}
	leitor, err := m.arquivos.Abrir(r.Context(), empresa, pastaDoLogo, idDoLogo)
	if errors.Is(err, arquivos.ErrNaoExiste) {
		return errSemLogo
	}
	if err != nil {
		return err
	}
	defer func() { _ = leitor.Close() }()
	conteudo, err := io.ReadAll(io.LimitReader(leitor, tamanhoMaximoDoLogo+1))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", e.LogoTipo)
	w.Header().Set("Content-Length", strconv.Itoa(len(conteudo)))
	// Só no navegador de quem está logado. Com ?v=<logoAtualizadoEm>, a URL muda quando o logo muda: pode guardar;
	// sem a versão, o navegador confere a cada vez (senão mostraria o logo velho depois da troca).
	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "private, max-age=86400")
	} else {
		w.Header().Set("Cache-Control", "private, no-cache")
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, err = w.Write(conteudo)
	return err
}

// marcarLogo grava no cadastro da empresa o tipo e quando o logo mudou (vazio/0 = sem logo). Não muda a versão do
// cadastro: trocar o logo não atrapalha quem está editando os dados da empresa.
func (m *Modulo) marcarLogo(ctx context.Context, e tenant.EmpresaID, tipo string, quando int64) error {
	in := &dynamodb.UpdateItemInput{
		TableName:           aws.String(m.tabela),
		Key:                 chaveDaEmpresa(e),
		ConditionExpression: aws.String("attribute_exists(PK)"),
	}
	if tipo == "" {
		in.UpdateExpression = aws.String("REMOVE logoTipo, logoAtualizadoEm")
	} else {
		in.UpdateExpression = aws.String("SET logoTipo = :t, logoAtualizadoEm = :q")
		in.ExpressionAttributeValues = map[string]types.AttributeValue{
			":t": &types.AttributeValueMemberS{Value: tipo},
			":q": &types.AttributeValueMemberN{Value: strconv.FormatInt(quando, 10)},
		}
	}
	_, err := m.c.Atualizar(ctx, in)
	return err
}

// LimparLogo apaga o logo na exclusão definitiva da empresa (o cadastro sai com os outros itens da plataforma).
func (m *Modulo) LimparLogo(ctx context.Context, e tenant.EmpresaID, _ int) (int, error) {
	if m.arquivos == nil {
		return 0, nil
	}
	return 0, m.arquivos.ApagarTodos(ctx, e, pastaDoLogo)
}
