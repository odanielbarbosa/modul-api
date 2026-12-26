package comercial

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Etapas do funil, na ordem do funil. CLIENTE e DESCARTADO encerram (sem próximo contato).
const (
	EtapaNovo        = "NOVO"
	EtapaContatado   = "CONTATADO"
	EtapaInteressado = "INTERESSADO"
	EtapaCliente     = "CLIENTE"
	EtapaDescartado  = "DESCARTADO"
)

var etapas = []string{EtapaNovo, EtapaContatado, EtapaInteressado, EtapaCliente, EtapaDescartado}

func encerrada(etapa string) bool { return etapa == EtapaCliente || etapa == EtapaDescartado }

// etapaDe é o Etapas.de do Java: sem diferença de maiúsculas; desconhecida → 422 COMERCIAL.DADOS_INVALIDOS.
func etapaDe(texto string) (string, error) {
	e := strings.ToUpper(strings.TrimSpace(texto))
	for _, v := range etapas {
		if v == e {
			return v, nil
		}
	}
	return "", dadosInvalidos("Etapa inválida: " + texto + ". Use " + strings.Join(etapas, ", ") + ".")
}

const tamanhoMaximoAnotacoes = 2000

// Empresa é a foto da empresa na base pública (só a pessoa jurídica; sócios ficam de fora): o EmpresaDaBase do Java.
// Vazio = nulo; MunicipioIBGE zero = nulo.
type Empresa struct {
	CNPJ          string `dynamodbav:"cnpj"`
	RazaoSocial   string `dynamodbav:"razaoSocial"`
	NomeFantasia  string `dynamodbav:"nomeFantasia,omitempty"`
	CnaeCodigo    string `dynamodbav:"cnaeCodigo,omitempty"`
	CnaeDescricao string `dynamodbav:"cnaeDescricao,omitempty"`
	Municipio     string `dynamodbav:"municipio,omitempty"`
	MunicipioIBGE int    `dynamodbav:"municipioIbge,omitempty"`
	UF            string `dynamodbav:"uf,omitempty"`
	Telefone      string `dynamodbav:"telefone,omitempty"`
	Email         string `dynamodbav:"email,omitempty"`
	Porte         string `dynamodbav:"porte,omitempty"`
	DataAbertura  string `dynamodbav:"dataAbertura,omitempty"`
	Ativa         bool   `dynamodbav:"ativa"`
	// CapitalSocial em reais; MEI = optante hoje. Zero e falso também quando a base não informa.
	CapitalSocial int64 `dynamodbav:"capitalSocial,omitempty"`
	MEI           bool  `dynamodbav:"mei,omitempty"`
}

var (
	padraoDoCnae = regexp.MustCompile(`^\d{7}$`)
	padraoDaUF   = regexp.MustCompile(`^[A-Za-z]{2}$`)
)

// normalizada é o construtor do EmpresaDaBase: corta os textos no tamanho das colunas (a fonte é de terceiro), razão
// social vazia vira o CNPJ formatado, CNAE fora de 7 dígitos e UF fora de 2 letras viram nulos.
func (e Empresa) normalizada() Empresa {
	e.RazaoSocial = cortar(e.RazaoSocial, 200)
	if e.RazaoSocial == "" {
		e.RazaoSocial = cnpjFormatado(e.CNPJ)
	}
	e.NomeFantasia = cortar(e.NomeFantasia, 200)
	if !padraoDoCnae.MatchString(e.CnaeCodigo) {
		e.CnaeCodigo = ""
	}
	e.CnaeDescricao = cortar(e.CnaeDescricao, 300)
	e.Municipio = cortar(e.Municipio, 120)
	uf := strings.TrimSpace(e.UF)
	if padraoDaUF.MatchString(uf) {
		e.UF = strings.ToUpper(uf)
	} else {
		e.UF = ""
	}
	e.Telefone = cortar(e.Telefone, 40)
	e.Email = cortar(e.Email, 200)
	e.Porte = cortar(e.Porte, 60)
	return e
}

