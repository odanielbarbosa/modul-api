package financeiro

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

const (
	diasPadraoDoAviso   = 3
	maximoDeDiasDoAviso = 30
	itensNoEmail        = 30
)

// Aviso é a escolha de cada pessoa sobre o e-mail diário das contas a vencer.
type Aviso struct {
	UsuarioID          string `dynamodbav:"usuarioId"`
	ReceberPorEmail    bool   `dynamodbav:"receberPorEmail"`
	DiasDeAntecedencia int    `dynamodbav:"diasDeAntecedencia"`
	UltimoEnvio        string `dynamodbav:"ultimoEnvio,omitempty"`
	CriadoEm           int64  `dynamodbav:"criadoEm"`
	Versao             int64  `dynamodbav:"versao"`
}

func skAviso(usuario string) string { return "AVISO#" + usuario }

type respostaDoAviso struct {
	ReceberPorEmail    bool `json:"receberPorEmail"`
	DiasDeAntecedencia int  `json:"diasDeAntecedencia"`
}

func (m *Modulo) aviso(ctx context.Context, e tenant.EmpresaID, usuario string) (Aviso, error) {
	a := Aviso{UsuarioID: usuario, DiasDeAntecedencia: diasPadraoDoAviso, CriadoEm: m.agora().UnixMilli(), Versao: -1}
	_, err := m.obter(ctx, e, skAviso(usuario), &a)
	return a, err
}

func usuarioDaRequisicao(r *http.Request) string {
	u, _ := auth.UsuarioDoContexto(r.Context())
	return u.ID.String()
}

func (m *Modulo) consultarMeuAviso(w http.ResponseWriter, r *http.Request) error {
	a, err := m.aviso(r.Context(), empresa(r), usuarioDaRequisicao(r))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDoAviso{a.ReceberPorEmail, a.DiasDeAntecedencia})
}

type pedidoDeAviso struct {
	ReceberPorEmail    *bool `json:"receberPorEmail" validate:"required" msg:"required:receberPorEmail é obrigatório"`
	DiasDeAntecedencia *int  `json:"diasDeAntecedencia" validate:"omitempty,min=0,max=30" msg:"min,max:antecedência de 0 a 30 dias"`
}

// definirMeuAviso liga ou desliga o aviso de quem está logado; sem dias, mantém os atuais (padrão 3).
func (m *Modulo) definirMeuAviso(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeAviso
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	e := empresa(r)
	usuario := usuarioDaRequisicao(r)
	ctx := r.Context()
	a, err := m.aviso(ctx, e, usuario)
	if err != nil {
		return err
	}
	lida := a.Versao
	antes := a
	a.ReceberPorEmail = *p.ReceberPorEmail
	if p.DiasDeAntecedencia != nil {
		if *p.DiasDeAntecedencia < 0 || *p.DiasDeAntecedencia > maximoDeDiasDoAviso {
			return dadosInvalidos("Antecedência deve ser de 0 a " + strconv.Itoa(maximoDeDiasDoAviso) + " dias.")
		}
		a.DiasDeAntecedencia = *p.DiasDeAntecedencia
	}
	a.Versao = lida + 1
	extras := map[string]string{}
	if a.ReceberPorEmail {
		_, gpk, gsk := dynamo.Indice(5)
		extras[gpk], extras[gsk] = pkDasRotinas("AVISOS"), e.String()+"#"+usuario
	}
	item, err := m.item(e, skAviso(usuario), a, extras)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	if lida < 0 {
		t.gravar(item, naoExiste, nil)
	} else {
		cond, valores := versaoIgual(lida)
		t.gravar(item, cond, valores)
	}
	var camposAntes campos
	if lida >= 0 {
		camposAntes = camposDoAviso(antes)
	}
	// no Go o aviso não tem id próprio: a chave é o usuário (um aviso por pessoa na empresa)
	if err := m.auditar(ctx, t, e, entAviso, usuario, camposAntes, camposDoAviso(a)); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDoAviso{a.ReceberPorEmail, a.DiasDeAntecedencia})
}

// ---------------------------------------------------------------------------------------------------------------
// Rotina diária

// EnviarAvisos é a rotina das 7h10: para cada aviso ligado que ainda não saiu hoje, manda as contas pendentes até
// hoje + a antecedência (atrasadas e recorrentes inclusive) a quem ainda pode ver o Financeiro. Devolve quantos e-mails.
func (m *Modulo) EnviarAvisos(ctx context.Context) (int, error) {
	itens, err := m.doIndice(ctx, 5, pkDasRotinas("AVISOS"), "", 0)
	if err != nil {
		return 0, err
	}
	hoje := m.hoje()
	enviados := 0
	for _, item := range itens {
		var chave struct {
			SK string `dynamodbav:"GSI5SK"`
		}
		if err := attributevalue.UnmarshalMap(item, &chave); err != nil {
			return enviados, err
		}
		empresaTexto, usuario, ok := strings.Cut(chave.SK, "#")
		id, err := uuid.Parse(empresaTexto)
		if !ok || err != nil {
			continue
		}
		e := tenant.DaRotina(id)
		enviou, err := m.enviarAviso(ctx, e, usuario, hoje)
		if err != nil {
			return enviados, err
		}
		if enviou {
			enviados++
		}
	}
	return enviados, nil
}

