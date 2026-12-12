package plataforma

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

var (
	errSetupDesabilitado  = erros.Novo(erros.AcessoNegado, "PLATAFORMA.SETUP_DESABILITADO", "Endpoint de setup desabilitado.")
	errSetupTokenInvalido = erros.Novo(erros.AcessoNegado, "PLATAFORMA.SETUP_TOKEN_INVALIDO", "Token de setup inválido.")
	errJaInicializado     = erros.Novo(erros.Conflito, "PLATAFORMA.SISTEMA_JA_INICIALIZADO", "Sistema já inicializado.")
)

type pedidoDeSetup struct {
	Empresa *struct {
		RazaoSocial  string `json:"razaoSocial" validate:"naovazio" msg:"naovazio:razaoSocial é obrigatória"`
		NomeFantasia string `json:"nomeFantasia"`
		Cnpj         string `json:"cnpj" validate:"naovazio" msg:"naovazio:cnpj é obrigatório"`
	} `json:"empresa" validate:"required" msg:"required:empresa é obrigatória"`
	Admin *struct {
		Nome    string `json:"nome" validate:"naovazio" msg:"naovazio:nome é obrigatório"`
		Usuario string `json:"usuario"`
		Email   string `json:"email" validate:"naovazio,email" msg:"naovazio:e-mail é obrigatório|email:e-mail inválido"`
		Senha   string `json:"senha" validate:"naovazio,min=8,max=72" msg:"naovazio:senha é obrigatória|min,max:senha deve ter de 8 a 72 caracteres"`
	} `json:"admin" validate:"required" msg:"required:admin é obrigatório"`
	Modulos []string `json:"modulos"`
}

type respostaDoSetup struct {
	EmpresaID string   `json:"empresaId"`
	Usuario   string   `json:"usuario"`
	Email     string   `json:"email"`
	Modulos   []string `json:"modulos"`
}

// setup inicializa o sistema (uso único): a primeira empresa e o operador da plataforma, com todos os acessos.
// Protegido pelo header X-Setup-Token (= MODUL_SETUP_TOKEN); sem a variável, desligado. Uma marca gravada na mesma
// transação garante o uso único, mesmo com dois pedidos ao mesmo tempo.
//
// O contrato e as licenças dos módulos (os pedidos ou o padrão) entram na mesma transação.
func (m *Modulo) setup(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.consumir(ctx, limitePublico, "setup|"+web.IPDoCliente(r)); err != nil {
		return err
	}
	var pedido pedidoDeSetup
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	if m.cfg.TokenDeSetup == "" {
		return errSetupDesabilitado
	}
	informado := r.Header.Get("X-Setup-Token")
	if informado == "" || subtle.ConstantTimeCompare([]byte(informado), []byte(m.cfg.TokenDeSetup)) != 1 {
		return errSetupTokenInvalido
	}
	if inicializado, err := m.empresas.existe(ctx, dynamo.Global("SISTEMA")); err != nil || inicializado {
		if err != nil {
			return err
		}
		return errJaInicializado
	}

	cnpj := SomenteDigitos(pedido.Empresa.Cnpj)
	if !CnpjValido(cnpj) {
		return errCnpjInvalido(pedido.Empresa.Cnpj)
	}
	email, err := NormalizarEmail(pedido.Admin.Email)
	if err != nil {
		return err
	}
	login := SugerirLogin(pedido.Admin.Nome)
	if strings.TrimSpace(pedido.Admin.Usuario) != "" {
		if login, err = NormalizarLogin(pedido.Admin.Usuario); err != nil {
			return err
		}
	}
	if err := exigirTamanhoMaximoDaSenha(pedido.Admin.Senha); err != nil {
		return err
	}
	hash, err := m.senhas.codificar(pedido.Admin.Senha)
	if err != nil {
		return err
	}
	agora := m.relogio.Agora().UnixMilli()
	idDaEmpresa := uuid.New()
	empresa := Empresa{
		ID: idDaEmpresa.String(), RazaoSocial: strings.TrimSpace(pedido.Empresa.RazaoSocial),
		NomeFantasia: strings.TrimSpace(pedido.Empresa.NomeFantasia), Cnpj: cnpj, Situacao: EmpresaAtiva, CriadaEm: agora,
	}
	// E-mail confirmado: o setup roda uma vez, por quem instala a plataforma.
	operador := Usuario{
		ID: uuid.NewString(), Tipo: auth.TipoOperador, Nome: strings.TrimSpace(pedido.Admin.Nome), Login: login, Email: email,
		SenhaHash: hash, Acessos: NormalizarAcessos(catalogo.TodosOsAcessos()), Situacao: UsuarioAtivo,
		CriadoEm: agora, EmailConfirmadoEm: agora,
	}
	nova, err := m.licencasDaEmpresaNova(ctx, tenant.DoCadastro(idDaEmpresa), pedido.Modulos)
	if err != nil {
		return err
	}

	// O domínio livre pode ser tomado entre a leitura e a gravação: tenta de novo com o próximo.
	for tentativa := 0; ; tentativa++ {
		if empresa.Dominio, err = m.empresas.dominioLivre(ctx, empresa.RazaoSocial); err != nil {
			return err
		}
		err = m.gravarSetup(r, empresa, tenant.DoCadastro(idDaEmpresa), operador, nova.Itens...)
		if !errors.Is(err, errDominioOcupado) || tentativa == 3 {
			break
		}
	}
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, respostaDoSetup{EmpresaID: empresa.ID, Usuario: login, Email: email, Modulos: nova.Modulos})
}

