package financeiro

import (
	"bytes"
	"context"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Extrato do banco (OFX): o arquivo que o banco deixa baixar vira linhas do extrato do caixa ou banco, cada uma à
// espera de uma decisão (a conciliação):
//
//   - conciliar com uma conta em aberto de mesmo tipo e valor (a conta fica paga na data do extrato, nesse banco);
//   - ligar a uma conta que já estava paga, com a baixa feita à mão (conciliar_pagas.go): não soma de novo;
//   - lançar uma conta nova, já paga, com o que o extrato diz (descrição, valor, data) mais a categoria;
//   - ignorar (tarifa já lançada de outro jeito, transferência entre contas da empresa...), que dá para desfazer.
//
//	SK = EXTRATO#<contaBancariaId>#<id>   a linha do extrato
//
// O id da linha sai do FITID do banco (UUID v5 da conta bancária com o FITID): importar o mesmo arquivo de novo, ou
// um período que se sobrepõe, não repete linha. As sugestões de conciliação são calculadas na leitura, a partir das
// contas em aberto (índice dos pendentes) e das já pagas perto da data.

// Situações da linha do extrato.
const (
	LinhaPendente   = "PENDENTE"
	LinhaConciliada = "CONCILIADA"
	LinhaIgnorada   = "IGNORADA"
)

const (
	// linhasPorArquivo é o máximo de lançamentos num arquivo (um ano de extrato de empresa pequena cabe).
	linhasPorArquivo = 2000
	// diasDaSugestao é a folga entre o vencimento da conta e a data do extrato para sugerir a conciliação.
	diasDaSugestao = 10
	// sugestoesPorLinha é o máximo de contas sugeridas por linha.
	sugestoesPorLinha = 3
)

// espacoDoExtrato é o namespace do UUID v5 das linhas (fixo: mudar repetiria as linhas já importadas).
var espacoDoExtrato = uuid.MustParse("6b1f0a52-6f2e-4d0c-9b6e-0f8f1d6a3c11")

// LinhaDoExtrato é um lançamento do extrato do banco. Valor positivo = entrou (crédito), negativo = saiu (débito).
type LinhaDoExtrato struct {
	ID              string   `dynamodbav:"id"`
	ContaBancariaID string   `dynamodbav:"contaBancariaId"`
	Data            string   `dynamodbav:"data"`
	Valor           Dinheiro `dynamodbav:"valor"`
	Descricao       string   `dynamodbav:"descricao"`
	Situacao        string   `dynamodbav:"situacao"`
	// ContaID é a conta a pagar ou a receber ligada na conciliação (conciliada).
	ContaID  string `dynamodbav:"contaId,omitempty"`
	CriadoEm int64  `dynamodbav:"criadoEm"`
}

func skExtrato(conta, id string) string { return "EXTRATO#" + conta + "#" + id }

func erroLinhaNaoEncontrada(id string) error {
	return naoEncontrado("LINHA_DO_EXTRATO_NAO_ENCONTRADA", "Lançamento do extrato não encontrado: "+id)
}

func erroLinhaJaResolvida() error {
	return regra("LINHA_DO_EXTRATO_JA_RESOLVIDA", "Este lançamento do extrato já foi conciliado ou ignorado.")
}

func erroConciliacaoDiferente() error {
	return regra("CONCILIACAO_DIFERENTE", "A conta precisa ser do mesmo tipo (entrada ou saída) e do mesmo "+
		"valor do lançamento do extrato.")
}

// ---------------------------------------------------------------------------------------------------------------
// Leitura do OFX

// transacaoDoOFX é um STMTTRN do arquivo.
type transacaoDoOFX struct {
	fitid     string
	data      Data
	valor     Dinheiro
	descricao string
}

var (
	blocoDaTransacao = regexp.MustCompile(`(?is)<STMTTRN>(.*?)(?:</STMTTRN>|<STMTTRN>|</BANKTRANLIST>|$)`)
	campoDoOFX       = regexp.MustCompile(`(?is)<([A-Z0-9.]+)>([^<\r\n]*)`)
)

// paraUTF8 converte o arquivo do banco (quase sempre Windows-1252 ou Latin-1, às vezes UTF-8) para UTF-8.
func paraUTF8(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return sb.String()
}

// valorDoOFX lê o TRNAMT: "-123.45", "123,45", "+10".
func valorDoOFX(texto string) (Dinheiro, bool) {
	t := strings.TrimSpace(strings.ReplaceAll(texto, " ", ""))
	// vírgula depois do último ponto = vírgula decimal ("1.234,50"); senão a vírgula é de milhar ("1,234.50")
	if v := strings.LastIndex(t, ","); v > strings.LastIndex(t, ".") {
		t = strings.ReplaceAll(t[:v], ".", "") + "." + t[v+1:]
	}
	t = strings.ReplaceAll(t, ",", "")
	f, err := strconv.ParseFloat(t, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > float64(maximoDeCentavos)/100 {
		return 0, false
	}
	return Dinheiro(math.Round(f * 100)), true
}

// dataDoOFX lê o DTPOSTED: AAAAMMDD, com hora e fuso opcionais depois ("20261205120000[-3:BRT]").
func dataDoOFX(texto string) (Data, bool) {
	t := strings.TrimSpace(texto)
	if len(t) < 8 {
		return Data{}, false
	}
	return lerData(t[0:4] + "-" + t[4:6] + "-" + t[6:8])
}

// lerOFX tira as transações do arquivo (OFX 1.x em SGML ou 2.x em XML). Sem nenhuma, ou com alguma ilegível, é
// arquivo inválido.
func lerOFX(conteudo []byte) ([]transacaoDoOFX, error) {
	texto := paraUTF8(conteudo)
	if !strings.Contains(strings.ToUpper(texto), "<OFX>") {
		return nil, regra("EXTRATO_INVALIDO", "O arquivo não é um extrato OFX. No site do banco, baixe o extrato no "+
			"formato OFX (às vezes aparece como \"Money\" ou \"Quicken\").")
	}
	var lista []transacaoDoOFX
	for i, bloco := range blocoDaTransacao.FindAllStringSubmatch(texto, -1) {
		campos := map[string]string{}
		for _, c := range campoDoOFX.FindAllStringSubmatch(bloco[1], -1) {
			nome := strings.ToUpper(c[1])
			if _, ja := campos[nome]; !ja {
				campos[nome] = strings.TrimSpace(c[2])
			}
		}
		data, ok := dataDoOFX(campos["DTPOSTED"])
		if !ok {
			return nil, regra("EXTRATO_INVALIDO", "O extrato tem um lançamento sem data válida.")
		}
		valor, ok := valorDoOFX(campos["TRNAMT"])
		if !ok {
			return nil, regra("EXTRATO_INVALIDO", "O extrato tem um lançamento sem valor válido.")
		}
		descricao := espacosUnicos(textoDoOFX(campos["MEMO"]))
		if nome := espacosUnicos(textoDoOFX(campos["NAME"])); nome != "" && !strings.Contains(descricao, nome) {
			descricao = strings.TrimSpace(nome + " " + descricao)
		}
		if descricao == "" {
			descricao = "Lançamento do extrato"
		}
		if tamanho(descricao) > 200 {
			descricao = string([]rune(descricao)[:200])
		}
		fitid := campos["FITID"]
		if fitid == "" {
			// sem FITID: a identidade é o próprio lançamento (data, valor, descrição e a ordem no arquivo)
			fitid = data.String() + "|" + strconv.FormatInt(int64(valor), 10) + "|" + descricao + "|" + strconv.Itoa(i)
		}
		lista = append(lista, transacaoDoOFX{fitid: fitid, data: data, valor: valor, descricao: descricao})
	}
	if len(lista) == 0 {
		return nil, regra("EXTRATO_VAZIO", "O extrato não tem nenhum lançamento no período.")
	}
	if len(lista) > linhasPorArquivo {
		return nil, regra("EXTRATO_GRANDE_DEMAIS", "O extrato tem mais de "+strconv.Itoa(linhasPorArquivo)+
			" lançamentos. Baixe um período menor (um mês, por exemplo).")
	}
	return lista, nil
}

// textoDoOFX desfaz as entidades de XML que alguns bancos mandam no texto.
func textoDoOFX(s string) string {
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'").Replace(s)
}

// ---------------------------------------------------------------------------------------------------------------
// Store

func (m *Modulo) linhaDoExtrato(ctx context.Context, e tenant.EmpresaID, conta, id string) (LinhaDoExtrato, bool, error) {
	var l LinhaDoExtrato
	ok, err := m.obter(ctx, e, skExtrato(conta, id), &l)
	return l, ok, err
}

func (m *Modulo) linhasDoExtrato(ctx context.Context, e tenant.EmpresaID, conta string) ([]LinhaDoExtrato, error) {
	itens, err := m.doTipo(ctx, e, skExtrato(conta, ""))
	if err != nil {
		return nil, err
	}
	var linhas []LinhaDoExtrato
	return linhas, attributevalue.UnmarshalListOfMaps(itens, &linhas)
}

// contasEmAberto lê as contas pendentes da empresa (índice dos pendentes), para sugerir a conciliação.
func (m *Modulo) contasEmAberto(ctx context.Context, e tenant.EmpresaID) ([]Conta, error) {
	itens, err := m.doIndice(ctx, 3, pkPendentes(e), "", 0)
	if err != nil {
		return nil, err
	}
	var contas []Conta
	return contas, attributevalue.UnmarshalListOfMaps(itens, &contas)
}

// tipoDaLinha é a conta que a linha pode pagar: crédito recebe (receita), débito paga (despesa).
func tipoDaLinha(l LinhaDoExtrato) string {
	if l.Valor > 0 {
		return Receita
	}
	return Despesa
}

func valorAbsoluto(v Dinheiro) Dinheiro {
	if v < 0 {
		return -v
	}
	return v
}

// sugerir escolhe as contas em aberto do mesmo tipo e valor, com vencimento até diasDaSugestao da data do extrato,
// as mais próximas primeiro.
func sugerir(l LinhaDoExtrato, abertas []Conta) []Conta {
	return maisProximas(l, abertas, func(c Conta) string { return c.DataVencimento })
}

// maisProximas são as contas do tipo e do valor da linha com a data até diasDaSugestao da dela, as mais próximas
// primeiro, até sugestoesPorLinha.
func maisProximas(l LinhaDoExtrato, contas []Conta, dataDe func(Conta) string) []Conta {
	data := dataGravada(l.Data)
	tipo, valor := tipoDaLinha(l), valorAbsoluto(l.Valor)
	type candidata struct {
		c    Conta
		dias float64
	}
	var achadas []candidata
	for _, c := range contas {
		if c.Tipo != tipo || c.liquido() != valor {
			continue
		}
		v := dataGravada(dataDe(c))
		dias := math.Abs(v.t.Sub(data.t).Hours() / 24)
		if dias <= diasDaSugestao {
			achadas = append(achadas, candidata{c, dias})
		}
	}
	sort.SliceStable(achadas, func(i, j int) bool {
		if achadas[i].dias != achadas[j].dias {
			return achadas[i].dias < achadas[j].dias
		}
		return achadas[i].c.Numero < achadas[j].c.Numero
	})
	var sugestoes []Conta
	for i := 0; i < len(achadas) && i < sugestoesPorLinha; i++ {
		sugestoes = append(sugestoes, achadas[i].c)
	}
	return sugestoes
}

// ---------------------------------------------------------------------------------------------------------------
// HTTP

type respostaDaImportacao struct {
	Novas     int  `json:"novas"`
	Repetidas int  `json:"repetidas"`
	De        Data `json:"de"`
	Ate       Data `json:"ate"`
}

// importarExtrato lê o OFX (parte "arquivo" do multipart) e grava as linhas que ainda não existem.
func (m *Modulo) importarExtrato(w http.ResponseWriter, r *http.Request) error {
	conta, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	e := empresa(r)
	ctx := r.Context()
	if _, err := m.contaParaMovimento(ctx, e, conta); err != nil {
		return err
	}
	_, conteudo, grande, err := lerArquivo(w, r)
	if err != nil {
		return err
	}
	if grande {
		return grandeDemais(w, r)
	}
	if len(bytes.TrimSpace(conteudo)) == 0 {
		return regra("EXTRATO_INVALIDO", "O arquivo está vazio.")
	}
	transacoes, err := lerOFX(conteudo)
	if err != nil {
		return err
	}
	resposta := respostaDaImportacao{}
	agora := m.agora().UnixMilli()
	for _, tr := range transacoes {
		if resposta.De.Zero() || tr.data.Antes(resposta.De) {
			resposta.De = tr.data
		}
		if resposta.Ate.Zero() || tr.data.Depois(resposta.Ate) {
			resposta.Ate = tr.data
		}
		l := LinhaDoExtrato{
			ID:              uuid.NewSHA1(espacoDoExtrato, []byte(conta+"|"+tr.fitid)).String(),
			ContaBancariaID: conta, Data: tr.data.String(), Valor: tr.valor, Descricao: tr.descricao,
			Situacao: LinhaPendente, CriadoEm: agora,
		}
		item, err := m.item(e, skExtrato(conta, l.ID), l, nil)
		if err != nil {
			return err
		}
		t := m.novaTransacao()
		t.gravar(item, naoExiste, nil)
		m.somarPendentes(t, e, 1)
		if err := m.executar(ctx, t); err != nil {
			if dynamo.CondicaoFalhou(err) {
				resposta.Repetidas++
				continue
			}
			return err
		}
		resposta.Novas++
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type respostaDaSugestao struct {
	ID                      string   `json:"id"`
	Numero                  int64    `json:"numero"`
	Descricao               string   `json:"descricao"`
	Valor                   Dinheiro `json:"valor"`
	DataVencimento          Data     `json:"dataVencimento"`
	Categoria               string   `json:"categoria"`
	FornecedorOuClienteNome *string  `json:"fornecedorOuClienteNome"`
	CentroDeCustoNome       *string  `json:"centroDeCustoNome"`
}

type respostaDaLinha struct {
	ID        string               `json:"id"`
	Data      Data                 `json:"data"`
	Valor     Dinheiro             `json:"valor"`
	Descricao string               `json:"descricao"`
	Situacao  string               `json:"situacao"`
	ContaID   *string              `json:"contaId"`
	Sugestoes []respostaDaSugestao `json:"sugestoes"`
	// JaPagas são as contas já pagas que podem ser a linha pendente (conciliar_pagas.go).
	JaPagas []respostaDaJaPaga `json:"jaPagas"`
	// Regra que bate na linha pendente sem sugestão (regras_do_extrato.go): "Lançar como <categoria>".
	Regra *respostaDaRegra `json:"regra"`
}

func deLinha(l LinhaDoExtrato, sugestoes []Conta) respostaDaLinha {
	r := respostaDaLinha{ID: l.ID, Data: dataGravada(l.Data), Valor: l.Valor, Descricao: l.Descricao,
		Situacao: l.Situacao, ContaID: nulo(l.ContaID), Sugestoes: []respostaDaSugestao{},
		JaPagas: []respostaDaJaPaga{}}
	for _, c := range sugestoes {
		r.Sugestoes = append(r.Sugestoes, respostaDaSugestao{ID: c.ID, Numero: c.Numero, Descricao: c.Descricao,
			Valor: c.liquido(), DataVencimento: dataGravada(c.DataVencimento), Categoria: c.Categoria,
			FornecedorOuClienteNome: nulo(c.FornecedorOuClienteNome), CentroDeCustoNome: nulo(c.CentroDeCustoNome)})
	}
	return r
}

// listarExtrato devolve as linhas do extrato do caixa ou banco (situacao=PENDENTE, o padrão, CONCILIADA, IGNORADA
// ou TODAS), da mais recente à mais antiga; as pendentes vêm com as sugestões de conciliação e
// as contas já pagas que podem ser a linha.
func (m *Modulo) listarExtrato(w http.ResponseWriter, r *http.Request) error {
	conta, err := idDoCaminho(r, "id")
	if err != nil {
		return err
	}
	situacao := strings.ToUpper(strings.TrimSpace(lerConsulta(r).texto("situacao")))
	switch situacao {
	case "":
		situacao = LinhaPendente
	case LinhaPendente, LinhaConciliada, LinhaIgnorada, "TODAS":
	default:
		return parametroInvalido("Situação inválida. Use PENDENTE, CONCILIADA, IGNORADA ou TODAS.")
	}
	e := empresa(r)
	ctx := r.Context()
	banco, ok, err := m.contaBancaria(ctx, e, conta)
	if err != nil {
		return err
	}
	if !ok {
		return erroContaBancariaNaoEncontrada(conta)
	}
	linhas, err := m.linhasDoExtrato(ctx, e, conta)
	if err != nil {
		return err
	}
	var abertas, pagas []Conta
	var regras []RegraDoExtrato
	if situacao == LinhaPendente || situacao == "TODAS" {
		if abertas, err = m.contasEmAberto(ctx, e); err != nil {
			return err
		}
		if regras, err = m.regrasDoExtrato(ctx, e); err != nil {
			return err
		}
		if banco.Tipo != TipoCartao {
			if pagas, err = m.contasJaPagas(ctx, e, linhas); err != nil {
				return err
			}
		}
	}
	sort.SliceStable(linhas, func(i, j int) bool {
		if linhas[i].Data != linhas[j].Data {
			return linhas[i].Data > linhas[j].Data
		}
		return linhas[i].ID < linhas[j].ID
	})
	ligadas := contasLigadas(linhas)
	resposta := make([]respostaDaLinha, 0, len(linhas))
	for _, l := range linhas {
		if situacao != "TODAS" && l.Situacao != situacao {
			continue
		}
		var sugestoes, jaPagas []Conta
		if l.Situacao == LinhaPendente && banco.Tipo != TipoCartao {
			sugestoes, jaPagas = sugerir(l, abertas), sugerirPagas(l, pagas, ligadas)
		}
		linha := deLinha(l, sugestoes)
		linha.JaPagas = deJaPagas(jaPagas)
		// com uma conta que pode ser a linha, a regra não oferece o "Lançar como" de um toque (lançaria em dobro)
		if l.Situacao == LinhaPendente && len(sugestoes)+len(jaPagas) == 0 && l.Valor != 0 {
			if regra := regraDaLinha(l, regras); regra != nil {
				resposta := deRegra(*regra)
				linha.Regra = &resposta
			}
		}
		resposta = append(resposta, linha)
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// linhaDoCaminho lê a conta bancária e a linha do caminho.
func (m *Modulo) linhaDoCaminho(r *http.Request) (LinhaDoExtrato, error) {
	conta, err := idDoCaminho(r, "id")
	if err != nil {
		return LinhaDoExtrato{}, err
	}
	id, err := idDoCaminho(r, "linhaId")
	if err != nil {
		return LinhaDoExtrato{}, err
	}
	l, ok, err := m.linhaDoExtrato(r.Context(), empresa(r), conta, id)
	if err != nil {
		return l, err
	}
	if !ok {
		return l, erroLinhaNaoEncontrada(id)
	}
	return l, nil
}

// mudarLinha põe na transação a troca de situação da linha, condicionada à situação lida.
func (m *Modulo) mudarLinha(t *transacao, e tenant.EmpresaID, l LinhaDoExtrato, de, para, contaID string) {
	expr := "SET situacao = :para REMOVE contaId"
	valores := map[string]types.AttributeValue{":de": s(de), ":para": s(para)}
	if contaID != "" {
		expr = "SET situacao = :para, contaId = :conta"
		valores[":conta"] = s(contaID)
	}
	t.atualizar(m.chave(e, skExtrato(l.ContaBancariaID, l.ID)), expr, "situacao = :de", nil, valores)
	switch {
	case de == LinhaPendente && para != LinhaPendente:
		m.somarPendentes(t, e, -1)
	case de != LinhaPendente && para == LinhaPendente:
		m.somarPendentes(t, e, 1)
	}
}

type pedidoDeConciliacao struct {
	ContaID *idJSON `json:"contaId"`
}

// conciliarLinha liga a linha a uma conta em aberto do mesmo tipo e valor: a conta fica paga na data do extrato,
// no caixa ou banco do extrato, e a linha, conciliada, na mesma transação.
func (m *Modulo) conciliarLinha(w http.ResponseWriter, r *http.Request) error {
	l, err := m.linhaDoCaminho(r)
	if err != nil {
		return err
	}
	var p pedidoDeConciliacao
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	contaID := p.ContaID.texto()
	if contaID == "" {
		return dadosInvalidos("Escolha a conta a conciliar.")
	}
	if l.Situacao != LinhaPendente {
		return erroLinhaJaResolvida()
	}
	e := empresa(r)
	ctx := r.Context()
	if _, err := m.contaParaPagar(ctx, e, l.ContaBancariaID); err != nil {
		return err
	}
	for tentativa := 1; ; tentativa++ {
		atual, ok, err := m.conta(ctx, e, contaID)
		if err != nil {
			return err
		}
		if !ok {
			return erroContaNaoEncontrada(contaID)
		}
		switch {
		case atual.Situacao == Cancelado:
			return regra("CONTA_CANCELADA", "Não é possível pagar um lançamento cancelado.")
		case atual.Situacao == Pago:
			return regra("CONTA_JA_PAGA", "Lançamento já está pago.")
		case atual.Tipo != tipoDaLinha(l) || atual.liquido() != valorAbsoluto(l.Valor):
			return erroConciliacaoDiferente()
		}
		novo := darBaixa(atual, l.Data, l.ContaBancariaID)
		novo.Versao = atual.Versao + 1
		t := m.novaTransacao()
		if err := m.trocarConta(ctx, t, e, &atual, novo); err != nil {
			return err
		}
		m.mudarLinha(t, e, l, LinhaPendente, LinhaConciliada, novo.ID)
		err = m.executar(ctx, t)
		if dynamo.CondicaoFalhou(err) && tentativa < tentativas {
			if l, err = m.linhaDoCaminho(r); err != nil {
				return err
			}
			if l.Situacao != LinhaPendente {
				return erroLinhaJaResolvida()
			}
			continue
		}
		if err != nil {
			return err
		}
		l.Situacao, l.ContaID = LinhaConciliada, novo.ID
		return web.JSON(w, http.StatusOK, deLinha(l, nil))
	}
}

// pedidoDeLancamentoDoExtrato completa o que o extrato não diz.
type pedidoDeLancamentoDoExtrato struct {
	Descricao             *string `json:"descricao" validate:"omitempty,max=200" msg:"max:descrição deve ter no máximo 200 caracteres"`
	Categoria             string  `json:"categoria" validate:"naovazio" msg:"naovazio:categoria é obrigatória"`
	CentroDeCustoID       *idJSON `json:"centroDeCustoId"`
	FornecedorOuClienteID *idJSON `json:"fornecedorOuClienteId"`
}

// lancarLinha cria a conta que faltava (paga na data do extrato, no caixa ou banco do extrato) e concilia a linha.
func (m *Modulo) lancarLinha(w http.ResponseWriter, r *http.Request) error {
	l, err := m.linhaDoCaminho(r)
	if err != nil {
		return err
	}
	var p pedidoDeLancamentoDoExtrato
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	if l.Situacao != LinhaPendente {
		return erroLinhaJaResolvida()
	}
	if l.Valor == 0 {
		return regra("VALOR_INVALIDO", "O lançamento do extrato tem valor zero: ignore-o.")
	}
	e := empresa(r)
	ctx := r.Context()
	banco, err := m.contaParaMovimento(ctx, e, l.ContaBancariaID)
	if err != nil {
		return err
	}
	if banco.Tipo == TipoCartao {
		return m.lancarLinhaDoCartao(w, r, banco, l, p)
	}
	tipo := tipoDaLinha(l)
	c, err := m.categoriaDaEmpresa(ctx, e, p.Categoria, tipo)
	if err != nil {
		return err
	}
	descricao := l.Descricao
	if d := vazioNulo(p.Descricao); d != nil {
		descricao = espacosUnicos(*d)
	}
	nova := Conta{ID: uuid.NewString(), Tipo: tipo, Valor: valorAbsoluto(l.Valor), Descricao: descricao,
		CategoriaID: c.ID, Categoria: c.Nome, Situacao: Pago, DataVencimento: l.Data, DataPagamento: l.Data,
		ContaBancariaID: l.ContaBancariaID, CriadoEm: m.agora().UnixMilli()}
	if err := m.vincular(ctx, e, &nova, p.CentroDeCustoID.texto(), p.FornecedorOuClienteID.texto()); err != nil {
		return err
	}
	novos := []Conta{nova}
	err = m.gravarNovos(ctx, e, novos, func(t *transacao) error {
		m.mudarLinha(t, e, l, LinhaPendente, LinhaConciliada, nova.ID)
		return nil
	})
	if err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroLinhaJaResolvida()
		}
		return err
	}
	l.Situacao, l.ContaID = LinhaConciliada, nova.ID
	return web.JSON(w, http.StatusCreated, deLinha(l, nil))
}

// ignorarLinha tira a linha da conciliação (não mexe em conta nenhuma).
func (m *Modulo) ignorarLinha(w http.ResponseWriter, r *http.Request) error {
	return m.trocarSituacaoDaLinha(w, r, LinhaPendente, LinhaIgnorada)
}

// desfazerIgnorar volta a linha ignorada para a conciliação. A conciliada volta quando se
// desfaz o pagamento da conta (estorno.go).
func (m *Modulo) desfazerIgnorar(w http.ResponseWriter, r *http.Request) error {
	return m.trocarSituacaoDaLinha(w, r, LinhaIgnorada, LinhaPendente)
}

func (m *Modulo) trocarSituacaoDaLinha(w http.ResponseWriter, r *http.Request, de, para string) error {
	l, err := m.linhaDoCaminho(r)
	if err != nil {
		return err
	}
	if l.Situacao != de {
		if de == LinhaIgnorada {
			return regra("LINHA_DO_EXTRATO_NAO_IGNORADA", "Só dá para desfazer um lançamento do extrato ignorado.")
		}
		return erroLinhaJaResolvida()
	}
	t := m.novaTransacao()
	m.mudarLinha(t, empresa(r), l, de, para, "")
	if err := m.executar(r.Context(), t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erroLinhaJaResolvida()
		}
		return err
	}
	l.Situacao, l.ContaID = para, ""
	return web.JSON(w, http.StatusOK, deLinha(l, nil))
}
