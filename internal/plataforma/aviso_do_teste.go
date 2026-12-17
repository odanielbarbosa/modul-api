package plataforma

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/trava"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// Avisos do fim do teste grátis, por e-mail, a quem pode assinar (usuário ativo com MINHA_EMPRESA_EDITAR) na empresa
// titular: uma semana antes, três dias antes, no último dia e logo depois que acabou. Quem já tem plano valendo não
// recebe. Cada aviso vai uma vez só: o item EMPRESA#<e> / AVISO_DO_TESTE guarda o último passo mandado e é gravado na
// mesma transação que põe os e-mails na fila.

const (
	horaDoAvisoDoTeste   = 9 // de São Paulo
	travaDoAvisoDoTeste  = "plataforma.aviso-do-teste"
	skDoAvisoDoTeste     = "AVISO_DO_TESTE"
	destinatariosDoAviso = 5
	// diasDepoisDoFim: o "acabou" ainda vai até tantos dias depois (a rotina pode ter ficado parada).
	diasDepoisDoFim = 3
)

// situacaoDosPlanos é o que o aviso pergunta ao módulo de licenças: o plano da empresa e até quando vai o teste.
type situacaoDosPlanos interface {
	SituacaoDoPlano(ctx context.Context, empresa tenant.EmpresaID) (licencasapi.SituacaoDoPlano, error)
}

// passoDoAvisoDoTeste diz qual aviso é o de hoje (vazio = nenhum) e quantos dias faltam para o último dia do teste.
func passoDoAvisoDoTeste(s licencasapi.SituacaoDoPlano, hoje string) (passo string, dias int) {
	temPlano := s.PlanoID != "" && (s.ValidoAte == "" || s.ValidoAte >= hoje)
	fim, erroDoFim := time.Parse(time.DateOnly, s.TesteAte)
	dia, erroDoDia := time.Parse(time.DateOnly, hoje)
	if temPlano || erroDoFim != nil || erroDoDia != nil {
		return "", 0
	}
	dias = int(fim.Sub(dia).Hours() / 24)
	switch {
	case dias > 7 || dias < -diasDepoisDoFim:
		return "", dias
	case dias > 3:
		return "7", dias
	case dias > 0:
		return "3", dias
	case dias == 0:
		return "0", dias
	default:
		return "fim", dias
	}
}

func emailDoFimDoTeste(nome, empresa, testeAte string, dias int, urlApp string) (string, string) {
	fim := testeAte
	if d, err := time.Parse(time.DateOnly, testeAte); err == nil {
		fim = d.Format("02/01/2006")
	}
	assunto, titulo, quando := "", "", ""
	switch {
	case dias < 0:
		assunto, titulo = "Seu teste grátis do ModuLIA acabou", "Seu teste acabou"
		quando = "O teste gr&aacute;tis da <strong>%s</strong> acabou em " + fim + "."
	case dias == 0:
		assunto, titulo = "Hoje é o último dia do seu teste do ModuLIA", "Hoje &eacute; o &uacute;ltimo dia"
		quando = "O teste gr&aacute;tis da <strong>%s</strong> vai at&eacute; hoje, " + fim + "."
	case dias == 1:
		assunto, titulo = "Seu teste do ModuLIA acaba amanhã", "Seu teste acaba amanh&atilde;"
		quando = "O teste gr&aacute;tis da <strong>%s</strong> vai at&eacute; amanh&atilde;, " + fim + "."
	default:
		n := strconv.Itoa(dias)
		assunto, titulo = "Faltam "+n+" dias do seu teste do ModuLIA", "Faltam "+n+" dias do seu teste"
		quando = "O teste gr&aacute;tis da <strong>%s</strong> vai at&eacute; " + fim + "."
	}
	detalhe := "Para continuar usando sem parar, escolha um plano. D&aacute; para pagar no Pix, boleto ou cart&atilde;o, " +
		"sem fidelidade. O que voc&ecirc; j&aacute; lan&ccedil;ou continua guardado."
	if dias < 0 {
		detalhe = "O que voc&ecirc; lan&ccedil;ou continua guardado: &eacute; s&oacute; escolher um plano para voltar a " +
			"usar de onde parou. D&aacute; para pagar no Pix, boleto ou cart&atilde;o, sem fidelidade."
	}
	return assunto, layoutDoEmail(titulo, "Ol&aacute;, "+esc(nome)+"! "+fmt.Sprintf(quando, esc(empresa)), detalhe,
		"Ver os planos", urlApp+"/assinatura",
		"Voc&ecirc; recebeu este e-mail porque pode assinar pela sua empresa no ModuLIA.")
}

