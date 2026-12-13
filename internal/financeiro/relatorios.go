package financeiro

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Relatórios por e-mail: cada pessoa escolhe os relatórios prontos que quer receber (resumo do mês, contas a pagar
// e a receber da semana, DRE do mês, quem me deve), a frequência (semanal, na segunda; mensal, no dia 1) e para
// quem vão (até 5 e-mails, o contador por exemplo). A rotina das 7h20 manda um e-mail só com os relatórios no corpo
// (HTML simples) e, se pedido, um CSV de cada um anexo. "Enviar agora" manda para a própria pessoa, para testar.
// O mês dos relatórios do mês é o corrente; no dia 1, o que acabou de fechar.

const (
	RelResumoDoMes          = "RESUMO_DO_MES"
	RelContasAPagarSemana   = "CONTAS_A_PAGAR_DA_SEMANA"
	RelContasAReceberSemana = "CONTAS_A_RECEBER_DA_SEMANA"
	RelDREDoMes             = "DRE_DO_MES"
	RelQuemMeDeve           = "QUEM_ME_DEVE"

	Semanal = "SEMANAL"

	destinatariosNoMaximo = 5
	enviosAgoraPorDia     = 10
	linhasNoRelatorio     = 50
	// os anexos vão dentro da mensagem da fila (item do DynamoDB, até 400 KB): passou disso, só o corpo
	anexosNoMaximo = 200 * 1024
)

var (
	modelosDeRelatorio   = []string{RelResumoDoMes, RelContasAPagarSemana, RelContasAReceberSemana, RelDREDoMes, RelQuemMeDeve}
	titulosDosRelatorios = map[string]string{
		RelResumoDoMes:          "Resumo do mês",
		RelContasAPagarSemana:   "Contas a pagar da semana",
		RelContasAReceberSemana: "Contas a receber da semana",
		RelDREDoMes:             "DRE do mês",
		RelQuemMeDeve:           "Quem me deve",
	}
	padraoDoEmail = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// Relatorios é a escolha de uma pessoa (item RELATORIOS#<usuário>).
type Relatorios struct {
	UsuarioID     string   `dynamodbav:"usuarioId"`
	Modelos       []string `dynamodbav:"modelos"`
	Frequencia    string   `dynamodbav:"frequencia"`
	Destinatarios []string `dynamodbav:"destinatarios"`
	ComCSV        bool     `dynamodbav:"comCsv"`
	UltimoEnvio   string   `dynamodbav:"ultimoEnvio,omitempty"`
	Versao        int64    `dynamodbav:"versao"`
}

func skRelatorios(usuario string) string { return "RELATORIOS#" + usuario }

func skEnviosAgora(usuario string, dia Data) string {
	return "RELATORIOS_AGORA#" + usuario + "#" + dia.String()
}

func (r Relatorios) ligado() bool { return len(r.Modelos) > 0 && len(r.Destinatarios) > 0 }

type respostaDosRelatorios struct {
	Modelos       []string `json:"modelos"`
	Frequencia    string   `json:"frequencia"`
	Destinatarios []string `json:"destinatarios"`
	CSV           bool     `json:"csv"`
	UltimoEnvio   *string  `json:"ultimoEnvio"`
	Versao        int64    `json:"versao"`
}

func respostaDe(r Relatorios) respostaDosRelatorios {
	return respostaDosRelatorios{Modelos: r.Modelos, Frequencia: r.Frequencia, Destinatarios: r.Destinatarios,
		CSV: r.ComCSV, UltimoEnvio: nulo(r.UltimoEnvio), Versao: r.Versao}
}

// relatorios lê a escolha; sem gravação, nada escolhido, semanal, para o e-mail da própria pessoa.
func (m *Modulo) relatorios(ctx context.Context, e tenant.EmpresaID, usuario string) (Relatorios, error) {
	r := Relatorios{UsuarioID: usuario, Modelos: []string{}, Frequencia: Semanal, Destinatarios: []string{}, Versao: -1}
	ok, err := m.obter(ctx, e, skRelatorios(usuario), &r)
	if err != nil || ok {
		return r, err
	}
	email, err := m.emailDoAviso(ctx, e, usuario)
	if email != "" {
		r.Destinatarios = []string{email}
	}
	return r, err
}

func (m *Modulo) consultarRelatorios(w http.ResponseWriter, r *http.Request) error {
	rel, err := m.relatorios(r.Context(), empresa(r), usuarioDaRequisicao(r))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDe(rel))
}

type pedidoDeRelatorios struct {
	Modelos       []string `json:"modelos"`
	Frequencia    string   `json:"frequencia"`
	Destinatarios []string `json:"destinatarios"`
	CSV           bool     `json:"csv"`
	Versao        *int64   `json:"versao"`
}

func relatoriosInvalidos(msg string) error { return regra("RELATORIOS_INVALIDOS", msg) }

// modelosValidos tira as repetições e põe na ordem da lista de modelos.
func modelosValidos(pedidos []string) ([]string, error) {
	var modelos []string
	for _, modelo := range modelosDeRelatorio {
		if slices.Contains(pedidos, modelo) {
			modelos = append(modelos, modelo)
		}
	}
	for _, p := range pedidos {
		if !slices.Contains(modelosDeRelatorio, p) {
			return nil, relatoriosInvalidos("Relatório desconhecido: " + p + ".")
		}
	}
	if modelos == nil {
		modelos = []string{}
	}
	return modelos, nil
}

// definirRelatorios grava a escolha inteira de quem está logado. Sem relatório ou sem destinatário, nada é enviado.
func (m *Modulo) definirRelatorios(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeRelatorios
	if err := lerCorpo(r, &p, false, nil); err != nil {
		return err
	}
	modelos, err := modelosValidos(p.Modelos)
	if err != nil {
		return err
	}
	if p.Frequencia != Semanal && p.Frequencia != Mensal {
		return relatoriosInvalidos("Frequência deve ser SEMANAL ou MENSAL.")
	}
	destinatarios := []string{}
	for _, d := range p.Destinatarios {
		d = strings.ToLower(strings.TrimSpace(d))
		if d == "" || slices.Contains(destinatarios, d) {
			continue
		}
		if len(d) > 254 || !padraoDoEmail.MatchString(d) {
			return relatoriosInvalidos("E-mail inválido: " + d + ".")
		}
		destinatarios = append(destinatarios, d)
	}
	if len(destinatarios) > destinatariosNoMaximo {
		return relatoriosInvalidos("No máximo " + strconv.Itoa(destinatariosNoMaximo) + " destinatários.")
	}
	ctx, e, usuario := r.Context(), empresa(r), usuarioDaRequisicao(r)
	atual, err := m.relatorios(ctx, e, usuario)
	if err != nil {
		return err
	}
	lida := atual.Versao
	if lida >= 0 {
		if p.Versao == nil || *p.Versao != lida {
			return erros.VersaoDesatualizada
		}
	}
	novo := Relatorios{UsuarioID: usuario, Modelos: modelos, Frequencia: p.Frequencia, Destinatarios: destinatarios,
		ComCSV: p.CSV, UltimoEnvio: atual.UltimoEnvio, Versao: lida + 1}
	extras := map[string]string{}
	if novo.ligado() {
		_, gpk, gsk := dynamo.Indice(5)
		extras[gpk], extras[gsk] = pkDasRotinas("RELATORIOS"), e.String()+"#"+usuario
	}
	item, err := m.item(e, skRelatorios(usuario), novo, extras)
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
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return erros.VersaoDesatualizada
		}
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDe(novo))
}

