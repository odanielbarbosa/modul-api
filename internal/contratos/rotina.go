package contratos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/email"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// nomeDaRotina é a trava da rotina diária (o mesmo nome do Java).
const nomeDaRotina = "contratos.vencimentos"

// Rodar agenda a rotina diária às 7h (horário de São Paulo), com trava (só uma cópia da API roda).
func (m *Modulo) Rodar(ctx context.Context) {
	go func() {
		for {
			agora := m.relogio.Agora().In(fuso)
			proxima := time.Date(agora.Year(), agora.Month(), agora.Day(), 7, 0, 0, 0, fuso)
			if !proxima.After(agora) {
				proxima = proxima.AddDate(0, 0, 1)
			}
			espera := time.NewTimer(proxima.Sub(agora))
			select {
			case <-ctx.Done():
				espera.Stop()
				return
			case <-espera.C:
			}
			_, err := m.travas.Executar(ctx, nomeDaRotina, time.Hour, func(ctx context.Context) error {
				n, err := m.ProcessarVencimentos(ctx)
				slog.InfoContext(ctx, "contratos: rotina diária", "contratosAlterados", n)
				return err
			})
			if err != nil {
				slog.ErrorContext(ctx, "contratos: rotina diária falhou", "erro", err)
			}
		}
	}()
}

