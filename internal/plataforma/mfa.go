package plataforma

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"rsc.io/qr"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// MFA do operador da plataforma (TOTP). O operador vê e muda todas as empresas: só a senha (ou o Google) não basta.
// A exceção é o login do Comercial (POST /auth/login/comercial), que abre uma sessão restrita a ele (auth/escopo.go).
//
// Login do operador com a senha certa (ou o Google): NÃO abre sessão. Nasce um desafio de uso único e a resposta é
// 401 IDENTIDADE_ACESSO.MFA_NECESSARIO com dados.desafio e dados.etapa:
//   - CODIGO: o operador já tem o autenticador; manda o código em POST /auth/mfa;
//   - CADASTRO: ainda não tem (primeiro login, ou depois do "api resetar-mfa"). POST /auth/mfa/cadastro devolve o
//     segredo e o QR code; o primeiro código certo em POST /auth/mfa grava o MFA e devolve os códigos de recuperação.
//
// Código certo → a sessão abre como no login (token no corpo, sessão no cookie). Cada código de 6 dígitos vale uma
// vez (o passo usado fica gravado); um código de recuperação no lugar do código vale uma vez e some.
//
// Itens na tabela plataforma:
//   - MFA_DESAFIO#<hash> / META: o desafio (usuário, etapa, segredo pendente cifrado, tentativas), com TTL;
//   - MFA#<usuário> / META: o MFA do operador (segredo cifrado, último passo usado, hashes dos códigos de recuperação).
//     Fica fora do item do usuário: o usuário vai inteiro para a trilha de auditoria.
//
// O segredo é cifrado com AES-256-GCM (Config.ChaveDoMFA, derivada do segredo do JWT): uma cópia do banco sozinha não
// gera códigos. Trocar o segredo do JWT invalida os MFAs gravados (resolve com o "api resetar-mfa").

const (
	etapaCodigo   = "CODIGO"
	etapaCadastro = "CADASTRO"

	prefixoDoDesafio = "MFA_DESAFIO"
	prefixoDoMFA     = "MFA"

	validadeDoDesafio     = 5 * time.Minute
	validadeDoCadastroMFA = 15 * time.Minute // ler o QR code e instalar o aplicativo leva tempo
	tentativasPorDesafio  = 5
	codigosDeRecuperacao  = 10
	letrasDaRecuperacao   = "abcdefghjkmnpqrstuvwxyz23456789" // sem 0/o, 1/l/i
	tamanhoDaRecuperacao  = 10
)

// Limites do MFA: por IP (como o login) e por operador (com a senha vazada, cada login daria 5 tentativas novas).
var (
	limiteDoMFA           = regraDeLimite{"mfa", 20, 15 * time.Minute}
	limiteDoMFAPorUsuario = regraDeLimite{"mfa-usuario", 10, 15 * time.Minute}
)

var (
	errDesafioInvalido = erros.Novo(erros.NaoAutorizado, "IDENTIDADE_ACESSO.MFA_DESAFIO_INVALIDO",
		"A verificação expirou ou já foi usada. Entre de novo.")
	errCodigoInvalido = erros.Novo(erros.NaoAutorizado, "IDENTIDADE_ACESSO.MFA_CODIGO_INVALIDO",
		"Código inválido. Confira o código do aplicativo autenticador e tente de novo.")
	errEtapaErrada = erros.Novo(erros.RegraDeNegocio, "IDENTIDADE_ACESSO.MFA_JA_CADASTRADO",
		"O autenticador já está cadastrado: digite o código dele.")
)

func errMFANecessario(desafio, etapa string) *erros.Erro {
	msg := "Digite o código do aplicativo autenticador."
	if etapa == etapaCadastro {
		msg = "Cadastre um aplicativo autenticador para entrar como operador."
	}
	return &erros.Erro{Tipo: erros.NaoAutorizado, Codigo: "IDENTIDADE_ACESSO.MFA_NECESSARIO", Mensagem: msg,
		Titulo: "Verificação em duas etapas", Dados: map[string]string{"desafio": desafio, "etapa": etapa}}
}

type desafioDoMFA struct {
	UsuarioID       string `dynamodbav:"usuarioId"`
	Etapa           string `dynamodbav:"etapa"`
	SegredoPendente string `dynamodbav:"segredoPendente,omitempty"`
	Tentativas      int    `dynamodbav:"tentativas"`
	VenceEm         int64  `dynamodbav:"venceEm"`
}

type mfaGravado struct {
	Segredo     string   `dynamodbav:"segredo"`
	UltimoPasso int64    `dynamodbav:"ultimoPasso"`
	Codigos     []string `dynamodbav:"codigos,stringset,omitempty"`
	CriadoEm    int64    `dynamodbav:"criadoEm"`
}