type pedidoDeEnvioAgora struct {
	Modelos []string `json:"modelos"`
	CSV     *bool    `json:"csv"`
}

type respostaDoEnvioAgora struct {
	Para    string   `json:"para"`
	Modelos []string `json:"modelos"`
}

// enviarRelatoriosAgora manda os relatórios (os do corpo ou os escolhidos) só para o e-mail de quem está logado,
// até 10 vezes por dia.
func (m *Modulo) enviarRelatoriosAgora(w http.ResponseWriter, r *http.Request) error {
	var p pedidoDeEnvioAgora
	if err := lerCorpo(r, &p, true, nil); err != nil {
		return err
	}
	ctx, e, usuario := r.Context(), empresa(r), usuarioDaRequisicao(r)
	rel, err := m.relatorios(ctx, e, usuario)
	if err != nil {
		return err
	}
	modelos := rel.Modelos
	if len(p.Modelos) > 0 {
		if modelos, err = modelosValidos(p.Modelos); err != nil {
			return err
		}
	}
	if len(modelos) == 0 {
		return relatoriosInvalidos("Escolha ao menos um relatório.")
	}
	csv := rel.ComCSV
	if p.CSV != nil {
		csv = *p.CSV
	}
	para, err := m.emailDoAviso(ctx, e, usuario)
	if err != nil {
		return err
	}
	if para == "" {
		return regra("SEM_EMAIL", "O seu usuário não tem e-mail para receber o relatório.")
	}
	if err := m.contarEnvioAgora(ctx, e, usuario); err != nil {
		return err
	}
	if err := m.mandarRelatorios(ctx, e, modelos, csv, []string{para}); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDoEnvioAgora{Para: para, Modelos: modelos})
}