func (m *Modulo) enviarAviso(ctx context.Context, e tenant.EmpresaID, usuario string, hoje Data) (bool, error) {
	var a Aviso
	ok, err := m.obter(ctx, e, skAviso(usuario), &a)
	if err != nil || !ok || !a.ReceberPorEmail || a.UltimoEnvio == hoje.String() {
		return false, err
	}
	if licenciada, err := m.licencas.Vigente(ctx, e, Codigo); err != nil || !licenciada {
		return false, err
	}
	email, err := m.emailDoAviso(ctx, e, usuario)
	if err != nil {
		return false, err
	}
	contas, err := m.emAbertoAte(ctx, e, hoje.MaisDias(a.DiasDeAntecedencia), itensNoEmail+1)
	if err != nil {
		return false, err
	}
	enviou := false
	if email != "" && len(contas) > 0 && m.correio != nil {
		if err := m.correio.Enviar(ctx, email, assuntoDoAviso(contas, hoje), m.corpoDoAviso(contas, hoje)); err != nil {
			return false, err
		}
		enviou = true
	}
	// marca o envio com a trilha (sem usuário: é a rotina, como no Java), na mesma transação
	t := m.novaTransacao()
	t.atualizar(m.chave(e, skAviso(usuario)), "SET ultimoEnvio = :hoje", "attribute_exists(PK)", nil,
		map[string]types.AttributeValue{":hoje": s(hoje.String())})
	depois := a
	depois.UltimoEnvio = hoje.String()
	if err := m.auditar(ctx, t, e, entAviso, usuario, camposDoAviso(a), camposDoAviso(depois)); err != nil {
		return enviou, err
	}
	err = m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		err = nil
	}
	return enviou, err
}

// emailDoAviso é o e-mail de quem ligou o aviso, se ainda está ativo, na mesma empresa e pode ver o módulo.
func (m *Modulo) emailDoAviso(ctx context.Context, e tenant.EmpresaID, usuario string) (string, error) {
	d, ok, err := m.usuarios.Buscar(ctx, e, usuario)
	if err != nil || !ok || !d.Ativo || d.EmpresaID != e.String() {
		return "", err
	}
	for _, acesso := range d.Acessos {
		if acesso == AcessoVisualizar {
			return d.Email, nil
		}
	}
	return "", nil
}

// pendentesAte lê o índice das pendentes (GSI3), por vencimento e número.
func (m *Modulo) pendentesAte(ctx context.Context, e tenant.EmpresaID, ate Data, limite int32) ([]Conta, error) {
	nome, pk, sk := dynamo.Indice(3)
	itens, err := m.consultar(ctx, &dynamodb.QueryInput{
		IndexName:              aws.String(nome),
		KeyConditionExpression: aws.String(pk + " = :pk AND " + sk + " <= :ate"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(pkPendentes(e)), ":ate": s(ate.String() + "#~"),
		},
		Limit: aws.Int32(limite),
	})
	if err != nil {
		return nil, err
	}
	if len(itens) > int(limite) {
		itens = itens[:limite]
	}
	var lista []Conta
	return lista, attributevalue.UnmarshalListOfMaps(itens, &lista)
}

func assuntoDoAviso(contas []Conta, hoje Data) string {
	atrasadas := 0
	for _, c := range contas {
		if dataGravada(c.DataVencimento).Antes(hoje) {
			atrasadas++
		}
	}
	mais := strconv.Itoa(len(contas))
	if len(contas) > itensNoEmail {
		mais = "mais de " + strconv.Itoa(itensNoEmail)
	}
	if atrasadas == 0 {
		return "Contas: " + mais + " a vencer nos próximos dias"
	}
	assunto := "Contas: " + mais + " a vencer ou atrasadas (" + strconv.Itoa(atrasadas)
	if atrasadas > itensNoEmail {
		assunto += "+"
	}
	assunto += " atrasada"
	if atrasadas != 1 {
		assunto += "s"
	}
	return assunto + ")"
}

func escapar(texto string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;").Replace(texto)
}

func (m *Modulo) corpoDoAviso(contas []Conta, hoje Data) string {
	var b strings.Builder
	b.WriteString(`<p>Estas contas estão pendentes no ModuLIA:</p><table cellpadding="4" style="border-collapse:collapse">`)
	b.WriteString(`<tr><th align="left">Vencimento</th><th align="left">Conta</th><th align="left">Tipo</th><th align="right">Valor</th></tr>`)
	var aPagar, aReceber Dinheiro
	for _, c := range contas[:min(len(contas), itensNoEmail)] {
		venc := dataGravada(c.DataVencimento)
		despesa := c.Tipo == Despesa
		if despesa {
			aPagar += c.liquido()
		} else {
			aReceber += c.liquido()
		}
		b.WriteString("<tr><td>" + dataNaPlanilha(c.DataVencimento))
		if venc.Antes(hoje) {
			b.WriteString(` <b style="color:#b42318">atrasada</b>`)
		}
		if venc.Igual(hoje) {
			b.WriteString(" <b>hoje</b>")
		}
		b.WriteString("</td><td>" + escapar(c.Descricao))
		if c.FornecedorOuClienteID != "" {
			b.WriteString(" — " + escapar(c.FornecedorOuClienteNome))
		}
		tipo := "A receber"
		if despesa {
			tipo = "A pagar"
		}
		b.WriteString(`</td><td>` + tipo + `</td><td align="right">` + c.liquido().reais() + "</td></tr>")
	}
	b.WriteString("</table>")
	if len(contas) > itensNoEmail {
		b.WriteString("<p>E mais contas: veja todas no ModuLIA.</p>")
	}
	url := strings.TrimRight(m.cfg.URLDoApp, "/") + "/financeiro/contas"
	b.WriteString("<p>A pagar: <b>" + aPagar.reais() + "</b> · A receber: <b>" + aReceber.reais() + "</b></p>")
	b.WriteString(`<p><a href="` + url + `">Abrir as contas</a></p>`)
	b.WriteString(`<p style="color:#667085;font-size:12px">Você recebe este aviso porque ligou o aviso de ` +
		"contas a vencer no Financeiro. Para parar, desligue lá em Contas.</p>")
	return b.String()
}