func chaveDoDesafio(hash string) map[string]types.AttributeValue {
	return chave(dynamo.Global(prefixoDoDesafio, hash), "META")
}

func chaveDoMFA(usuarioID string) map[string]types.AttributeValue {
	return chave(dynamo.Global(prefixoDoMFA, usuarioID), "META")
}

// desafiarMFA cria o desafio do operador que acertou a senha e devolve o 401 que leva o front à etapa do código.
func (m *Modulo) desafiarMFA(ctx context.Context, u Usuario) error {
	_, tem, err := m.lerMFA(ctx, u.ID)
	if err != nil {
		return err
	}
	d := desafioDoMFA{UsuarioID: u.ID, Etapa: etapaCodigo}
	validade := validadeDoDesafio
	if !tem {
		d.Etapa, validade = etapaCadastro, validadeDoCadastroMFA
		if d.SegredoPendente, err = m.cifrar(novoSegredoTOTP(), u.ID); err != nil {
			return err
		}
	}
	vence := m.relogio.Agora().Add(validade)
	d.VenceEm = vence.UnixMilli()
	item, err := attributevalue.MarshalMap(d)
	if err != nil {
		return err
	}
	token := gerarTokenOpaco()
	for k, v := range chaveDoDesafio(hashDoToken(token)) {
		item[k] = v
	}
	item[dynamo.ExpiraEm] = numero(vence.Unix() + 1)
	if _, err := m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item}); err != nil {
		return err
	}
	return errMFANecessario(token, d.Etapa)
}

// lerDesafio lê o desafio vigente. Falso para inexistente, vencido ou já usado (o chamador responde igual).
func (m *Modulo) lerDesafio(ctx context.Context, token string) (desafioDoMFA, bool, error) {
	if token == "" {
		return desafioDoMFA{}, false, nil
	}
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: chaveDoDesafio(hashDoToken(token)), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return desafioDoMFA{}, false, err
	}
	var d desafioDoMFA
	if err := attributevalue.UnmarshalMap(out.Item, &d); err != nil {
		return desafioDoMFA{}, false, err
	}
	if m.relogio.Agora().UnixMilli() >= d.VenceEm || d.Tentativas >= tentativasPorDesafio {
		return desafioDoMFA{}, false, nil
	}
	return d, true, nil
}

func (m *Modulo) lerMFA(ctx context.Context, usuarioID string) (mfaGravado, bool, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{
		TableName: aws.String(m.tabela), Key: chaveDoMFA(usuarioID), ConsistentRead: aws.Bool(true),
	})
	if err != nil || out.Item == nil {
		return mfaGravado{}, false, err
	}
	var g mfaGravado
	err = attributevalue.UnmarshalMap(out.Item, &g)
	return g, err == nil, err
}

type pedidoDeCadastroDoMFA struct {
	Desafio string `json:"desafio" validate:"naovazio" msg:"naovazio:desafio é obrigatório"`
}

type respostaDoCadastroDoMFA struct {
	Segredo string `json:"segredo"`
	URI     string `json:"uri"`
	// QRCode em data:image/png;base64 (o CSP do front aceita data: em img-src).
	QRCode string `json:"qrCode"`
}

// cadastroDoMFA devolve o segredo pendente do desafio de cadastro, para o operador ler no aplicativo.
func (m *Modulo) cadastroDoMFA(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.consumir(ctx, limiteDoMFA, web.IPDoCliente(r)); err != nil {
		return err
	}
	var pedido pedidoDeCadastroDoMFA
	if err := web.LerJSONDeSessao(r, &pedido); err != nil {
		return err
	}
	d, ok, err := m.lerDesafio(ctx, pedido.Desafio)
	if err != nil {
		return err
	}
	if !ok {
		return errDesafioInvalido
	}
	if d.Etapa != etapaCadastro {
		return errEtapaErrada
	}
	u, existe, err := m.usuarios.buscar(ctx, d.UsuarioID)
	if err != nil {
		return err
	}
	if !existe || !u.Ativo() || !u.Operador() {
		return errDesafioInvalido
	}
	segredo, err := m.decifrar(d.SegredoPendente, u.ID)
	if err != nil {
		return err
	}
	uri := uriDoTOTP(segredo, u.Email)
	codigo, err := qr.Encode(uri, qr.M)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDoCadastroDoMFA{Segredo: segredo, URI: uri,
		QRCode: "data:image/png;base64," + base64.StdEncoding.EncodeToString(codigo.PNG())})
}

type pedidoDoMFA struct {
	Desafio string `json:"desafio" validate:"naovazio" msg:"naovazio:desafio é obrigatório"`
	Codigo  string `json:"codigo" validate:"naovazio" msg:"naovazio:código é obrigatório"`
}

type respostaDoMFA struct {
	respostaDoToken
	// CodigosDeRecuperacao só no cadastro: aparecem esta única vez.
	CodigosDeRecuperacao []string `json:"codigosDeRecuperacao,omitempty"`
}