// Lead é o item SK = LEAD#<id>: a foto da empresa e o acompanhamento do funil. Vazio = nulo.
type Lead struct {
	ID string `dynamodbav:"id"`
	Empresa
	Etapa          string `dynamodbav:"etapa"`
	Anotacoes      string `dynamodbav:"anotacoes,omitempty"`
	ProximoContato string `dynamodbav:"proximoContato,omitempty"`
	Instagram      string `dynamodbav:"instagram,omitempty"`
	Whatsapp       string `dynamodbav:"whatsapp,omitempty"`
	// Origem: RECEITA (a busca) ou onde o dono achou a empresa cadastrada à mão, sem CNPJ (origensManuais).
	Origem   string `dynamodbav:"origem,omitempty"`
	CriadoEm int64  `dynamodbav:"criadoEm"`
	Versao   int64  `dynamodbav:"versao"`
}

func skLead(id string) string   { return "LEAD#" + id }
func skCnpj(cnpj string) string { return "CNPJ#" + cnpj }
func prefixoDosLeads() string   { return "LEAD#" }
func prefixoDosCnpjs() string   { return "CNPJ#" }
func (l Lead) proximo() Data    { return dataGravada(l.ProximoContato) }
func (l Lead) emAberto() bool   { return !encerrada(l.Etapa) }
func (l Lead) temProximo() bool { return l.ProximoContato != "" }

// acompanhar é o Lead.acompanhar do Java: etapa, anotações (em branco = nula) e próximo contato (sai quando o lead
// vira CLIENTE ou DESCARTADO).
func (l *Lead) acompanhar(etapa string, anotacoes *string, proximo Data) error {
	if anotacoes != nil && tamanho(strings.TrimSpace(*anotacoes)) > tamanhoMaximoAnotacoes {
		return dadosInvalidos("Anotações devem ter no máximo 2000 caracteres.")
	}
	l.Etapa = etapa
	l.Anotacoes = ""
	if anotacoes != nil {
		l.Anotacoes = strings.TrimSpace(*anotacoes)
	}
	l.ProximoContato = proximo.String()
	if encerrada(etapa) {
		l.ProximoContato = ""
	}
	return nil
}

// atualizarFunil é o atalho de quem registrou uma interação: muda só o que veio (vazio = mantém); lead encerrado
// perde o próximo contato. Diz se algo mudou.
func (l *Lead) atualizarFunil(etapa string, proximo Data) bool {
	antes, proximoAntes := l.Etapa, l.ProximoContato
	if etapa != "" {
		l.Etapa = etapa
	}
	if !proximo.Zero() {
		l.ProximoContato = proximo.String()
	}
	if encerrada(l.Etapa) {
		l.ProximoContato = ""
	}
	return antes != l.Etapa || proximoAntes != l.ProximoContato
}

var (
	usuarioDoInstagram = regexp.MustCompile(`^[a-z0-9._]{1,30}$`)
	linkDoInstagram    = regexp.MustCompile(`^(?:https?://)?(?:www\.)?instagram\.com/([^/?#]+).*$`)
)

// instagramDe: @usuario, usuario ou o link do perfil → só o usuário, em minúsculas; em branco = sem.
func instagramDe(texto *string) (string, error) {
	if texto == nil || strings.TrimSpace(*texto) == "" {
		return "", nil
	}
	t := strings.TrimSpace(*texto)
	if g := linkDoInstagram.FindStringSubmatch(t); g != nil {
		t = g[1]
	}
	t = strings.ToLower(strings.TrimPrefix(t, "@"))
	if !usuarioDoInstagram.MatchString(t) {
		return "", regra("INSTAGRAM_INVALIDO",
			"Instagram inválido: use o @ da empresa (letras, números, ponto e _) ou o link do perfil.")
	}
	return t, nil
}