// RodarAvisosDoTeste agenda a rotina diária (9h de São Paulo), uma cópia da API por vez.
func (m *Modulo) RodarAvisosDoTeste(ctx context.Context, travas *trava.Travas) {
	for {
		agora := m.relogio.Agora().In(fuso)
		proxima := time.Date(agora.Year(), agora.Month(), agora.Day(), horaDoAvisoDoTeste, 0, 0, 0, fuso)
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
		_, err := travas.Executar(ctx, travaDoAvisoDoTeste, time.Hour, func(ctx context.Context) error {
			n, err := m.AvisarFimDoTeste(ctx)
			slog.InfoContext(ctx, "avisos do fim do teste grátis", "empresas", n)
			return err
		})
		if err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "avisos do fim do teste grátis falharam", "erro", err)
		}
	}
}

// AvisarFimDoTeste manda os avisos de hoje e diz quantas empresas receberam. Erro numa empresa não para as outras.
func (m *Modulo) AvisarFimDoTeste(ctx context.Context) (int, error) {
	if m.planos == nil {
		return 0, nil
	}
	todas, err := m.empresas.todas(ctx)
	if err != nil {
		return 0, err
	}
	avisadas := 0
	var falhas []error
	for _, e := range todas {
		if e.Situacao != EmpresaAtiva || !e.Titular() {
			continue
		}
		mandou, err := m.avisarFimDoTesteDa(ctx, e)
		if err != nil {
			falhas = append(falhas, fmt.Errorf("empresa %s: %w", e.ID, err))
			continue
		}
		if mandou {
			avisadas++
		}
	}
	return avisadas, errors.Join(falhas...)
}

func (m *Modulo) avisarFimDoTesteDa(ctx context.Context, e Empresa) (bool, error) {
	id := idDaEmpresa(e.ID)
	situacao, err := m.planos.SituacaoDoPlano(ctx, id)
	if err != nil {
		return false, err
	}
	passo, dias := passoDoAvisoDoTeste(situacao, m.relogio.Agora().In(fuso).Format(time.DateOnly))
	if passo == "" {
		return false, nil
	}
	usuarios, err := m.usuarios.daEmpresa(ctx, id)
	if err != nil {
		return false, err
	}
	nome := e.NomeFantasia
	if nome == "" {
		nome = e.RazaoSocial
	}
	// A marca: o mesmo passo do mesmo prazo não repete; prazo novo (o operador estendeu o teste) começa de novo.
	marca := chave(dynamo.DaEmpresa(id), skDoAvisoDoTeste)
	marca["passo"], marca["testeAte"] = texto(passo), texto(situacao.TesteAte)
	itens := []types.TransactWriteItem{{Put: &types.Put{
		TableName: aws.String(m.tabela), Item: marca,
		ConditionExpression:       aws.String("attribute_not_exists(PK) OR passo <> :p OR testeAte <> :t"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":p": texto(passo), ":t": texto(situacao.TesteAte)},
	}}}
	for _, u := range usuarios {
		if !u.Ativo() || !strings.Contains(u.Email, "@") || !contem(u.Acessos, acessoMinhaEmpresaEditar) {
			continue
		}
		assunto, html := emailDoFimDoTeste(u.Nome, nome, situacao.TesteAte, dias, m.cfg.URLDoApp)
		item, err := m.emailNaFila(u.Email, assunto, html)
		if err != nil {
			return false, err
		}
		if itens = append(itens, item); len(itens) > destinatariosDoAviso {
			break
		}
	}
	if len(itens) == 1 {
		return false, nil // ninguém para avisar
	}
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	if indiceRecusado(err) == 0 {
		return false, nil // este aviso já foi
	}
	return err == nil, err
}