// confirmarMFA confere o código do desafio e abre a sessão do operador.
func (m *Modulo) confirmarMFA(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.consumir(ctx, limiteDoMFA, web.IPDoCliente(r)); err != nil {
		return err
	}
	var pedido pedidoDoMFA
	if err := web.LerJSONDeSessao(r, &pedido); err != nil {
		return err
	}
	d, ok, err := m.lerDesafio(ctx, pedido.Desafio)
	if err != nil {
		return err
	}
	if !ok {
		return errDesafioInvalido
	}
	if err := m.consumir(ctx, limiteDoMFAPorUsuario, d.UsuarioID); err != nil {
		return err
	}
	u, existe, err := m.usuarios.buscar(ctx, d.UsuarioID)
	if err != nil {
		return err
	}
	if !existe || !u.Ativo() || !u.Operador() {
		return errDesafioInvalido
	}
	hashDoDesafio := hashDoToken(pedido.Desafio)
	codigo := normalizarCodigo(pedido.Codigo)
	var recuperacao []string
	switch d.Etapa {
	case etapaCadastro:
		recuperacao, err = m.cadastrarMFA(ctx, u, d, hashDoDesafio, codigo)
	default:
		err = m.conferirMFA(ctx, u, hashDoDesafio, codigo)
	}
	if errors.Is(err, errCodigoInvalido) {
		m.contarTentativa(ctx, hashDoDesafio)
	}
	if err != nil {
		return err
	}
	if err := m.usuarios.registrarAcesso(ctx, u.ID, m.relogio.Agora()); err != nil {
		return err
	}
	token, sessao, err := m.iniciarSessao(ctx, u)
	if err != nil {
		return err
	}
	m.escreverCookie(w, sessao)
	return web.JSON(w, http.StatusOK, respostaDoMFA{respostaDoToken: doToken(token), CodigosDeRecuperacao: recuperacao})
}

// cadastrarMFA grava o MFA com o segredo pendente, se o código confere, e gasta o desafio na mesma transação.
func (m *Modulo) cadastrarMFA(ctx context.Context, u Usuario, d desafioDoMFA, hashDoDesafio, codigo string) ([]string, error) {
	segredo, err := m.decifrar(d.SegredoPendente, u.ID)
	if err != nil {
		return nil, err
	}
	agora := m.relogio.Agora()
	passo, ok := conferirTOTP(segredo, codigo, agora)
	if !ok {
		return nil, errCodigoInvalido
	}
	recuperacao, hashes := novosCodigosDeRecuperacao()
	g := mfaGravado{Segredo: d.SegredoPendente, UltimoPasso: passo, Codigos: hashes, CriadoEm: agora.UnixMilli()}
	item, err := attributevalue.MarshalMap(g)
	if err != nil {
		return nil, err
	}
	for k, v := range chaveDoMFA(u.ID) {
		item[k] = v
	}
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Put: &types.Put{TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)")}},
		m.gastarDesafio(hashDoDesafio),
	}})
	if dynamo.CondicaoFalhou(err) {
		// outra aba cadastrou ou gastou o desafio antes
		return nil, errDesafioInvalido
	}
	if err != nil {
		return nil, err
	}
	slog.InfoContext(ctx, "MFA do operador cadastrado", "usuario", u.ID)
	return recuperacao, nil
}

// conferirMFA aceita o código do aplicativo (passo ainda não usado) ou um código de recuperação (que some), e gasta
// o desafio na mesma transação.
func (m *Modulo) conferirMFA(ctx context.Context, u Usuario, hashDoDesafio, codigo string) error {
	g, tem, err := m.lerMFA(ctx, u.ID)
	if err != nil {
		return err
	}
	if !tem {
		// resetado depois do login
		return errDesafioInvalido
	}
	var atualizar *types.Update
	if len(codigo) == digitosDoTOTP {
		segredo, err := m.decifrar(g.Segredo, u.ID)
		if err != nil {
			return err
		}
		passo, ok := conferirTOTP(segredo, codigo, m.relogio.Agora())
		if !ok || passo <= g.UltimoPasso {
			return errCodigoInvalido
		}
		atualizar = &types.Update{
			TableName: aws.String(m.tabela), Key: chaveDoMFA(u.ID),
			UpdateExpression:          aws.String("SET ultimoPasso = :p"),
			ConditionExpression:       aws.String("ultimoPasso < :p"),
			ExpressionAttributeValues: map[string]types.AttributeValue{":p": numero(passo)},
		}
	} else {
		hash := hashDoToken(codigo)
		atualizar = &types.Update{
			TableName: aws.String(m.tabela), Key: chaveDoMFA(u.ID),
			UpdateExpression:    aws.String("DELETE codigos :c"),
			ConditionExpression: aws.String("contains(codigos, :h)"),
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":c": &types.AttributeValueMemberSS{Value: []string{hash}}, ":h": texto(hash),
			},
		}
	}
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: []types.TransactWriteItem{
		{Update: atualizar}, m.gastarDesafio(hashDoDesafio),
	}})
	if dynamo.CondicaoFalhou(err) {
		return errCodigoInvalido
	}
	if err == nil && len(codigo) != digitosDoTOTP {
		slog.WarnContext(ctx, "operador entrou com um código de recuperação", "usuario", u.ID)
	}
	return err
}