// contarEnvioAgora soma um envio do dia (item com validade de 2 dias) e recusa depois do limite.
func (m *Modulo) contarEnvioAgora(ctx context.Context, e tenant.EmpresaID, usuario string) error {
	hoje := m.hoje()
	t := m.novaTransacao()
	t.atualizar(m.chave(e, skEnviosAgora(usuario, hoje)),
		"SET envios = if_not_exists(envios, :zero) + :um, expiraEm = :expira",
		"attribute_not_exists(envios) OR envios < :limite", nil,
		map[string]types.AttributeValue{
			":zero": n(0), ":um": n(1), ":limite": n(enviosAgoraPorDia),
			":expira": n(m.agora().Add(48 * time.Hour).Unix()),
		})
	err := m.executar(ctx, t)
	if dynamo.CondicaoFalhou(err) {
		return regra("LIMITE_DE_ENVIOS", "Você já mandou "+strconv.Itoa(enviosAgoraPorDia)+
			" relatórios hoje. Tente amanhã.")
	}
	return err
}

// ---------------------------------------------------------------------------------------------------------------
// Rotina

// EnviarRelatorios é a rotina das 7h20: na segunda manda os semanais e no dia 1 os mensais, uma vez por dia por
// pessoa, se ela ainda pode ver o Financeiro e a licença está vigente. Devolve quantas pessoas receberam.
func (m *Modulo) EnviarRelatorios(ctx context.Context) (int, error) {
	hoje := m.hoje()
	semana, mes := hoje.t.Weekday() == time.Monday, hoje.Dia() == 1
	if !semana && !mes {
		return 0, nil
	}
	itens, err := m.doIndice(ctx, 5, pkDasRotinas("RELATORIOS"), "", 0)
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
		empresaTexto, usuario, ok := strings.Cut(chave.SK, "#")
		id, err := uuid.Parse(empresaTexto)
		if !ok || err != nil {
			continue
		}
		enviou, err := m.enviarRelatoriosDe(ctx, tenant.DaRotina(id), usuario, hoje, semana, mes)
		if err != nil {
			return enviados, err
		}
		if enviou {
			enviados++
		}
	}
	return enviados, nil
}

func (m *Modulo) enviarRelatoriosDe(ctx context.Context, e tenant.EmpresaID, usuario string, hoje Data, semana, mes bool) (bool, error) {
	var rel Relatorios
	ok, err := m.obter(ctx, e, skRelatorios(usuario), &rel)
	if err != nil || !ok || !rel.ligado() || rel.UltimoEnvio == hoje.String() {
		return false, err
	}
	if (rel.Frequencia == Semanal && !semana) || (rel.Frequencia == Mensal && !mes) {
		return false, nil
	}
	if licenciada, err := m.licencas.Vigente(ctx, e, Codigo); err != nil || !licenciada {
		return false, err
	}
	// quem saiu da empresa ou perdeu o acesso ao Financeiro não manda mais nada
	if email, err := m.emailDoAviso(ctx, e, usuario); err != nil || email == "" {
		return false, err
	}
	// marca antes de mandar: se a rotina rodar de novo no mesmo dia, não repete
	t := m.novaTransacao()
	t.atualizar(m.chave(e, skRelatorios(usuario)), "SET ultimoEnvio = :hoje",
		"attribute_exists(PK) AND (attribute_not_exists(ultimoEnvio) OR ultimoEnvio <> :hoje)", nil,
		map[string]types.AttributeValue{":hoje": s(hoje.String())})
	if err := m.executar(ctx, t); err != nil {
		if dynamo.CondicaoFalhou(err) {
			return false, nil
		}
		return false, err
	}
	return true, m.mandarRelatorios(ctx, e, rel.Modelos, rel.ComCSV, rel.Destinatarios)
}

// ---------------------------------------------------------------------------------------------------------------
// Conteúdo

type secaoDoRelatorio struct {
	titulo string
	html   string
	csv    [][]string
	nome   string
}