// whatsappDe: com DDD (10 ou 11 dígitos, ganha o 55) ou já com o 55 (12 ou 13); só dígitos; em branco = sem.
func whatsappDe(texto *string) (string, error) {
	if texto == nil || strings.TrimSpace(*texto) == "" {
		return "", nil
	}
	d := somenteDigitos(*texto)
	switch {
	case len(d) == 10 || len(d) == 11:
		return "55" + d, nil
	case (len(d) == 12 || len(d) == 13) && strings.HasPrefix(d, "55"):
		return d, nil
	}
	return "", regra("WHATSAPP_INVALIDO", "WhatsApp inválido: informe o número com DDD.")
}

// ---------------------------------------------------------------------------------------------------------------
// Respostas

type respostaDaEmpresa struct {
	CNPJ          string  `json:"cnpj"` // "" no lead cadastrado à mão
	RazaoSocial   string  `json:"razaoSocial"`
	NomeFantasia  *string `json:"nomeFantasia"`
	Cnae          *string `json:"cnae"`
	CnaeDescricao *string `json:"cnaeDescricao"`
	Municipio     *string `json:"municipio"`
	MunicipioIBGE *int    `json:"municipioIbge"`
	UF            *string `json:"uf"`
	Telefone      *string `json:"telefone"`
	Email         *string `json:"email"`
	Porte         *string `json:"porte"`
	DataAbertura  Data    `json:"dataAbertura"`
	Ativa         bool    `json:"ativa"`
	CapitalSocial *int64  `json:"capitalSocial"`
	MEI           bool    `json:"mei"`
	// Celular: o telefone da Receita pronto para o WhatsApp (55 + DDD + número), se for celular.
	Celular *string `json:"celular"`
	// Aderencia nula: cadastrada à mão, sem os dados da Receita.
	Aderencia *aderencia `json:"aderencia"`
}