func (m *Modulo) gastarDesafio(hash string) types.TransactWriteItem {
	return types.TransactWriteItem{Delete: &types.Delete{
		TableName: aws.String(m.tabela), Key: chaveDoDesafio(hash),
		ConditionExpression:       aws.String("attribute_exists(PK) AND tentativas < :max"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":max": numero(tentativasPorDesafio)},
	}}
}

// contarTentativa soma um código errado ao desafio; na quinta, o desafio morre (lerDesafio recusa).
func (m *Modulo) contarTentativa(ctx context.Context, hash string) {
	_, err := m.c.Atualizar(context.WithoutCancel(ctx), &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: chaveDoDesafio(hash),
		UpdateExpression:          aws.String("ADD tentativas :um"),
		ConditionExpression:       aws.String("attribute_exists(PK)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":um": numero(1)},
	})
	if err != nil && !dynamo.CondicaoFalhou(err) {
		slog.WarnContext(ctx, "não deu para contar a tentativa do MFA", "erro", err.Error())
	}
}

// normalizarCodigo tira espaços e hífens e põe em minúsculas (o código de recuperação aparece como xxxxx-xxxxx).
func normalizarCodigo(s string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(s)))
}

// novosCodigosDeRecuperacao gera os códigos (para mostrar, como xxxxx-xxxxx) e os hashes (para gravar).
func novosCodigosDeRecuperacao() (codigos, hashes []string) {
	for range codigosDeRecuperacao {
		b := make([]byte, tamanhoDaRecuperacao)
		_, _ = rand.Read(b)
		for i := range b {
			b[i] = letrasDaRecuperacao[int(b[i])%len(letrasDaRecuperacao)]
		}
		c := string(b)
		codigos = append(codigos, c[:tamanhoDaRecuperacao/2]+"-"+c[tamanhoDaRecuperacao/2:])
		hashes = append(hashes, hashDoToken(c))
	}
	return codigos, hashes
}

// cifrar o segredo com AES-256-GCM; o ID do usuário entra como dado associado (o segredo não serve em outro item).
func (m *Modulo) cifrar(segredo, usuarioID string) (string, error) {
	aead, err := m.cifra()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	_, _ = rand.Read(nonce)
	return base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(segredo), []byte(usuarioID))), nil
}

func (m *Modulo) decifrar(cifrado, usuarioID string) (string, error) {
	aead, err := m.cifra()
	if err != nil {
		return "", err
	}
	b, err := base64.StdEncoding.DecodeString(cifrado)
	if err != nil || len(b) < aead.NonceSize() {
		return "", errors.New("segredo do MFA ilegível")
	}
	claro, err := aead.Open(nil, b[:aead.NonceSize()], b[aead.NonceSize():], []byte(usuarioID))
	if err != nil {
		return "", errors.New("segredo do MFA não abre com a chave atual (o segredo do JWT mudou?)")
	}
	return string(claro), nil
}

func (m *Modulo) cifra() (cipher.AEAD, error) {
	bloco, err := aes.NewCipher(m.cfg.ChaveDoMFA)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(bloco)
}

// ChaveDoMFA deriva a chave de 256 bits do MFA a partir do segredo do JWT (separada por contexto).
func ChaveDoMFA(segredoDoJWT string) []byte {
	h := sha256.Sum256([]byte("modul-mfa-operador|" + segredoDoJWT))
	return h[:]
}

// ResetarMFA apaga o MFA do operador do e-mail (perdeu o celular e os códigos de recuperação): no próximo login ele
// cadastra um autenticador novo. É o "api resetar-mfa <e-mail>", rodado no container por quem tem acesso à VPS.
func ResetarMFA(ctx context.Context, c *dynamo.Cliente, email string) error {
	email, err := NormalizarEmail(email)
	if err != nil {
		return err
	}
	us := usuarios{c, c.Tabela(Tabela.Nome)}
	u, existe, err := us.buscarPorEmail(ctx, email)
	if err != nil {
		return err
	}
	if !existe || !u.Operador() {
		return errors.New("nenhum operador com este e-mail")
	}
	_, err = c.Excluir(ctx, &dynamodb.DeleteItemInput{TableName: aws.String(us.tabela), Key: chaveDoMFA(u.ID)})
	return err
}
