package financeiro

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Régua de cobrança: e-mails ao CLIENTE das contas a receber, antes, no dia e depois do vencimento, com o texto e o
// "Como pagar" da empresa. Só e-mail (sem boleto, Pix gerado ou WhatsApp). A configuração é um item por empresa
// (`REGUA`); cada envio é um item `COBRANCA#<conta>#<passo>` gravado com attribute_not_exists, que é o histórico e a
// trava contra mandar o mesmo passo duas vezes. A rotina diária acha as empresas com a régua ligada pelo GSI5.

const (
	skRegua = "REGUA"
	// enviosPorDia é o teto de e-mails da régua por empresa num dia (o resto fica para o dia seguinte).
	enviosPorDia      = 200
	maximoDePassos    = 6
	maximoDeDiasRegua = 60
	assuntoPadrao     = "{empresa}: lembrete da conta de {valor} ({vencimento})"
	textoPadrao       = "Olá, {cliente}.\n\nEste é um lembrete da conta \"{descricao}\", no valor de {valor}, que {prazo}.\n\n" +
		"Se já pagou, desconsidere esta mensagem.\n\nObrigado,\n{empresa}"
)

// Regua é a configuração da régua de cobrança da empresa.
type Regua struct {
	Ligada     bool   `dynamodbav:"ligada"`
	DiasAntes  []int  `dynamodbav:"diasAntes"`
	NoDia      bool   `dynamodbav:"noDia"`
	DiasDepois []int  `dynamodbav:"diasDepois"`
	Assunto    string `dynamodbav:"assunto"`
	Texto      string `dynamodbav:"texto"`
	ComoPagar  string `dynamodbav:"comoPagar,omitempty"`
	Versao     int64  `dynamodbav:"versao"`
}

func reguaPadrao() Regua {
	return Regua{DiasAntes: []int{3, 1}, NoDia: true, DiasDepois: []int{1, 5, 15}, Assunto: assuntoPadrao,
		Texto: textoPadrao, Versao: -1}
}

// EnvioDaCobranca é um e-mail da régua mandado para uma conta.
type EnvioDaCobranca struct {
	ContaID   string `dynamodbav:"contaId"`
	Passo     string `dynamodbav:"passo"`
	Data      string `dynamodbav:"data"`
	Para      string `dynamodbav:"para"`
	Assunto   string `dynamodbav:"assunto"`
	EnviadoEm int64  `dynamodbav:"enviadoEm"`
}

func skCobranca(conta, passo string) string { return "COBRANCA#" + conta + "#" + passo }

// passo é um momento da régua: dias em relação ao vencimento (negativo = antes).
type passo struct {
	nome   string
	offset int
}

func (r Regua) passos() []passo {
	var ps []passo
	for _, d := range r.DiasAntes {
		ps = append(ps, passo{"ANTES_" + strconv.Itoa(d), -d})
	}
	if r.NoDia {
		ps = append(ps, passo{"NO_DIA", 0})
	}
	for _, d := range r.DiasDepois {
		ps = append(ps, passo{"DEPOIS_" + strconv.Itoa(d), d})
	}
	sort.Slice(ps, func(i, j int) bool { return ps[i].offset < ps[j].offset })
	return ps
}

// passoDevido é o passo mais recente cujo dia já chegou (atraso = hoje − vencimento, em dias). Um dia sem rotina não
// perde a cobrança: no dia seguinte vai o passo que ficou para trás, uma vez só.
func (r Regua) passoDevido(atraso int) (passo, bool) {
	var achado passo
	ok := false
	for _, p := range r.passos() {
		if p.offset <= atraso {
			achado, ok = p, true
		}
	}
	return achado, ok
}

func (m *Modulo) regua(ctx context.Context, e tenant.EmpresaID) (Regua, error) {
	r := reguaPadrao()
	_, err := m.obter(ctx, e, skRegua, &r)
	return r, err
}

