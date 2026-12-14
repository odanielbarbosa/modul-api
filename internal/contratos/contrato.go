package contratos

import (
	"context"
	"reflect"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Tipos de contrato (com quem é, do ponto de vista da empresa).
const (
	Cliente    = "CLIENTE"
	Fornecedor = "FORNECEDOR"
	Parceiro   = "PARCEIRO"
	Outro      = "OUTRO"
)

// Periodicidades do valor.
const (
	Unico      = "UNICO"
	Mensal     = "MENSAL"
	Trimestral = "TRIMESTRAL"
	Semestral  = "SEMESTRAL"
	Anual      = "ANUAL"
)

// Índices de reajuste.
const (
	Nenhum = "NENHUM"
	IPCA   = "IPCA"
	IGPM   = "IGPM"
	INPC   = "INPC"
)

// Situações (calculadas na data de hoje, nunca gravadas).
const (
	AIniciar  = "A_INICIAR"
	Vigente   = "VIGENTE"
	AVencer   = "A_VENCER"
	Vencido   = "VENCIDO"
	Encerrado = "ENCERRADO"
)

var (
	tipos          = []string{Cliente, Fornecedor, Parceiro, Outro}
	periodicidades = []string{Unico, Mensal, Trimestral, Semestral, Anual}
	indices        = []string{Nenhum, IPCA, IGPM, INPC, Outro}
	situacoes      = []string{AIniciar, Vigente, AVencer, Vencido, Encerrado}
	formasDeCobrar = []string{CobraEmParcelas, CobraPorMedicao}
)

// Como o contrato cobra: em parcelas (o valor por período, lançado de uma vez no Financeiro) ou por medição (o
// boletim de medição do que foi executado, cada medição aprovada vira uma conta).
const (
	CobraEmParcelas = "PARCELAS"
	CobraPorMedicao = "MEDICAO"
)

// retencaoMaxima da caução das medições: 30% (em décimos de milésimo).
const retencaoMaxima = Percentual(300_000)

const (
	tamanhoMaximoDoTitulo     = 200
	tamanhoMaximoDoNome       = 200
	tamanhoMaximoDoMotivo     = 500
	tamanhoMaximoObservacoes  = 2000
	maximoDiasDeAviso         = 365
	maximoMesesDeRenovacao    = 120
	diasDeAvisoPadrao         = 30
	diasAntesDaDataBase       = 60
	tamanhoMaximoDaDescricao  = 1000
	diasAFrenteNaRotina       = maximoDiasDeAviso
	maximoDeAnexosNoContrato  = 20
	tamanhoMaximoDoNomeDoPDF  = 255
	tamanhoMaximoDoAnexo      = 10 << 20
	maximoDaRequisicaoDeAnexo = 11 << 20
)

// enum é o Enums.de do Java: trim + maiúsculas; inválido → 422 CONTRATOS.DADOS_INVALIDOS listando os aceitos.
func enum(texto, campo string, valores []string) (string, error) {
	if strings.TrimSpace(texto) == "" {
		return "", dadosInvalidos(primeiraMaiuscula(campo) + " é obrigatório.")
	}
	v := strings.ToUpper(strings.TrimSpace(texto))
	for _, aceito := range valores {
		if v == aceito {
			return v, nil
		}
	}
	return "", dadosInvalidos(primeiraMaiuscula(campo) + " inválido: " + texto + ". Use " + strings.Join(valores, ", ") + ".")
}

func primeiraMaiuscula(s string) string {
	r := []rune(s)
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

// Contrato é o item gravado (e o agregado do Java). Datas em AAAA-MM-DD; vazio = nulo.
type Contrato struct {
	ID                  string    `dynamodbav:"id"`
	Numero              int64     `dynamodbav:"numero"`
	Tipo                string    `dynamodbav:"tipo"`
	Titulo              string    `dynamodbav:"titulo"`
	ParteNome           string    `dynamodbav:"parteNome"`
	ParteDocumento      string    `dynamodbav:"parteDocumento,omitempty"`
	ParteEmail          string    `dynamodbav:"parteEmail,omitempty"`
	Valor               *Dinheiro `dynamodbav:"valor,omitempty"`
	Periodicidade       string    `dynamodbav:"periodicidade,omitempty"`
	DataInicio          string    `dynamodbav:"dataInicio"`
	DataFim             string    `dynamodbav:"dataFim,omitempty"`
	RenovacaoAutomatica bool      `dynamodbav:"renovacaoAutomatica"`
	MesesDeRenovacao    int       `dynamodbav:"mesesDeRenovacao,omitempty"`
	IndiceDeReajuste    string    `dynamodbav:"indiceDeReajuste"`
	DiasDeAviso         int       `dynamodbav:"diasDeAviso"`
	EmailDeAviso        string    `dynamodbav:"emailDeAviso,omitempty"`
	Observacoes         string    `dynamodbav:"observacoes,omitempty"`
	EncerradoEm         string    `dynamodbav:"encerradoEm,omitempty"`
	MotivoEncerramento  string    `dynamodbav:"motivoDoEncerramento,omitempty"`
	// AvisoEnviadoParaFim é a data de fim para a qual o aviso de vencimento já saiu (mudou o fim → avisa de novo).
	AvisoEnviadoParaFim string `dynamodbav:"avisoEnviadoParaFim,omitempty"`
	// UltimoReajusteEm é a data-base do último reajuste aplicado.
	UltimoReajusteEm string `dynamodbav:"ultimoReajusteEm,omitempty"`
	// AvisoDeReajusteEnviadoPara é a data-base para a qual o aviso de reajuste já saiu.
	AvisoDeReajusteEnviadoPara string `dynamodbav:"avisoDeReajusteEnviadoPara,omitempty"`
	CentroDeCustoID            string `dynamodbav:"centroDeCustoId,omitempty"`
	// ComoCobra é PARCELAS (vazio, o de sempre) ou MEDICAO.
	ComoCobra string `dynamodbav:"comoCobra,omitempty"`
	// Retencao é a caução retida de cada medição (0 a 30%); zero = sem retenção.
	Retencao Percentual `dynamodbav:"retencao,omitempty"`
	CriadoEm int64      `dynamodbav:"criadoEm"`
	Versao   int64      `dynamodbav:"versao"`
}

func skContrato(id string) string { return "CONTRATO#" + id }

const skSequencia = "SEQ#CONTRATO"

func (c Contrato) inicio() Data   { return dataGravada(c.DataInicio) }
func (c Contrato) fim() Data      { return dataGravada(c.DataFim) }
func (c Contrato) aberto() bool   { return c.EncerradoEm == "" }
func (c Contrato) temValor() bool { return c.Valor != nil }

// porMedicao diz se o contrato cobra por medição.
func (c Contrato) porMedicao() bool { return c.ComoCobra == CobraPorMedicao }

// comoCobra é a forma de cobrar (vazio no item = PARCELAS).
func (c Contrato) comoCobra() string {
	if c.ComoCobra == "" {
		return CobraEmParcelas
	}
	return c.ComoCobra
}

// ---------------------------------------------------------------------------------------------------------------
// Dados editáveis (DadosDoContrato + CamposDoContrato.paraDados do Java)

// dados são os campos editáveis já validados juntos.
type dados struct {
	tipo, titulo                         string
	parteNome, parteDocumento, parteMail string
	valor                                *Dinheiro
	periodicidade                        string
	inicio, fim                          Data
	renovacao                            bool
	meses                                int
	indice                               string
	dias                                 int
	emailDeAviso, observacoes            string
	comoCobra                            string
	retencao                             Percentual
}

// paraDados confere os campos na ordem do Java (DataAceita, documento e e-mail da parte, nome, enums, valor,
// e-mail de aviso e as regras entre os campos). Na edição (base), "como cobra" e a retenção que não vieram (front
// de antes da medição) ficam como estão.
func (c *corpoDoContrato) paraDados(base *Contrato) (dados, error) {
	if err := dataAceita(c.DataInicio, c.DataFim); err != nil {
		return dados{}, err
	}
	var d dados
	var err error
	if !vazio(c.Parte.Documento) {
		if d.parteDocumento, err = cpfOuCnpj(*c.Parte.Documento); err != nil {
			return dados{}, err
		}
	}
	if !vazio(c.Parte.Email) {
		var ok bool
		if d.parteMail, ok = emailValido(*c.Parte.Email); !ok {
			return dados{}, dadosInvalidos("E-mail da parte inválido.")
		}
	}
	if strings.TrimSpace(c.Parte.Nome) == "" {
		return dados{}, dadosInvalidos("Nome da parte é obrigatório.")
	}
	d.parteNome = strings.TrimSpace(c.Parte.Nome)
	if tamanho(d.parteNome) > tamanhoMaximoDoNome {
		return dados{}, dadosInvalidos("Nome da parte deve ter no máximo " + strconv.Itoa(tamanhoMaximoDoNome) + " caracteres.")
	}
	if d.tipo, err = enum(c.Tipo, "tipo", tipos); err != nil {
		return dados{}, err
	}
	if c.Valor.presente {
		v, err := c.Valor.exato()
		if err != nil {
			return dados{}, err
		}
		d.valor = &v
	}
	if !vazio(c.Periodicidade) {
		if d.periodicidade, err = enum(*c.Periodicidade, "periodicidade do valor", periodicidades); err != nil {
			return dados{}, err
		}
	}
	if !vazio(c.IndiceDeReajuste) {
		if d.indice, err = enum(*c.IndiceDeReajuste, "índice de reajuste", indices); err != nil {
			return dados{}, err
		}
	}
	d.dias = diasDeAvisoPadrao
	if c.DiasDeAviso != nil {
		d.dias = *c.DiasDeAviso
	}
	if !vazio(c.EmailDeAviso) {
		var ok bool
		if d.emailDeAviso, ok = emailValido(*c.EmailDeAviso); !ok {
			return dados{}, dadosInvalidos("E-mail de aviso inválido.")
		}
	}
	d.titulo, d.inicio, d.fim = c.Titulo, c.DataInicio, c.DataFim
	d.renovacao = c.RenovacaoAutomatica != nil && *c.RenovacaoAutomatica
	if c.MesesDeRenovacao != nil {
		d.meses = *c.MesesDeRenovacao
	} else {
		d.meses = -1 // nulo
	}
	if c.Observacoes != nil {
		d.observacoes = *c.Observacoes
	}
	if !vazio(c.ComoCobra) {
		if d.comoCobra, err = enum(*c.ComoCobra, "como cobra", formasDeCobrar); err != nil {
			return dados{}, err
		}
	} else if base != nil {
		d.comoCobra = base.comoCobra()
	}
	if !c.RetencaoPercentual.presente && base != nil {
		d.retencao = base.Retencao
	}
	if c.RetencaoPercentual.presente {
		if c.RetencaoPercentual.casas() > 4 {
			return dados{}, dadosInvalidos("Retenção deve ter no máximo 4 casas decimais.")
		}
		v, _ := c.RetencaoPercentual.escalado(4)
		if !v.IsInt64() || v.Int64() < 0 || Percentual(v.Int64()) > retencaoMaxima {
			return dados{}, dadosInvalidos("Retenção (caução) deve ficar entre 0% e 30%.")
		}
		d.retencao = Percentual(v.Int64())
	}
	return d, d.validar()
}

// validar é o construtor do DadosDoContrato do Java: normaliza e confere as regras entre os campos.
func (d *dados) validar() error {
	if strings.TrimSpace(d.titulo) == "" {
		return dadosInvalidos("Objeto do contrato é obrigatório.")
	}
	d.titulo = strings.TrimSpace(d.titulo)
	if tamanho(d.titulo) > tamanhoMaximoDoTitulo {
		return dadosInvalidos("Objeto do contrato deve ter no máximo " + strconv.Itoa(tamanhoMaximoDoTitulo) + " caracteres.")
	}
	if d.valor != nil && *d.valor < 0 {
		return dadosInvalidos("Valor do contrato não pode ser negativo.")
	}
	switch {
	case d.valor == nil:
		d.periodicidade = ""
	case d.periodicidade == "":
		d.periodicidade = Unico
	}
	if d.inicio.Zero() {
		return dadosInvalidos("Data de início é obrigatória.")
	}
	if !d.fim.Zero() && d.fim.Antes(d.inicio) {
		return regra("VIGENCIA_INVALIDA", "A data de fim não pode ser antes do início.")
	}
	if d.renovacao {
		if d.fim.Zero() {
			return regra("RENOVACAO_INVALIDA", "Renovação automática exige uma data de fim.")
		}
		if d.meses < 1 || d.meses > maximoMesesDeRenovacao {
			return regra("RENOVACAO_INVALIDA", "Informe de 1 a "+strconv.Itoa(maximoMesesDeRenovacao)+
				" meses para a renovação automática.")
		}
	} else {
		d.meses = 0
	}
	if d.indice == "" {
		d.indice = Nenhum
	}
	if d.dias < 0 || d.dias > maximoDiasDeAviso {
		return dadosInvalidos("Dias de aviso deve ficar entre 0 e " + strconv.Itoa(maximoDiasDeAviso) + ".")
	}
	d.observacoes = strings.TrimSpace(d.observacoes)
	if tamanho(d.observacoes) > tamanhoMaximoObservacoes {
		return dadosInvalidos("Observações devem ter no máximo " + strconv.Itoa(tamanhoMaximoObservacoes) + " caracteres.")
	}
	if d.comoCobra == "" {
		d.comoCobra = CobraEmParcelas
	}
	if d.comoCobra == CobraPorMedicao && d.valor == nil {
		return dadosInvalidos("Contrato por medição precisa do valor total do contrato.")
	}
	if d.comoCobra != CobraPorMedicao {
		d.retencao = 0
	}
	return nil
}

// aplicar põe os dados no contrato.
func (d dados) aplicar(c *Contrato) {
	c.Tipo, c.Titulo = d.tipo, d.titulo
	c.ParteNome, c.ParteDocumento, c.ParteEmail = d.parteNome, d.parteDocumento, d.parteMail
	c.Valor, c.Periodicidade = d.valor, d.periodicidade
	c.DataInicio, c.DataFim = d.inicio.String(), d.fim.String()
	c.RenovacaoAutomatica, c.MesesDeRenovacao = d.renovacao, d.meses
	c.IndiceDeReajuste, c.DiasDeAviso = d.indice, d.dias
	c.EmailDeAviso, c.Observacoes = d.emailDeAviso, d.observacoes
	c.ComoCobra, c.Retencao = d.comoCobra, d.retencao
	if c.ComoCobra == CobraEmParcelas {
		c.ComoCobra = "" // o de sempre não se grava
	}
}

// dadosDe são os dados atuais do contrato (para revalidar uma mudança de vigência ou valor).
func dadosDe(c Contrato) dados {
	return dados{
		tipo: c.Tipo, titulo: c.Titulo, parteNome: c.ParteNome, parteDocumento: c.ParteDocumento,
		parteMail: c.ParteEmail, valor: c.Valor, periodicidade: c.Periodicidade, inicio: c.inicio(), fim: c.fim(),
		renovacao: c.RenovacaoAutomatica, meses: c.MesesDeRenovacao, indice: c.IndiceDeReajuste, dias: c.DiasDeAviso,
		emailDeAviso: c.EmailDeAviso, observacoes: c.Observacoes, comoCobra: c.comoCobra(), retencao: c.Retencao,
	}
}

// comVigencia é o comVigencia do Java: troca o fim e o valor e revalida tudo (VIGENCIA_INVALIDA etc.).
func (c *Contrato) comVigencia(fim Data, valor *Dinheiro) error {
	d := dadosDe(*c)
	d.fim, d.valor = fim, valor
	if err := d.validar(); err != nil {
		return err
	}
	d.aplicar(c)
	return nil
}

// ---------------------------------------------------------------------------------------------------------------
// Regras do agregado

func (c Contrato) exigirAberto() error {
	if !c.aberto() {
		return regra("CONTRATO_ENCERRADO", "O contrato "+strconv.FormatInt(c.Numero, 10)+" está encerrado.")
	}
	return nil
}

func (c Contrato) exigirReajustavel() error {
	if err := c.exigirAberto(); err != nil {
		return err
	}
	if !c.temValor() {
		return regra("SEM_VALOR", "O contrato "+strconv.FormatInt(c.Numero, 10)+
			" não tem valor: informe o valor antes de reajustar.")
	}
	return nil
}

func (c Contrato) exigirLancavel() error {
	if err := c.exigirAberto(); err != nil {
		return err
	}
	if !c.temValor() {
		return regra("SEM_VALOR", "O contrato "+strconv.FormatInt(c.Numero, 10)+
			" não tem valor: informe o valor antes de lançar no financeiro.")
	}
	return nil
}

// encerrar na data (rescisão, distrato, fim sem renovação).
func (c *Contrato) encerrar(data Data, motivo *string) error {
	if err := c.exigirAberto(); err != nil {
		return err
	}
	if data.Antes(c.inicio()) {
		return dadosInvalidos("O encerramento não pode ser antes do início do contrato.")
	}
	texto := ""
	if !vazio(motivo) {
		texto = strings.TrimSpace(*motivo)
	}
	if tamanho(texto) > tamanhoMaximoDoMotivo {
		return dadosInvalidos("Motivo deve ter no máximo " + strconv.Itoa(tamanhoMaximoDoMotivo) + " caracteres.")
	}
	c.EncerradoEm, c.MotivoEncerramento = data.String(), texto
	return nil
}

// renovar à mão: estende a vigência e, se informado, troca o valor.
func (c *Contrato) renovar(novaDataFim Data, novoValor *Dinheiro) error {
	if err := c.exigirAberto(); err != nil {
		return err
	}
	if c.DataFim == "" {
		return regra("PRAZO_INDETERMINADO", "Contrato por prazo indeterminado não tem renovação.")
	}
	if novaDataFim.Zero() || !novaDataFim.Depois(c.fim()) {
		return regra("RENOVACAO_INVALIDA", "A nova data de fim deve ser depois da atual ("+c.DataFim+").")
	}
	valor := c.Valor
	if novoValor != nil {
		valor = novoValor
	}
	return c.comVigencia(novaDataFim, valor)
}

// renovarAutomaticamente: enquanto o fim já passou, soma os meses de renovação. Devolve se renovou.
func (c *Contrato) renovarAutomaticamente(hoje Data) bool {
	if !c.aberto() || !c.RenovacaoAutomatica || !c.fim().Antes(hoje) {
		return false
	}
	fim := c.fim()
	for fim.Antes(hoje) {
		fim = fim.MaisMeses(c.MesesDeRenovacao)
	}
	c.DataFim = fim.String()
	return true
}

// aditar troca a data de fim e/ou o valor (vazio = mantém); os dois vazios = só texto.
func (c *Contrato) aditar(novaDataFim Data, novoValor *Dinheiro) error {
	if err := c.exigirAberto(); err != nil {
		return err
	}
	if novaDataFim.Zero() && novoValor == nil {
		return nil
	}
	fim, valor := c.fim(), c.Valor
	if !novaDataFim.Zero() {
		fim = novaDataFim
	}
	if novoValor != nil {
		valor = novoValor
	}
	return c.comVigencia(fim, valor)
}

// reajustar aplica o percentual (valor × (1 + p/100), em centavos) e registra a data-base.
func (c *Contrato) reajustar(p Percentual, dataBase Data) error {
	if err := c.exigirReajustavel(); err != nil {
		return err
	}
	novo, err := aplicarReajuste(*c.Valor, p)
	if err != nil {
		return err
	}
	if err := c.comVigencia(c.fim(), &novo); err != nil {
		return err
	}
	c.UltimoReajusteEm = dataBase.String()
	return nil
}

func reajusteLiberadoEm(dataBase Data) Data { return dataBase.MaisDias(-diasAntesDaDataBase) }

func (c Contrato) exigirReajusteLiberado(dataBase, hoje Data) error {
	liberado := reajusteLiberadoEm(dataBase)
	if hoje.Antes(liberado) {
		return regra("REAJUSTE_ANTECIPADO", "O reajuste com data-base "+dataBase.br()+
			" só pode ser aplicado a partir de "+liberado.br()+". Até lá, o valor atual continua valendo.")
	}
	return nil
}

func (c Contrato) exigirDataBaseValida(dataBase Data) error {
	referencia, depois := c.inicio(), "do início"
	if c.UltimoReajusteEm != "" {
		referencia, depois = dataGravada(c.UltimoReajusteEm), "do último reajuste"
	}
	minima := referencia.MaisAnos(1)
	if dataBase.Antes(minima) {
		return regra("DATA_BASE_INVALIDA", "O reajuste é anual: a data-base precisa ser a partir de "+minima.br()+
			" (um ano depois "+depois+").")
	}
	return nil
}

// reajusteDisponivelEm: desde quando o próximo reajuste pode ser aplicado (aberto e com valor).
func (c Contrato) reajusteDisponivelEm(hoje Data) Data {
	if !c.aberto() || !c.temValor() {
		return Data{}
	}
	return reajusteLiberadoEm(c.proximaDataBase(hoje))
}

// proximaDataBase é a data-base do próximo reajuste anual (ver o Java: o primeiro aniversário depois da
// referência, mas nunca antes do aniversário mais recente até hoje + dias de aviso).
func (c Contrato) proximaDataBase(hoje Data) Data {
	cadastro := hojeUTC(c.CriadoEm)
	referencia := cadastro
	if ultimo := dataGravada(c.UltimoReajusteEm); !ultimo.Zero() && !cadastro.Depois(ultimo) {
		referencia = ultimo
	}
	primeiro := c.aniversarioDepoisDe(referencia)
	recente := c.aniversarioAte(hoje.MaisDias(c.DiasDeAviso))
	if !recente.Zero() && recente.Depois(primeiro) {
		return recente
	}
	return primeiro
}

// proximoReajusteEm: só contrato aberto, com valor e com índice.
func (c Contrato) proximoReajusteEm(hoje Data) Data {
	if !c.aberto() || !c.temValor() || c.IndiceDeReajuste == Nenhum {
		return Data{}
	}
	return c.proximaDataBase(hoje)
}

func (c Contrato) precisaDeAviso(hoje Data) bool {
	return c.situacaoEm(hoje) == AVencer && c.DataFim != c.AvisoEnviadoParaFim
}

func (c Contrato) precisaDeAvisoDeReajuste(hoje Data) bool {
	if c.DiasDeAviso == 0 {
		return false
	}
	base := c.proximoReajusteEm(hoje)
	return !base.Zero() && !hoje.Antes(base.MaisDias(-c.DiasDeAviso)) && base.String() != c.AvisoDeReajusteEnviadoPara
}

func (c Contrato) aniversarioDepoisDe(data Data) Data {
	inicio := c.inicio()
	anos := 1
	if data.Depois(inicio) {
		anos = max(1, anosEntre(inicio, data))
	}
	for !inicio.MaisAnos(anos).Depois(data) {
		anos++
	}
	return inicio.MaisAnos(anos)
}

func (c Contrato) aniversarioAte(data Data) Data {
	inicio := c.inicio()
	if data.Antes(inicio.MaisAnos(1)) {
		return Data{}
	}
	return inicio.MaisAnos(anosEntre(inicio, data))
}

// situacaoEm é a situação na data (encerrado, a iniciar, vencido, a vencer, vigente).
func (c Contrato) situacaoEm(hoje Data) string {
	switch {
	case !c.aberto():
		return Encerrado
	case hoje.Antes(c.inicio()):
		return AIniciar
	case c.DataFim == "":
		return Vigente
	case hoje.Depois(c.fim()):
		return Vencido
	case c.DiasDeAviso > 0 && !hoje.Antes(c.fim().MaisDias(-c.DiasDeAviso)):
		return AVencer
	}
	return Vigente
}

// hojeUTC é a data (em UTC) de um instante: o LocalDate.ofInstant(criadoEm, UTC) do Java.
func hojeUTC(ms int64) Data {
	t := Instante(ms)
	d, _ := lerData(instante(int64(t))[:10])
	return d
}

// ---------------------------------------------------------------------------------------------------------------
// Persistência

// contrato lê o contrato da empresa. Falso = não existe (ou é de outra empresa: a chave é da empresa do token).
func (m *Modulo) contrato(ctx context.Context, e tenant.EmpresaID, id string) (Contrato, bool, error) {
	var c Contrato
	ok, err := m.obter(ctx, e, skContrato(id), &c)
	return c, ok, err
}

// contratoExistente lê o contrato ou devolve 404 CONTRATOS.CONTRATO_NAO_ENCONTRADO.
func (m *Modulo) contratoExistente(ctx context.Context, e tenant.EmpresaID, id string) (Contrato, error) {
	c, ok, err := m.contrato(ctx, e, id)
	if err != nil {
		return Contrato{}, err
	}
	if !ok {
		return Contrato{}, erroContratoNaoEncontrado(id)
	}
	return c, nil
}

func (m *Modulo) todosOsContratos(ctx context.Context, e tenant.EmpresaID) ([]Contrato, error) {
	itens, err := m.doTipo(ctx, e, "CONTRATO#", false)
	if err != nil {
		return nil, err
	}
	var lista []Contrato
	return lista, attributevalue.UnmarshalListOfMaps(itens, &lista)
}

// naRotina diz se o contrato entra no índice da rotina diária: aberto, com fim (aviso de vencimento e renovação) ou
// com valor e índice (aviso de reajuste).
func (c Contrato) naRotina() bool {
	return c.aberto() && (c.DataFim != "" || (c.temValor() && c.IndiceDeReajuste != Nenhum))
}

func pkDaRotina() string { return dynamo.Global("CONTRATOS", "ROTINA") }

func (m *Modulo) itemDoContrato(e tenant.EmpresaID, c Contrato) (map[string]types.AttributeValue, error) {
	extras := map[string]string{}
	if c.naRotina() {
		_, pk, sk := dynamo.Indice(1)
		extras[pk], extras[sk] = pkDaRotina(), e.String()+"#"+c.ID
	}
	return m.item(e, skContrato(c.ID), c, extras)
}

// salvar grava a mudança do contrato com o controle otimista (versão lida), mais os itens extras (histórico,
// e-mails) na mesma transação. Sem mudança no contrato, só confere a versão (como o JPA, que não grava nem sobe a
// versão de entidade sem mudança). Outro gravou antes → 409 COMUM.CONFLITO_DE_VERSAO.
func (m *Modulo) salvar(ctx context.Context, e tenant.EmpresaID, antes Contrato, depois *Contrato, extras func(*transacao) error) error {
	t := m.novaTransacao()
	cond, valores := versaoIgual(antes.Versao)
	if reflect.DeepEqual(antes, *depois) {
		t.conferir(m.chave(e, skContrato(antes.ID)), cond, valores)
	} else {
		depois.Versao = antes.Versao + 1
		item, err := m.itemDoContrato(e, *depois)
		if err != nil {
			return err
		}
		t.gravar(item, cond, valores)
		if err := m.auditar(ctx, t, e, entidadeContrato, depois.ID, auditoriaapi.Alterou,
			auditoriaapi.Diferenca(antes.naTrilha(), depois.naTrilha())); err != nil {
			return err
		}
	}
	if extras != nil {
		if err := extras(t); err != nil {
			return err
		}
	}
	err := m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return erros.VersaoDesatualizada
	}
	return err
}

// ---------------------------------------------------------------------------------------------------------------
// Resposta

type respostaDaParte struct {
	Nome      string  `json:"nome"`
	Documento *string `json:"documento"`
	Email     *string `json:"email"`
}

// respostaDoContrato é o ContratoResponse do Java, na mesma ordem.
type respostaDoContrato struct {
	ID                   string          `json:"id"`
	Numero               int64           `json:"numero"`
	Tipo                 string          `json:"tipo"`
	Titulo               string          `json:"titulo"`
	Parte                respostaDaParte `json:"parte"`
	Valor                *Dinheiro       `json:"valor"`
	Periodicidade        *string         `json:"periodicidade"`
	DataInicio           Data            `json:"dataInicio"`
	DataFim              Data            `json:"dataFim"`
	RenovacaoAutomatica  bool            `json:"renovacaoAutomatica"`
	MesesDeRenovacao     *int            `json:"mesesDeRenovacao"`
	IndiceDeReajuste     string          `json:"indiceDeReajuste"`
	DiasDeAviso          int             `json:"diasDeAviso"`
	EmailDeAviso         *string         `json:"emailDeAviso"`
	Observacoes          *string         `json:"observacoes"`
	Situacao             string          `json:"situacao"`
	EncerradoEm          Data            `json:"encerradoEm"`
	MotivoDoEncerramento *string         `json:"motivoDoEncerramento"`
	CriadoEm             Instante        `json:"criadoEm"`
	Versao               int64           `json:"versao"`
	ProximoReajusteEm    Data            `json:"proximoReajusteEm"`
	UltimoReajusteEm     Data            `json:"ultimoReajusteEm"`
	CentroDeCustoID      *string         `json:"centroDeCustoId"`
	ReajusteDisponivelEm Data            `json:"reajusteDisponivelEm"`
	ComoCobra            string          `json:"comoCobra"`
	RetencaoPercentual   *Percentual     `json:"retencaoPercentual"`
}

func nulo(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deContrato(c Contrato, hoje Data) respostaDoContrato {
	r := respostaDoContrato{
		ID: c.ID, Numero: c.Numero, Tipo: c.Tipo, Titulo: c.Titulo,
		Parte: respostaDaParte{Nome: c.ParteNome, Documento: nulo(c.ParteDocumento), Email: nulo(c.ParteEmail)},
		Valor: c.Valor, Periodicidade: nulo(c.Periodicidade), DataInicio: c.inicio(), DataFim: c.fim(),
		RenovacaoAutomatica: c.RenovacaoAutomatica, IndiceDeReajuste: c.IndiceDeReajuste, DiasDeAviso: c.DiasDeAviso,
		EmailDeAviso: nulo(c.EmailDeAviso), Observacoes: nulo(c.Observacoes), Situacao: c.situacaoEm(hoje),
		EncerradoEm: dataGravada(c.EncerradoEm), MotivoDoEncerramento: nulo(c.MotivoEncerramento),
		CriadoEm: Instante(c.CriadoEm), Versao: c.Versao, ProximoReajusteEm: c.proximoReajusteEm(hoje),
		UltimoReajusteEm: dataGravada(c.UltimoReajusteEm), CentroDeCustoID: nulo(c.CentroDeCustoID),
		ReajusteDisponivelEm: c.reajusteDisponivelEm(hoje), ComoCobra: c.comoCobra(),
	}
	if c.Retencao != 0 {
		ret := c.Retencao
		r.RetencaoPercentual = &ret
	}
	if c.RenovacaoAutomatica {
		meses := c.MesesDeRenovacao
		r.MesesDeRenovacao = &meses
	}
	return r
}