var errDominioOcupado = errors.New("domínio ocupado")

func (m *Modulo) gravarSetup(r *http.Request, empresa Empresa, id tenant.EmpresaID, operador Usuario, licencas ...types.TransactWriteItem) error {
	marca := chave(dynamo.Global("SISTEMA"), "META")
	marca["inicializadoEm"] = numero(empresa.CriadaEm)
	itens := []types.TransactWriteItem{{Put: &types.Put{
		TableName: aws.String(m.tabela), Item: marca, ConditionExpression: aws.String("attribute_not_exists(PK)"),
	}}}
	daEmpresa, posicoes, err := m.empresas.itensParaCriar(empresa, id)
	if err != nil {
		return err
	}
	posicoes = posicoes.deslocadas(len(itens))
	doUsuario, err := m.usuarios.itensParaCriar(operador)
	if err != nil {
		return err
	}
	// O operador não tem empresa: só a empresa entra na trilha (a trilha pula o registro sem empresa).
	trilha, err := m.itensDaTrilha(m.registroDaEmpresa(r.Context(), nil, &empresa), m.registroDoUsuario(r.Context(), nil, &operador))
	if err != nil {
		return err
	}
	itens = append(append(append(append(itens, daEmpresa...), doUsuario...), licencas...), trilha...)
	_, err = m.c.Transacao(r.Context(), &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	// Qual condição falhou, pela posição: 0 marca, depois o CNPJ e o domínio, depois os do usuário.
	switch i := indiceRecusado(err); i {
	case -1:
		return err
	case 0:
		return errJaInicializado
	case posicoes.cnpj:
		return errCnpjJaCadastrado(empresa.Cnpj)
	case posicoes.dominio:
		return errDominioOcupado
	default:
		return errDeUnicidade(itens, i, operador)
	}
}

// indiceRecusado é a posição do item cuja condição recusou a transação; -1 se não foi isso.
func indiceRecusado(err error) int {
	var cancelada *types.TransactionCanceledException
	if errors.As(err, &cancelada) {
		for i, motivo := range cancelada.CancellationReasons {
			if aws.ToString(motivo.Code) == "ConditionalCheckFailed" {
				return i
			}
		}
	}
	return -1
}