func nulo(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deEmpresa(e Empresa, hoje Data) respostaDaEmpresa {
	r := respostaDaEmpresa{CNPJ: e.CNPJ, RazaoSocial: e.RazaoSocial, NomeFantasia: nulo(e.NomeFantasia),
		Cnae: nulo(e.CnaeCodigo), CnaeDescricao: nulo(e.CnaeDescricao), Municipio: nulo(e.Municipio), UF: nulo(e.UF),
		Telefone: nulo(e.Telefone), Email: nulo(e.Email), Porte: nulo(e.Porte),
		DataAbertura: dataGravada(e.DataAbertura), Ativa: e.Ativa, MEI: e.MEI, Celular: nulo(celularDe(e.Telefone))}
	if e.CapitalSocial != 0 {
		v := e.CapitalSocial
		r.CapitalSocial = &v
	}
	if e.CNPJ != "" {
		a := calcularAderencia(e, hoje)
		r.Aderencia = &a
	}
	if e.MunicipioIBGE != 0 {
		v := e.MunicipioIBGE
		r.MunicipioIBGE = &v
	}
	return r
}

type respostaDoLead struct {
	ID             string            `json:"id"`
	Empresa        respostaDaEmpresa `json:"empresa"`
	Etapa          string            `json:"etapa"`
	Anotacoes      *string           `json:"anotacoes"`
	ProximoContato Data              `json:"proximoContato"`
	Instagram      *string           `json:"instagram"`
	Whatsapp       *string           `json:"whatsapp"`
	Origem         string            `json:"origem"`
	CriadoEm       Instante          `json:"criadoEm"`
	Versao         int64             `json:"versao"`
}

func (m *Modulo) deLead(l Lead) respostaDoLead {
	origem := l.Origem
	if origem == "" {
		origem = origemReceita
	}
	return respostaDoLead{ID: l.ID, Empresa: deEmpresa(l.Empresa, m.hoje()), Origem: origem, Etapa: l.Etapa, Anotacoes: nulo(l.Anotacoes),
		ProximoContato: l.proximo(), Instagram: nulo(l.Instagram), Whatsapp: nulo(l.Whatsapp),
		CriadoEm: Instante(l.CriadoEm), Versao: l.Versao}
}

// ---------------------------------------------------------------------------------------------------------------
// Repositório

// leadExistente lê o lead da empresa; não existe (ou é de outra empresa) → 404 COMERCIAL.LEAD_NAO_ENCONTRADO.
func (m *Modulo) leadExistente(ctx context.Context, e tenant.EmpresaID, id string) (Lead, error) {
	var l Lead
	ok, err := m.obter(ctx, e, skLead(id), &l)
	if err != nil {
		return Lead{}, err
	}
	if !ok {
		return Lead{}, erroLeadNaoEncontrado(id)
	}
	return l, nil
}

func (m *Modulo) todosOsLeads(ctx context.Context, e tenant.EmpresaID) ([]Lead, error) {
	itens, err := m.doTipo(ctx, e, prefixoDosLeads())
	if err != nil {
		return nil, err
	}
	leads := make([]Lead, 0, len(itens))
	for _, item := range itens {
		var l Lead
		if err := attributevalue.UnmarshalMap(item, &l); err != nil {
			return nil, err
		}
		leads = append(leads, l)
	}
	return leads, nil
}

// marcaDoCnpj é o item SK = CNPJ#<cnpj>: o lead daquele CNPJ na empresa.
type marcaDoCnpj struct {
	LeadID string `dynamodbav:"leadId"`
}

// leadsPorCnpj: os CNPJs da empresa que já são leads, com o id do lead.
func (m *Modulo) leadsPorCnpj(ctx context.Context, e tenant.EmpresaID) (map[string]string, error) {
	itens, err := m.doTipo(ctx, e, prefixoDosCnpjs())
	if err != nil {
		return nil, err
	}
	ids := make(map[string]string, len(itens))
	for _, item := range itens {
		var marca marcaDoCnpj
		if err := attributevalue.UnmarshalMap(item, &marca); err != nil {
			return nil, err
		}
		if sk, ok := item[dynamo.SK].(*types.AttributeValueMemberS); ok {
			ids[strings.TrimPrefix(sk.Value, prefixoDosCnpjs())] = marca.LeadID
		}
	}
	return ids, nil
}

// itensDoLeadNovo: o lead e a marca do CNPJ (a chave única).
func (m *Modulo) itensDoLeadNovo(e tenant.EmpresaID, l Lead) (lead, marca map[string]types.AttributeValue, err error) {
	if lead, err = m.item(e, skLead(l.ID), l); err != nil {
		return nil, nil, err
	}
	marca, err = m.item(e, skCnpj(l.CNPJ), marcaDoCnpj{LeadID: l.ID})
	return lead, marca, err
}

// salvarLead grava o lead na versão seguinte, se ainda está na lida (senão 409 de versão), com o que mudou na trilha.
func (m *Modulo) salvarLead(ctx context.Context, t *transacao, e tenant.EmpresaID, antes Lead, l *Lead) error {
	lida := antes.Versao
	l.Versao = lida + 1
	item, err := m.item(e, skLead(l.ID), *l)
	if err != nil {
		return err
	}
	cond, valores := versaoIgual(lida)
	t.gravar(item, cond, valores)
	return m.auditar(ctx, t, e, entidadeLead, l.ID, auditoriaapi.Alterou,
		auditoriaapi.Diferenca(antes.naTrilha(), l.naTrilha()))
}

// ---------------------------------------------------------------------------------------------------------------
// Rotas dos leads

type corpoDoLeadNovo struct {
	CNPJ string `json:"cnpj" validate:"naovazio,max=20" msg:"naovazio:cnpj é obrigatório|max:cnpj deve ter no máximo 20 caracteres"`
}

// leadsPorMinutoPorEmpresa: CNPJs consultados por minuto por empresa ao adicionar lead, abaixo do teto da base
// pública (30 por minuto, somando todas): uma empresa sozinha não deixa as outras sem consulta.
const leadsPorMinutoPorEmpresa = 25

// adicionar guarda a empresa da base pública (pelo CNPJ) como lead NOVO: os dados vêm da base, nunca do cliente.
// Já é lead → 409 COMERCIAL.JA_E_LEAD; a base não conhece → 404 COMERCIAL.EMPRESA_NAO_ENCONTRADA.
func (m *Modulo) adicionar(w http.ResponseWriter, r *http.Request) error {
	var corpo corpoDoLeadNovo
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	cnpj := somenteDigitos(corpo.CNPJ)
	if !cnpjValido(cnpj) {
		return dadosInvalidos("CNPJ inválido: " + corpo.CNPJ + ".")
	}
	ctx, e := r.Context(), empresa(r)
	var marca marcaDoCnpj
	ja, err := m.obter(ctx, e, skCnpj(cnpj), &marca)
	if err != nil {
		return err
	}
	if ja {
		return erroJaELead()
	}
	if m.limites != nil {
		// Cada CNPJ novo é uma consulta à base pública, cujo teto por minuto é de todas as empresas juntas.
		if err := m.limites.Consumir(ctx, "leads-cnpj:"+e.String(), leadsPorMinutoPorEmpresa, time.Minute); err != nil {
			return err
		}
	}
	daBase, ok, err := m.base.PorCnpj(ctx, cnpj)
	if err != nil {
		return daFonte(err)
	}
	if !ok {
		return naoEncontrado("EMPRESA_NAO_ENCONTRADA", "A base pública não tem a empresa de CNPJ "+cnpjFormatado(cnpj)+".")
	}
	daBase.CNPJ = cnpj
	l := Lead{ID: uuid.NewString(), Empresa: daBase.normalizada(), Etapa: EtapaNovo, Origem: origemReceita,
		CriadoEm: m.agora().UnixMilli()}
	// O celular da Receita já entra como WhatsApp: é por ele que a abordagem começa (dá para trocar no acompanhamento).
	l.Whatsapp = celularDe(l.Telefone)
	lead, marcaItem, err := m.itensDoLeadNovo(e, l)
	if err != nil {
		return err
	}
	t := m.novaTransacao()
	t.gravar(lead, naoExiste, nil)
	t.gravar(marcaItem, naoExiste, nil)
	if err := m.auditar(ctx, t, e, entidadeLead, l.ID, auditoriaapi.Criou,
		auditoriaapi.Criacao(l.naTrilha())); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroJaELead()
		}
		return err
	}
	w.Header().Set("Location", raizDa(r)+"/empresas/"+l.ID)
	return web.JSON(w, http.StatusCreated, m.deLead(l))
}