// ProcessarVencimentos é a rotina diária (ProcessarVencimentosUseCase do Java), empresa por empresa (só as com a
// licença do módulo): renova os contratos com renovação automática cujo fim passou, manda o aviso de vencimento
// (uma vez por data de fim) e o de reajuste (uma vez por data-base) a quem edita contratos e ao e-mail extra do
// contrato. Devolve quantos contratos mudaram; o erro de uma empresa não para as outras. Cada contrato numa transação (o contrato, o histórico e os e-mails).
func (m *Modulo) ProcessarVencimentos(ctx context.Context) (int, error) {
	nome, _, _ := dynamo.Indice(1)
	_, pk, _ := dynamo.Indice(1)
	itens, err := m.consultar(ctx, &dynamodb.QueryInput{
		IndexName:                 aws.String(nome),
		KeyConditionExpression:    aws.String(pk + " = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(pkDaRotina())},
	})
	if err != nil {
		return 0, err
	}
	porEmpresa := map[string][]string{}
	var ordem []string
	for _, item := range itens {
		var k struct {
			SK string `dynamodbav:"GSI1SK"`
		}
		if err := attributevalue.UnmarshalMap(item, &k); err != nil {
			return 0, err
		}
		empresaTexto, contrato, ok := strings.Cut(k.SK, "#")
		if !ok {
			continue
		}
		if _, visto := porEmpresa[empresaTexto]; !visto {
			ordem = append(ordem, empresaTexto)
		}
		porEmpresa[empresaTexto] = append(porEmpresa[empresaTexto], contrato)
	}
	return porCadaEmpresa(ctx, ordem, func(e tenant.EmpresaID) (int, error) {
		licenciada, err := m.licencas.Vigente(ctx, e, Codigo)
		if err != nil || !licenciada {
			return 0, err
		}
		return m.processarEmpresa(ctx, e, porEmpresa[e.String()])
	})
}

// porCadaEmpresa soma o que processar fez em cada empresa. O erro de uma fica no log e não para as outras (só o fim do
// contexto para); no fim, voltam todos juntos.
func porCadaEmpresa(ctx context.Context, empresas []string, processar func(tenant.EmpresaID) (int, error)) (int, error) {
	total := 0
	var falhas []error
	for _, texto := range empresas {
		if err := ctx.Err(); err != nil {
			return total, errors.Join(append(falhas, err)...)
		}
		id, err := uuid.Parse(texto)
		if err != nil {
			continue
		}
		n, err := processar(tenant.DaRotina(id))
		total += n
		if err != nil {
			slog.ErrorContext(ctx, "contratos: rotina diária falhou numa empresa", "empresaId", id.String(), "erro", err)
			falhas = append(falhas, fmt.Errorf("empresa %s: %w", id, err))
		}
	}
	return total, errors.Join(falhas...)
}

func (m *Modulo) processarEmpresa(ctx context.Context, e tenant.EmpresaID, contratos []string) (int, error) {
	hoje := m.hoje()
	var responsaveis []string
	carregados := false
	alterados := 0
	for _, id := range contratos {
		antes, ok, err := m.contrato(ctx, e, id)
		if err != nil {
			return alterados, err
		}
		if !ok || !antes.naRotina() {
			continue
		}
		candidato := (antes.DataFim != "" && !antes.fim().Depois(hoje.MaisDias(diasAFrenteNaRotina))) ||
			(antes.temValor() && antes.IndiceDeReajuste != Nenhum)
		if !candidato {
			continue
		}
		depois := antes
		renovou := depois.renovarAutomaticamente(hoje)
		mudou := renovou
		var mensagens []email.Mensagem
		if depois.precisaDeAviso(hoje) || depois.precisaDeAvisoDeReajuste(hoje) {
			if !carregados {
				if responsaveis, err = m.usuarios.EmailsAtivosComAcesso(ctx, e, AcessoEditar); err != nil {
					return alterados, err
				}
				carregados = true
			}
		}
		if depois.precisaDeAviso(hoje) {
			mensagens = append(mensagens, m.avisoDeVencimento(depois, responsaveis, hoje)...)
			depois.AvisoEnviadoParaFim = depois.DataFim
			mudou = true
		}
		if depois.precisaDeAvisoDeReajuste(hoje) {
			s, err := m.sugerir(ctx, depois, hoje)
			if err != nil {
				return alterados, err
			}
			mensagens = append(mensagens, m.avisoDeReajuste(depois, s, responsaveis, hoje)...)
			depois.AvisoDeReajusteEnviadoPara = s.dataBase.String()
			mudou = true
		}
		if !mudou {
			continue
		}
		if err := m.gravarDaRotina(ctx, e, antes, depois, renovou, mensagens, hoje); err != nil {
			if errors.Is(err, erros.VersaoDesatualizada) {
				continue // alguém mudou o contrato agora: fica para amanhã
			}
			return alterados, err
		}
		alterados++
	}
	return alterados, nil
}

// itensPorTransacao: o limite do DynamoDB numa transação.
const itensPorTransacao = 100

// gravarDaRotina grava o contrato (versão lida), a renovação no histórico e os e-mails numa transação; e-mails
// além do limite de uma transação vão nas seguintes.
func (m *Modulo) gravarDaRotina(ctx context.Context, e tenant.EmpresaID, antes, depois Contrato, renovou bool,
	mensagens []email.Mensagem, hoje Data) error {
	var resto []email.Mensagem
	err := m.salvar(ctx, e, antes, &depois, func(t *transacao) error {
		if renovou {
			a := m.novaAlteracao(antes, depois, Renovacao, hoje, "Renovação automática por "+
				strconv.Itoa(depois.MesesDeRenovacao)+" meses, até "+depois.fim().br(), nil, autor{})
			if err := m.gravarAlteracao(ctx, e, a)(t); err != nil {
				return err
			}
		}
		cabem := min(len(mensagens), itensPorTransacao-t.tamanho())
		for _, msg := range mensagens[:cabem] {
			if err := m.porEmail(t, msg); err != nil {
				return err
			}
		}
		resto = mensagens[cabem:]
		return nil
	})
	if err != nil {
		return err
	}
	for de := 0; de < len(resto); de += itensPorTransacao {
		t := m.novaTransacao()
		for _, msg := range resto[de:min(de+itensPorTransacao, len(resto))] {
			if err := m.porEmail(t, msg); err != nil {
				return err
			}
		}
		if err := m.executar(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

func (m *Modulo) porEmail(t *transacao, msg email.Mensagem) error {
	if m.fila == nil {
		return nil
	}
	item, err := email.NaTransacao(m.fila, msg)
	if err != nil {
		return err
	}
	t.itens = append(t.itens, item)
	return nil
}

// destinatarios: quem edita contratos e o e-mail extra do contrato, sem repetir.
func destinatarios(c Contrato, responsaveis []string) []string {
	vistos := map[string]bool{}
	var para []string
	for _, e := range append(append([]string{}, responsaveis...), c.EmailDeAviso) {
		if e != "" && !vistos[e] {
			vistos[e] = true
			para = append(para, e)
		}
	}
	return para
}

func (m *Modulo) linkDoModulo() string {
	return strings.TrimRight(m.cfg.URLDoApp, "/") + "/contratos"
}

func quandoEmDias(dias int) string {
	switch dias {
	case 0:
		return "hoje"
	case 1:
		return "amanhã"
	}
	return "em " + strconv.Itoa(dias) + " dias"
}

// avisoDeVencimento é o e-mail "Contrato nº N vence ..." para cada destinatário.
func (m *Modulo) avisoDeVencimento(c Contrato, responsaveis []string, hoje Data) []email.Mensagem {
	quando := quandoEmDias(diasEntre(hoje, c.fim()))
	assunto := "Contrato nº " + strconv.FormatInt(c.Numero, 10) + " vence " + quando
	renovacao := "<p>Ele <b>não</b> tem renovação automática: renove ou encerre no ModuLIA.</p>"
	if c.RenovacaoAutomatica {
		renovacao = "<p>Ele tem renovação automática: se nada for feito, a vigência será estendida por " +
			strconv.Itoa(c.MesesDeRenovacao) + " meses.</p>"
	}
	corpo := "<p>O contrato nº " + strconv.FormatInt(c.Numero, 10) + " — <b>" + escapar(c.Titulo) + "</b>, com " +
		escapar(c.ParteNome) + " — vence " + quando + " (" + c.fim().br() + ").</p>" + renovacao +
		"<p><a href=\"" + m.linkDoModulo() + "\">Abrir os Contratos</a></p>"
	return mensagensPara(destinatarios(c, responsaveis), assunto, corpo)
}

// avisoDeReajuste é o e-mail "Reajuste do contrato nº N ..." com o acumulado do índice e o valor sugerido.
func (m *Modulo) avisoDeReajuste(c Contrato, s sugestaoDeReajuste, responsaveis []string, hoje Data) []email.Mensagem {
	dias := diasEntre(hoje, s.dataBase)
	quando := quandoEmDias(dias)
	previsto := ""
	if dias < 0 {
		quando, previsto = "desde "+s.dataBase.br(), "previsto "
	}
	assunto := "Reajuste do contrato nº " + strconv.FormatInt(c.Numero, 10) + " " + quando
	indice := nomeDoIndice(s.indice)
	var percentual string
	switch {
	case s.variacao != nil:
		percentual = "<p>" + indice + " acumulado em 12 meses (" + s.variacao.de.mesBr() + " a " +
			s.variacao.ate.mesBr() + "): <b>" + Percentual(s.variacao.centesimos*100).texto() + "</b>. Valor atual " +
			s.valorAtual.reais() + " → valor sugerido <b>" + s.valorSugerido.reais() + "</b>.</p>"
	case s.indice == Outro:
		percentual = "<p>Valor atual " + s.valorAtual.reais() + ". Informe o percentual do reajuste no ModuLIA.</p>"
	default:
		percentual = "<p>Valor atual " + s.valorAtual.reais() + ". Não deu para consultar o " + indice +
			" agora: confira o percentual e informe no ModuLIA.</p>"
	}
	corpo := "<p>O contrato nº " + strconv.FormatInt(c.Numero, 10) + " — <b>" + escapar(c.Titulo) + "</b>, com " +
		escapar(c.ParteNome) + " — tem reajuste anual " + previsto + quando + " (data-base " + s.dataBase.br() +
		", índice " + indice + ").</p>" + percentual +
		"<p>O ModuLIA não aplica o reajuste sozinho: use \"Aplicar reajuste\" no contrato.</p>" +
		"<p><a href=\"" + m.linkDoModulo() + "\">Abrir os Contratos</a></p>"
	return mensagensPara(destinatarios(c, responsaveis), assunto, corpo)
}

func mensagensPara(para []string, assunto, corpo string) []email.Mensagem {
	lista := make([]email.Mensagem, 0, len(para))
	for _, p := range para {
		lista = append(lista, email.Mensagem{Para: p, Assunto: assunto, CorpoHTML: corpo})
	}
	return lista
}

// ---------------------------------------------------------------------------------------------------------------
// Exclusão da empresa

// LimparEmpresa apaga um lote dos itens da empresa no módulo (para a exclusão definitiva de empresa da plataforma) e
// diz quantos apagou; quando não sobra nada, apaga os PDFs da empresa e devolve 0.
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	lote = min(max(lote, 1), itensPorTransacao)
	out, err := m.c.API.Query(ctx, &dynamodb.QueryInput{
		TableName:                 aws.String(m.tabela),
		KeyConditionExpression:    aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":pk": s(dynamo.DaEmpresa(e))},
		ProjectionExpression:      aws.String("PK, SK"),
		ConsistentRead:            aws.Bool(true),
		Limit:                     aws.Int32(int32(lote)),
	})
	if err != nil {
		return 0, err
	}
	if len(out.Items) == 0 {
		return 0, m.arquivos.ApagarTodos(ctx, e, pastaDosArquivos)
	}
	t := m.novaTransacao()
	for _, item := range out.Items {
		t.excluir(map[string]types.AttributeValue{dynamo.PK: item[dynamo.PK], dynamo.SK: item[dynamo.SK]}, "")
	}
	return len(out.Items), m.executar(ctx, t)
}