// mesDosRelatorios: o mês corrente; no dia 1, o que acabou de fechar.
func mesDosRelatorios(hoje Data) Data {
	if hoje.Dia() == 1 {
		return hoje.MaisMeses(-1).PrimeiroDoMes()
	}
	return hoje.PrimeiroDoMes()
}

func (m *Modulo) mandarRelatorios(ctx context.Context, e tenant.EmpresaID, modelos []string, comCSV bool, para []string) error {
	if m.correio == nil {
		return nil
	}
	hoje := m.hoje()
	var secoes []secaoDoRelatorio
	for _, modelo := range modelos {
		secao, err := m.secao(ctx, e, modelo, hoje)
		if err != nil {
			return err
		}
		secoes = append(secoes, secao)
	}
	nomeDaEmpresa := ""
	if m.empresas != nil {
		if d, ok, err := m.empresas.Dados(ctx, e); err == nil && ok {
			nomeDaEmpresa = d.NomeFantasia
			if nomeDaEmpresa == "" {
				nomeDaEmpresa = d.RazaoSocial
			}
		}
	}
	assunto := "Relatórios do Financeiro"
	if len(secoes) == 1 {
		assunto = secoes[0].titulo
	}
	if nomeDaEmpresa != "" {
		assunto = nomeDaEmpresa + ": " + assunto
	}
	assunto += " (" + hoje.t.Format("02/01/2006") + ")"

	var anexos []AnexoDoEmail
	comAnexos, podeAnexar := m.correio.(CorreioComAnexos)
	semEspaco := false
	if comCSV && podeAnexar {
		tamanho := 0
		for _, sec := range secoes {
			conteudo := []byte(csvDe(sec.csv))
			if tamanho+len(conteudo) > anexosNoMaximo {
				semEspaco = true
				break
			}
			tamanho += len(conteudo)
			anexos = append(anexos, AnexoDoEmail{Nome: sec.nome + "-" + hoje.String() + ".csv", Tipo: "text/csv; charset=UTF-8",
				Conteudo: conteudo})
		}
	}
	corpo := m.corpoDosRelatorios(secoes, nomeDaEmpresa, semEspaco || (comCSV && !podeAnexar))
	for _, destino := range para {
		var err error
		if len(anexos) > 0 {
			err = comAnexos.EnviarComAnexos(ctx, destino, assunto, corpo, anexos)
		} else {
			err = m.correio.Enviar(ctx, destino, assunto, corpo)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func csvDe(linhas [][]string) string {
	var b strings.Builder
	b.WriteString(bom)
	for _, l := range linhas {
		campos := make([]string, len(l))
		for i, c := range l {
			campos[i] = celula(c)
		}
		b.WriteString(strings.Join(campos, ";") + "\r\n")
	}
	return b.String()
}

func (m *Modulo) corpoDosRelatorios(secoes []secaoDoRelatorio, empresa string, semAnexo bool) string {
	var b strings.Builder
	if empresa != "" {
		b.WriteString("<p>Relatórios do Financeiro de <b>" + escapar(empresa) + "</b>.</p>")
	}
	for _, sec := range secoes {
		b.WriteString(`<h2 style="font-size:16px;margin:20px 0 8px">` + escapar(sec.titulo) + "</h2>")
		b.WriteString(sec.html)
	}
	if semAnexo {
		b.WriteString("<p>As planilhas ficaram grandes demais para anexar: baixe-as no Modul.</p>")
	}
	url := strings.TrimRight(m.cfg.URLDoApp, "/") + "/financeiro/relatorios-por-email"
	b.WriteString(`<p style="color:#667085;font-size:12px">Você recebe estes relatórios porque alguém da empresa ` +
		`os programou no Financeiro. <a href="` + url + `">Mudar ou parar</a>.</p>`)
	return b.String()
}

const (
	estiloDaTabela = `<table cellpadding="4" style="border-collapse:collapse">`
	atrasadaNoHTML = ` <b style="color:#b42318">atrasada</b>`
)

func (m *Modulo) secao(ctx context.Context, e tenant.EmpresaID, modelo string, hoje Data) (secaoDoRelatorio, error) {
	switch modelo {
	case RelResumoDoMes:
		return m.secaoResumo(ctx, e, hoje)
	case RelContasAPagarSemana:
		return m.secaoDaSemana(ctx, e, hoje, Despesa)
	case RelContasAReceberSemana:
		return m.secaoDaSemana(ctx, e, hoje, Receita)
	case RelDREDoMes:
		return m.secaoDRE(ctx, e, hoje)
	default:
		return m.secaoDevedores(ctx, e)
	}
}

func nomeDoMes(d Data) string {
	return mesesPorExtenso[d.Mes()-1] + " de " + strconv.Itoa(d.Ano())
}

func (m *Modulo) secaoResumo(ctx context.Context, e tenant.EmpresaID, hoje Data) (secaoDoRelatorio, error) {
	mes := mesDosRelatorios(hoje)
	dre, err := m.calcularDRE(ctx, e, []string{mes.String()[:len(formatoDoMes)]}, "")
	if err != nil {
		return secaoDoRelatorio{}, err
	}
	abertas, err := m.pendentesAte(ctx, e, hoje.MaisDias(-1), 1000)
	if err != nil {
		return secaoDoRelatorio{}, err
	}
	var aPagar, aReceber Dinheiro
	nPagar, nReceber := 0, 0
	for _, c := range abertas {
		if c.Tipo == Despesa {
			aPagar += c.liquido()
			nPagar++
		} else {
			aReceber += c.liquido()
			nReceber++
		}
	}
	titulo := "Resumo do mês (" + nomeDoMes(mes) + ")"
	var b strings.Builder
	b.WriteString(estiloDaTabela)
	linha := func(rotulo, valor string) {
		b.WriteString("<tr><td>" + rotulo + `</td><td align="right"><b>` + valor + "</b></td></tr>")
	}
	linha("Receitas", dre.Totais.Receitas.reais())
	linha("Despesas", dre.Totais.Despesas.reais())
	linha("Resultado", dre.Totais.Resultado.reais())
	linha("A pagar atrasadas ("+strconv.Itoa(nPagar)+")", aPagar.reais())
	linha("A receber atrasadas ("+strconv.Itoa(nReceber)+")", aReceber.reais())
	b.WriteString("</table>")
	b.WriteString(`<p style="color:#667085;font-size:12px">Receitas e despesas pela competência, pagas ou em aberto ` +
		"(como na DRE); as atrasadas, até ontem.</p>")
	csv := [][]string{
		{"Item", "Valor"},
		{"Receitas", dre.Totais.Receitas.planilha()},
		{"Despesas", dre.Totais.Despesas.planilha()},
		{"Resultado", dre.Totais.Resultado.planilha()},
		{"A pagar atrasadas", aPagar.planilha()},
		{"A receber atrasadas", aReceber.planilha()},
	}
	return secaoDoRelatorio{titulo: titulo, html: b.String(), csv: csv, nome: "resumo-do-mes"}, nil
}

// secaoDaSemana: as contas em aberto do tipo até daqui a 6 dias, as atrasadas primeiro.
func (m *Modulo) secaoDaSemana(ctx context.Context, e tenant.EmpresaID, hoje Data, tipo string) (secaoDoRelatorio, error) {
	todas, err := m.pendentesAte(ctx, e, hoje.MaisDias(6), 2000)
	if err != nil {
		return secaoDoRelatorio{}, err
	}
	titulo, nome, coluna := "Contas a pagar da semana", "contas-a-pagar", "Fornecedor"
	if tipo == Receita {
		titulo, nome, coluna = "Contas a receber da semana", "contas-a-receber", "Cliente"
	}
	csv := [][]string{{"Vencimento", "Descrição", coluna, "Categoria", "Valor", "Atrasada"}}
	var b strings.Builder
	var total Dinheiro
	n := 0
	for _, c := range todas {
		if c.Tipo != tipo {
			continue
		}
		atrasada := dataGravada(c.DataVencimento).Antes(hoje)
		total += c.liquido()
		n++
		marca := ""
		if atrasada {
			marca = "sim"
		}
		csv = append(csv, []string{dataNaPlanilha(c.DataVencimento), c.Descricao, c.FornecedorOuClienteNome,
			c.Categoria, c.liquido().planilha(), marca})
		if n > linhasNoRelatorio {
			continue
		}
		if n == 1 {
			b.WriteString(estiloDaTabela + `<tr><th align="left">Vencimento</th><th align="left">Conta</th>` +
				`<th align="right">Valor</th></tr>`)
		}
		b.WriteString("<tr><td>" + dataNaPlanilha(c.DataVencimento))
		if atrasada {
			b.WriteString(atrasadaNoHTML)
		}
		b.WriteString("</td><td>" + escapar(c.Descricao))
		if c.FornecedorOuClienteNome != "" {
			b.WriteString(" — " + escapar(c.FornecedorOuClienteNome))
		}
		b.WriteString(`</td><td align="right">` + c.liquido().reais() + "</td></tr>")
	}
	if n == 0 {
		b.WriteString("<p>Nenhuma conta em aberto até " + hoje.MaisDias(6).t.Format("02/01") + ".</p>")
	} else {
		b.WriteString("</table>")
		if n > linhasNoRelatorio {
			b.WriteString("<p>E mais " + strconv.Itoa(n-linhasNoRelatorio) + " contas (todas na planilha e no Modul).</p>")
		}
		b.WriteString("<p>" + plural(n, "conta", "contas") + ", total <b>" + total.reais() + "</b> (atrasadas inclusive).</p>")
	}
	return secaoDoRelatorio{titulo: titulo, html: b.String(), csv: csv, nome: nome}, nil
}

func (m *Modulo) secaoDRE(ctx context.Context, e tenant.EmpresaID, hoje Data) (secaoDoRelatorio, error) {
	mes := mesDosRelatorios(hoje)
	dre, err := m.calcularDRE(ctx, e, []string{mes.String()[:len(formatoDoMes)]}, "")
	if err != nil {
		return secaoDoRelatorio{}, err
	}
	var b strings.Builder
	csv := [][]string{{"Grupo", "Categoria", "Valor"}}
	b.WriteString(estiloDaTabela)
	grupo := func(nome string, linhas []linhaDaDRE, total Dinheiro) {
		b.WriteString(`<tr><td colspan="2"><b>` + nome + `</b></td><td align="right"><b>` + total.reais() + "</b></td></tr>")
		for _, l := range linhas {
			b.WriteString(`<tr><td></td><td>` + escapar(categoriaOuSem(l.Categoria)) + `</td><td align="right">` +
				l.Total.reais() + "</td></tr>")
			csv = append(csv, []string{nome, categoriaOuSem(l.Categoria), l.Total.planilha()})
		}
	}
	grupo("Receitas", dre.Receitas, dre.Totais.Receitas)
	grupo("Despesas", dre.Despesas, dre.Totais.Despesas)
	b.WriteString(`<tr><td colspan="2"><b>Resultado</b></td><td align="right"><b>` + dre.Totais.Resultado.reais() +
		"</b></td></tr></table>")
	csv = append(csv, []string{"Resultado", "", dre.Totais.Resultado.planilha()})
	return secaoDoRelatorio{titulo: "DRE do mês (" + nomeDoMes(mes) + ")", html: b.String(), csv: csv, nome: "dre-do-mes"}, nil
}

func categoriaOuSem(c string) string {
	if c == "" {
		return "Sem categoria"
	}
	return c
}

func (m *Modulo) secaoDevedores(ctx context.Context, e tenant.EmpresaID) (secaoDoRelatorio, error) {
	devedores, err := m.devedores(ctx, e)
	if err != nil {
		return secaoDoRelatorio{}, err
	}
	csv := [][]string{{"Cliente", "Contas", "Maior atraso (dias)", "Total"}}
	var b strings.Builder
	var total Dinheiro
	if len(devedores) == 0 {
		b.WriteString("<p>Ninguém deve nada vencido.</p>")
	} else {
		b.WriteString(estiloDaTabela + `<tr><th align="left">Cliente</th><th align="right">Contas</th>` +
			`<th align="right">Maior atraso</th><th align="right">Total</th></tr>`)
	}
	for i, d := range devedores {
		total += d.Total
		csv = append(csv, []string{d.Nome, strconv.Itoa(d.Quantidade), strconv.Itoa(d.MaiorAtrasoEmDias), d.Total.planilha()})
		if i >= linhasNoRelatorio {
			continue
		}
		b.WriteString("<tr><td>" + escapar(d.Nome) + `</td><td align="right">` + strconv.Itoa(d.Quantidade) +
			`</td><td align="right">` + strconv.Itoa(d.MaiorAtrasoEmDias) + ` dias</td><td align="right">` +
			d.Total.reais() + "</td></tr>")
	}
	if len(devedores) > 0 {
		b.WriteString("</table><p>Total vencido: <b>" + total.reais() + "</b></p>")
	}
	return secaoDoRelatorio{titulo: "Quem me deve", html: b.String(), csv: csv, nome: "quem-me-deve"}, nil
}

func plural(n int, um, varios string) string {
	if n == 1 {
		return "1 " + um
	}
	return strconv.Itoa(n) + " " + varios
}