func erroJaELead() error {
	return erros.Novo(erros.Conflito, prefixoDosCodigos+"JA_E_LEAD", "Esta empresa já está no seu funil.")
}

func (m *Modulo) buscar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	l, err := m.leadExistente(r.Context(), empresa(r), id)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, m.deLead(l))
}

type corpoDoAcompanhamento struct {
	Etapa          string  `json:"etapa" validate:"naovazio" msg:"naovazio:etapa é obrigatória"`
	Anotacoes      *string `json:"anotacoes" validate:"omitempty,max=2000" msg:"max:anotações devem ter no máximo 2000 caracteres"`
	ProximoContato Data    `json:"proximoContato"`
	Instagram      *string `json:"instagram" validate:"omitempty,max=200" msg:"max:instagram deve ter no máximo 200 caracteres"`
	Whatsapp       *string `json:"whatsapp" validate:"omitempty,max=40" msg:"max:whatsapp deve ter no máximo 40 caracteres"`
	Versao         *int64  `json:"versao"`
}

// acompanhar é o PUT do funil: etapa, anotações, próximo contato, Instagram e WhatsApp (os dados da empresa não
// mudam), com o controle otimista pela versão que o cliente leu.
func (m *Modulo) acompanhar(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	var corpo corpoDoAcompanhamento
	if err := lerCorpo(r, &corpo); err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	l, err := m.leadExistente(ctx, e, id)
	if err != nil {
		return err
	}
	if err := exigirVersao(corpo.Versao, l.Versao); err != nil {
		return err
	}
	etapa, err := etapaDe(corpo.Etapa)
	if err != nil {
		return err
	}
	antes := l
	if err := l.acompanhar(etapa, corpo.Anotacoes, corpo.ProximoContato); err != nil {
		return err
	}
	if l.Instagram, err = instagramDe(corpo.Instagram); err != nil {
		return err
	}
	if l.Whatsapp, err = whatsappDe(corpo.Whatsapp); err != nil {
		return err
	}
	t := m.novaTransacao()
	if err := m.salvarLead(ctx, t, e, antes, &l); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	return web.JSON(w, http.StatusOK, m.deLead(l))
}