type respostaDaRegua struct {
	Ligada     bool   `json:"ligada"`
	DiasAntes  []int  `json:"diasAntes"`
	NoDia      bool   `json:"noDia"`
	DiasDepois []int  `json:"diasDepois"`
	Assunto    string `json:"assunto"`
	Texto      string `json:"texto"`
	ComoPagar  string `json:"comoPagar"`
	Versao     int64  `json:"versao"`
}

func deRegua(r Regua) respostaDaRegua {
	return respostaDaRegua{Ligada: r.Ligada, DiasAntes: append([]int{}, r.DiasAntes...), NoDia: r.NoDia,
		DiasDepois: append([]int{}, r.DiasDepois...), Assunto: r.Assunto, Texto: r.Texto, ComoPagar: r.ComoPagar,
		Versao: r.Versao}
}

func (m *Modulo) consultarRegua(w http.ResponseWriter, r *http.Request) error {
	regua, err := m.regua(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, deRegua(regua))
}

type pedidoDeRegua struct {
	Ligada     *bool  `json:"ligada" validate:"required" msg:"required:ligada é obrigatório"`
	DiasAntes  []int  `json:"diasAntes"`
	NoDia      *bool  `json:"noDia"`
	DiasDepois []int  `json:"diasDepois"`
	Assunto    string `json:"assunto" validate:"max=200" msg:"max:assunto deve ter no máximo 200 caracteres"`
	Texto      string `json:"texto" validate:"max=4000" msg:"max:texto deve ter no máximo 4000 caracteres"`
	ComoPagar  string `json:"comoPagar" validate:"max=2000" msg:"max:como pagar deve ter no máximo 2000 caracteres"`
	Versao     *int64 `json:"versao"`
}

// dias confere uma lista de dias (1 a 60, sem repetir) e a devolve em ordem decrescente (o mais longe primeiro).
func diasDaRegua(dias []int, nome string) ([]int, error) {
	vistos := map[int]bool{}
	out := []int{}
	for _, d := range dias {
		if d < 1 || d > maximoDeDiasRegua {
			return nil, regra("REGUA_INVALIDA", "Os dias "+nome+" vão de 1 a "+strconv.Itoa(maximoDeDiasRegua)+".")
		}
		if !vistos[d] {
			vistos[d] = true
			out = append(out, d)
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(out)))
	return out, nil
}

// definirRegua grava a configuração inteira (PUT substitui; assunto e texto vazios voltam ao padrão).
func (m *Modulo) definirRegua(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeRegua
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	atual, err := m.regua(ctx, e)
	if err != nil {
		return err
	}
	if atual.Versao >= 0 {
		if err := exigirVersao(p.Versao, atual.Versao); err != nil {
			return err
		}
	}
	nova := Regua{Ligada: *p.Ligada, NoDia: p.NoDia == nil || *p.NoDia, Assunto: strings.TrimSpace(p.Assunto),
		Texto: strings.TrimSpace(p.Texto), ComoPagar: strings.TrimSpace(p.ComoPagar), Versao: atual.Versao + 1}
	if nova.DiasAntes, err = diasDaRegua(p.DiasAntes, "antes do vencimento"); err != nil {
		return err
	}
	if nova.DiasDepois, err = diasDaRegua(p.DiasDepois, "depois do vencimento"); err != nil {
		return err
	}
	if len(nova.passos()) > maximoDePassos {
		return regra("REGUA_INVALIDA", "A régua tem no máximo "+strconv.Itoa(maximoDePassos)+" e-mails por conta.")
	}
	if nova.Ligada && len(nova.passos()) == 0 {
		return regra("REGUA_INVALIDA", "Escolha ao menos um momento para o e-mail.")
	}
	if nova.Assunto == "" {
		nova.Assunto = assuntoPadrao
	}
	if nova.Texto == "" {
		nova.Texto = textoPadrao
	}
	extras := map[string]string{}
	if nova.Ligada {
		_, gpk, gsk := dynamo.Indice(5)
		extras[gpk], extras[gsk] = pkDasRotinas("REGUA"), e.String()
	}
	item, err := m.item(e, skRegua, nova, extras)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	if atual.Versao < 0 {
		t.gravar(item, naoExiste, nil)
	} else {
		cond, valores := versaoIgual(atual.Versao)
		t.gravar(item, cond, valores)
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	return web.JSON(w, http.StatusOK, deRegua(nova))
}

// ---------------------------------------------------------------------------------------------------------------
// Por conta: desligar e o histórico

type respostaDoEnvio struct {
	Passo     string   `json:"passo"`
	Data      Data     `json:"data"`
	Para      string   `json:"para"`
	Assunto   string   `json:"assunto"`
	EnviadoEm Instante `json:"enviadoEm"`
}

type respostaDaCobrancaDaConta struct {
	ReguaLigada bool              `json:"reguaLigada"`
	Desligada   bool              `json:"desligada"`
	Email       *string           `json:"email"`
	Envios      []respostaDoEnvio `json:"envios"`
}

// cobrancaDaConta devolve o estado da régua na conta (se a empresa ligou, se a conta desligou, o e-mail do cliente)
// e os e-mails já mandados, do mais antigo para o mais novo.
func (m *Modulo) cobrancaDaConta(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	c, ok, err := m.conta(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroContaNaoEncontrada(id)
	}
	return m.responderCobranca(ctx, w, e, c)
}

func (m *Modulo) responderCobranca(ctx context.Context, w http.ResponseWriter, e tenant.EmpresaID, c Conta) error {
	regua, err := m.regua(ctx, e)
	if err != nil {
		return err
	}
	itens, err := m.doTipo(ctx, e, "COBRANCA#"+c.ID+"#")
	if err != nil {
		return err
	}
	var envios []EnvioDaCobranca
	if err := attributevalue.UnmarshalListOfMaps(itens, &envios); err != nil {
		return err
	}
	sort.Slice(envios, func(i, j int) bool { return envios[i].EnviadoEm < envios[j].EnviadoEm })
	resposta := respostaDaCobrancaDaConta{ReguaLigada: regua.Ligada, Desligada: c.SemRegua, Envios: []respostaDoEnvio{}}
	if c.FornecedorOuClienteID != "" {
		if f, ok, err := m.fornecedorOuCliente(ctx, e, c.FornecedorOuClienteID); err != nil {
			return err
		} else if ok {
			resposta.Email = nulo(f.Email)
		}
	}
	for _, x := range envios {
		resposta.Envios = append(resposta.Envios, respostaDoEnvio{Passo: x.Passo, Data: dataGravada(x.Data), Para: x.Para,
			Assunto: x.Assunto, EnviadoEm: Instante(x.EnviadoEm)})
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type pedidoDeCobrancaDaConta struct {
	Desligada *bool `json:"desligada" validate:"required" msg:"required:desligada é obrigatório"`
}

// definirCobrancaDaConta liga ou desliga a régua numa conta a receber (sem mexer na versão da conta).
func (m *Modulo) definirCobrancaDaConta(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var p pedidoDeCobrancaDaConta
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	c, ok, err := m.conta(ctx, e, id)
	if err != nil {
		return err
	}
	if !ok {
		return erroContaNaoEncontrada(id)
	}
	if c.Tipo != Receita || c.ehFatura() {
		return regra("REGUA_SO_NA_RECEITA", "A régua de cobrança vale só para as contas a receber.")
	}
	expressao := "REMOVE semRegua"
	var valores map[string]types.AttributeValue
	if *p.Desligada {
		expressao, valores = "SET semRegua = :v", map[string]types.AttributeValue{":v": &types.AttributeValueMemberBOOL{Value: true}}
	}
	t := m.novaTransacao()
	t.atualizar(m.chave(e, skConta(c.DataVencimento, c.ID)), expressao, "attribute_exists(PK)", nil, valores)
	if err := m.executar(ctx, t); err != nil {
		return err
	}
	c.SemRegua = *p.Desligada
	return m.responderCobranca(ctx, w, e, c)
}

// ---------------------------------------------------------------------------------------------------------------
// Rotina diária

// EnviarCobrancas é a rotina das 8h: para cada empresa com a régua ligada (e a licença vigente), manda a cada cliente
// com e-mail o passo devido de cada conta a receber em aberto que não desligou a régua. Devolve quantos e-mails.
func (m *Modulo) EnviarCobrancas(ctx context.Context) (int, error) {
	itens, err := m.doIndice(ctx, 5, pkDasRotinas("REGUA"), "", 0)
	if err != nil {
		return 0, err
	}
	enviados := 0
	for _, item := range itens {
		var chave struct {
			SK string `dynamodbav:"GSI5SK"`
		}
		if err := attributevalue.UnmarshalMap(item, &chave); err != nil {
			return enviados, err
		}
		id, err := uuid.Parse(chave.SK)
		if err != nil {
			continue
		}
		n, err := m.cobrarEmpresa(ctx, tenant.DaRotina(id))
		enviados += n
		if err != nil {
			return enviados, err
		}
	}
	return enviados, nil
}

func (m *Modulo) cobrarEmpresa(ctx context.Context, e tenant.EmpresaID) (int, error) {
	regua, err := m.regua(ctx, e)
	if err != nil || !regua.Ligada || m.correio == nil {
		return 0, err
	}
	if licenciada, err := m.licencas.Vigente(ctx, e, Codigo); err != nil || !licenciada {
		return 0, err
	}
	ps := regua.passos()
	if len(ps) == 0 {
		return 0, nil
	}
	hoje := m.hoje()
	// do vencimento mais antigo que ainda pode ter um passo (o último, com uma semana de folga) ao mais distante
	de := hoje.MaisDias(-(ps[len(ps)-1].offset + 7))
	ate := hoje.MaisDias(-ps[0].offset)
	contas, err := m.pendentesEntre(ctx, e, de, ate)
	if err != nil {
		return 0, err
	}
	empresaNome := ""
	if d, ok, err := m.empresas.Dados(ctx, e); err != nil {
		return 0, err
	} else if ok {
		empresaNome = d.NomeFantasia
		if empresaNome == "" {
			empresaNome = d.RazaoSocial
		}
	}
	clientes := map[string]FornecedorOuCliente{}
	enviados := 0
	for _, c := range contas {
		if enviados >= enviosPorDia {
			break
		}
		if c.Tipo != Receita || c.Situacao != Pendente || c.ehFatura() || c.SemRegua || c.FornecedorOuClienteID == "" {
			continue
		}
		venc := dataGravada(c.DataVencimento)
		atraso := int(hoje.t.Sub(venc.t) / (24 * time.Hour))
		p, ok := regua.passoDevido(atraso)
		if !ok {
			continue
		}
		cliente, achado := clientes[c.FornecedorOuClienteID]
		if !achado {
			f, existe, err := m.fornecedorOuCliente(ctx, e, c.FornecedorOuClienteID)
			if err != nil {
				return enviados, err
			}
			if existe {
				cliente = f
			}
			clientes[c.FornecedorOuClienteID] = cliente
		}
		if cliente.Email == "" || !cliente.Ativa {
			continue
		}
		enviou, err := m.cobrar(ctx, e, regua, c, p, cliente, empresaNome, atraso, hoje)
		if err != nil {
			return enviados, err
		}
		if enviou {
			enviados++
		}
	}
	return enviados, nil
}

// cobrar grava o envio (só se o passo ainda não saiu para a conta) e manda o e-mail. A gravação vem antes: se o
// e-mail falhar, o passo não se repete (melhor um lembrete a menos do que dois iguais); o erro sobe para o log.
func (m *Modulo) cobrar(ctx context.Context, e tenant.EmpresaID, r Regua, c Conta, p passo, cliente FornecedorOuCliente,
	empresaNome string, atraso int, hoje Data) (bool, error) {
	valores := variaveisDaCobranca(c, cliente.Nome, empresaNome, atraso)
	assunto := preencherTexto(r.Assunto, valores)
	envio := EnvioDaCobranca{ContaID: c.ID, Passo: p.nome, Data: hoje.String(), Para: cliente.Email, Assunto: assunto,
		EnviadoEm: m.agora().UnixMilli()}
	item, err := m.item(e, skCobranca(c.ID, p.nome), envio, nil)
	if err != nil {
		return false, err
	}
	t := m.novaTransacao()
	t.gravar(item, naoExiste, nil)
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return false, nil
		}
		return false, err
	}
	corpo := corpoDaCobranca(preencherTexto(r.Texto, valores), r.ComoPagar)
	return true, m.correio.Enviar(ctx, cliente.Email, assunto, corpo)
}

// pendentesEntre lê as pendentes (GSI3) com vencimento de `de` a `ate`.
func (m *Modulo) pendentesEntre(ctx context.Context, e tenant.EmpresaID, de, ate Data) ([]Conta, error) {
	nome, pk, sk := dynamo.Indice(3)
	itens, err := m.consultar(ctx, &dynamodb.QueryInput{
		IndexName:              aws.String(nome),
		KeyConditionExpression: aws.String(pk + " = :pk AND " + sk + " BETWEEN :de AND :ate"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": s(pkPendentes(e)), ":de": s(de.String()), ":ate": s(ate.String() + "#~"),
		},
	})
	if err != nil {
		return nil, err
	}
	var lista []Conta
	return lista, attributevalue.UnmarshalListOfMaps(itens, &lista)
}

// variaveisDaCobranca são os valores de {cliente}, {valor}, {vencimento}, {descricao}, {empresa} e {prazo}.
func variaveisDaCobranca(c Conta, cliente, empresaNome string, atraso int) map[string]string {
	prazo := "vence hoje"
	switch {
	case atraso < -1:
		prazo = "vence em " + strconv.Itoa(-atraso) + " dias, em " + dataNaPlanilha(c.DataVencimento)
	case atraso == -1:
		prazo = "vence amanhã, em " + dataNaPlanilha(c.DataVencimento)
	case atraso == 1:
		prazo = "venceu ontem, em " + dataNaPlanilha(c.DataVencimento)
	case atraso > 1:
		prazo = "venceu há " + strconv.Itoa(atraso) + " dias, em " + dataNaPlanilha(c.DataVencimento)
	}
	if empresaNome == "" {
		empresaNome = "a empresa"
	}
	return map[string]string{"cliente": cliente, "valor": c.liquido().reais(), "vencimento": dataNaPlanilha(c.DataVencimento),
		"descricao": c.Descricao, "empresa": empresaNome, "prazo": prazo}
}

// preencherTexto troca as variáveis {nome}; desconhecida fica como está.
func preencherTexto(texto string, valores map[string]string) string {
	pares := make([]string, 0, len(valores)*2)
	for k, v := range valores {
		pares = append(pares, "{"+k+"}", v)
	}
	return strings.NewReplacer(pares...).Replace(texto)
}

func paragrafos(texto string) string {
	var b strings.Builder
	for _, p := range strings.Split(strings.ReplaceAll(texto, "\r\n", "\n"), "\n\n") {
		if strings.TrimSpace(p) == "" {
			continue
		}
		b.WriteString("<p>" + strings.ReplaceAll(escapar(strings.TrimSpace(p)), "\n", "<br>") + "</p>")
	}
	return b.String()
}

func corpoDaCobranca(texto, comoPagar string) string {
	corpo := paragrafos(texto)
	if strings.TrimSpace(comoPagar) != "" {
		corpo += "<p><b>Como pagar</b></p>" + paragrafos(comoPagar)
	}
	return corpo
}