// excluir tira o lead do funil e apaga o histórico dele (o ON DELETE CASCADE do Java). O lead vai por último: até
// lá, outra tentativa acha o lead e continua.
func (m *Modulo) excluir(w http.ResponseWriter, r *http.Request) error {
	id, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	ctx, e := r.Context(), empresa(r)
	l, err := m.leadExistente(ctx, e, id)
	if err != nil {
		return err
	}
	interacoes, err := m.doTipo(ctx, e, prefixoDasInteracoes(id))
	if err != nil {
		return err
	}
	for de := 0; de < len(interacoes); de += itensPorTransacao {
		t := m.novaTransacao()
		for _, item := range interacoes[de:min(de+itensPorTransacao, len(interacoes))] {
			t.excluir(map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]}, "", nil)
		}
		if err := m.executar(ctx, t); err != nil {
			return err
		}
	}
	t := m.novaTransacao()
	if l.CNPJ != "" {
		t.excluir(m.chave(e, skCnpj(l.CNPJ)), "", nil)
	}
	t.excluir(m.chave(e, skLead(id)), existe, nil)
	// Só o lead vai para a trilha: as interações saem em lote (o ON DELETE CASCADE do Java, fora da captura).
	if err := m.auditar(ctx, t, e, entidadeLead, id, auditoriaapi.Excluiu,
		auditoriaapi.Exclusao(l.naTrilha())); err != nil {
		return err
	}
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroLeadNaoEncontrado(id)
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Lista, funil e "para contatar"

// filtro da lista e da exportação (o FiltroDeLeads do Java); vazio = sem filtro.
type filtro struct {
	busca, etapa, uf  string
	proximoContatoAte Data
}

// lerFiltro é o ListarLeadsQuery.filtro do Java.
func lerFiltro(q *consulta) (filtro, error) {
	f := filtro{busca: strings.TrimSpace(q.texto("busca")), uf: strings.ToUpper(strings.TrimSpace(q.texto("uf"))),
		proximoContatoAte: q.data("proximoContatoAte")}
	if q.err != nil {
		return f, q.err
	}
	if strings.TrimSpace(q.texto("etapa")) != "" {
		etapa, err := etapaDe(q.texto("etapa"))
		if err != nil {
			return f, err
		}
		f.etapa = etapa
	}
	return f, nil
}

// aceita é o WHERE do Java: busca na razão social, no nome fantasia (sem diferenciar maiúsculas) e nos dígitos do
// CNPJ; etapa; UF; e, com proximoContatoAte, só os em aberto com o próximo contato até a data.
func (f filtro) aceita(l Lead) bool {
	if f.busca != "" {
		termo := strings.ToLower(f.busca)
		digitos := somenteDigitos(f.busca)
		if !strings.Contains(strings.ToLower(l.RazaoSocial), termo) &&
			!strings.Contains(strings.ToLower(l.NomeFantasia), termo) &&
			(digitos == "" || !strings.Contains(l.CNPJ, digitos)) {
			return false
		}
	}
	if (f.etapa != "" && l.Etapa != f.etapa) || (f.uf != "" && l.UF != f.uf) {
		return false
	}
	if !f.proximoContatoAte.Zero() {
		if !l.temProximo() || l.proximo().Depois(f.proximoContatoAte) || !l.emAberto() {
			return false
		}
	}
	return true
}

func (m *Modulo) leadsFiltrados(ctx context.Context, e tenant.EmpresaID, f filtro, p Paginacao) ([]Lead, error) {
	todos, err := m.todosOsLeads(ctx, e)
	if err != nil {
		return nil, err
	}
	filtrados := todos[:0]
	for _, l := range todos {
		if f.aceita(l) {
			filtrados = append(filtrados, l)
		}
	}
	ordenar(filtrados, p)
	return filtrados, nil
}

var ordenaveis = []string{"razaoSocial", "criadoEm", "proximoContato", "etapa"}

// listar filtra, ordena e pagina os leads da empresa.
func (m *Modulo) listar(w http.ResponseWriter, r *http.Request) error {
	q := lerConsulta(r)
	f, err := lerFiltro(q)
	if err != nil {
		return err
	}
	p := q.paginacao(ordenaveis, "criadoEm,desc")
	if q.err != nil {
		return q.err
	}
	leads, err := m.leadsFiltrados(r.Context(), empresa(r), f, p)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, paginar(leads, p, m.deLead))
}

// ordenar é o ORDER BY do Java: razão social sem diferenciar maiúsculas; etapa como texto (é VARCHAR no Postgres);
// próximo contato nulo por último no crescente e primeiro no decrescente; o id crescente no empate.
func ordenar(lista []Lead, p Paginacao) {
	sort.SliceStable(lista, func(i, j int) bool {
		a, b := lista[i], lista[j]
		var c int
		switch p.Campo {
		case "razaoSocial":
			c = compararTexto(a.RazaoSocial, b.RazaoSocial)
		case "etapa":
			c = strings.Compare(a.Etapa, b.Etapa)
		case "proximoContato":
			switch {
			case a.ProximoContato == b.ProximoContato:
			case a.ProximoContato == "":
				c = 1
			case b.ProximoContato == "":
				c = -1
			default:
				c = strings.Compare(a.ProximoContato, b.ProximoContato)
			}
		default:
			c = comparar(a.CriadoEm, b.CriadoEm)
		}
		if p.Decrescente {
			c = -c
		}
		if c == 0 {
			return a.ID < b.ID
		}
		return c < 0
	})
}

// funil: quantos leads há em cada etapa (todas as etapas, zero quando não há).
func (m *Modulo) funil(w http.ResponseWriter, r *http.Request) error {
	todos, err := m.todosOsLeads(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	contagem := make(map[string]int64, len(etapas))
	for _, e := range etapas {
		contagem[e] = 0
	}
	for _, l := range todos {
		contagem[l.Etapa]++
	}
	return web.JSON(w, http.StatusOK, contagem)
}

// paraContatar é o lembrete: quantos leads em aberto têm o próximo contato hoje e quantos estão atrasados.
func (m *Modulo) paraContatar(w http.ResponseWriter, r *http.Request) error {
	todos, err := m.todosOsLeads(r.Context(), empresa(r))
	if err != nil {
		return err
	}
	hoje := m.hoje()
	var resposta struct {
		Hoje      int64 `json:"hoje"`
		Atrasados int64 `json:"atrasados"`
	}
	for _, l := range todos {
		if !l.emAberto() || !l.temProximo() {
			continue
		}
		switch d := l.proximo(); {
		case d.Antes(hoje):
			resposta.Atrasados++
		case !d.Depois(hoje):
			resposta.Hoje++
		}
	}
	return web.JSON(w, http.StatusOK, resposta)
}
