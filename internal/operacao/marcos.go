package operacao

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Marcos da empresa: a primeira obra, a primeira mensagem e o primeiro lançamento da LIA, e os dias em que alguém usou
// de verdade. Saem das requisições que deram certo (Medir), num item por empresa (EMPRESA#<e> / MARCOS). Ativada = tem
// obra e um lançamento feito pela LIA; a hora é a do que veio por último.

const (
	skDosMarcos          = "MARCOS"
	skDaQualificacao     = "QUALIFICACAO"
	rotaDaMensagem       = "/lia/interpretar"
	rotaLancamentoDaLia  = "/marcos/lancamento-da-lia"
	rotaDaQualificacao   = "/minha-empresa/qualificacao"
	acessoDaMinhaEmpresa = "MINHA_EMPRESA_EDITAR"

	marcoObra       = "obraEm"
	marcoMensagem   = "mensagemEm"
	marcoLancamento = "lancamentoEm"
)

type marcosPendentes struct {
	primeiros map[string]time.Time
	dias      map[string]bool
}

type capturaDeMarcos struct {
	mu        sync.Mutex
	pendentes map[string]*marcosPendentes
	// jaGravados evita regravar o mesmo marco a cada requisição da empresa.
	jaGravados map[string]bool
}

func novaCapturaDeMarcos() *capturaDeMarcos {
	return &capturaDeMarcos{pendentes: map[string]*marcosPendentes{}, jaGravados: map[string]bool{}}
}

func (c *capturaDeMarcos) registrar(agora time.Time, med web.Medida, modulo, rota string) {
	if med.EmpresaID == "" || med.Status < 200 || med.Status > 299 || med.Metodo == http.MethodGet {
		return
	}
	var marcos []string
	if med.Anotacoes[web.AnotacaoObraCriada] != "" {
		marcos = append(marcos, marcoObra)
	}
	switch rota {
	case rotaDaMensagem:
		marcos = append(marcos, marcoMensagem)
	case rotaLancamentoDaLia:
		marcos = append(marcos, marcoLancamento)
	}
	dia := ""
	if modulo != "" || len(marcos) > 0 {
		dia = diaEmSaoPaulo(agora)
	}
	if dia == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.jaGravados) > limiteDeChaves {
		c.jaGravados = map[string]bool{}
	}
	novo := func(chave string) bool {
		k := med.EmpresaID + "#" + chave
		if c.jaGravados[k] {
			return false
		}
		c.jaGravados[k] = true
		return true
	}
	p := c.pendentes[med.EmpresaID]
	if p == nil {
		p = &marcosPendentes{primeiros: map[string]time.Time{}, dias: map[string]bool{}}
	}
	if novo(dia) {
		p.dias[dia] = true
	}
	for _, marco := range marcos {
		if novo(marco) {
			p.primeiros[marco] = agora
		}
	}
	if len(p.dias)+len(p.primeiros) > 0 {
		c.pendentes[med.EmpresaID] = p
	}
}

func (c *capturaDeMarcos) retirar() map[string]*marcosPendentes {
	c.mu.Lock()
	defer c.mu.Unlock()
	lote := c.pendentes
	c.pendentes = map[string]*marcosPendentes{}
	return lote
}

// esquecer deixa a empresa tentar de novo depois de uma falha ao gravar.
func (c *capturaDeMarcos) esquecer(empresa string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k := range c.jaGravados {
		if strings.HasPrefix(k, empresa+"#") {
			delete(c.jaGravados, k)
		}
	}
}

func (m *Modulo) gravarMarcos(ctx context.Context) {
	for empresa, p := range m.marcos.retirar() {
		pk, ok := pkDaEmpresa(empresa)
		if !ok || m.excluidas.contem(empresa) {
			continue
		}
		valores := map[string]types.AttributeValue{}
		var partes, sets []string
		for marco, em := range p.primeiros {
			sets = append(sets, marco+" = if_not_exists("+marco+", :"+marco+")")
			valores[":"+marco] = n(ms(em))
		}
		if len(sets) > 0 {
			partes = append(partes, "SET "+strings.Join(sets, ", "))
		}
		if len(p.dias) > 0 {
			var dias []string
			for d := range p.dias {
				dias = append(dias, d)
			}
			valores[":dias"] = &types.AttributeValueMemberSS{Value: dias}
			partes = append(partes, "ADD diasDeUso :dias")
		}
		if _, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{TableName: aws.String(m.tabela),
			Key: chave(pk, skDosMarcos), UpdateExpression: aws.String(strings.Join(partes, " ")),
			ExpressionAttributeValues: valores}); err != nil {
			m.marcos.esquecer(empresa)
			slog.WarnContext(ctx, "Campanhas: marcos da empresa descartados, falha ao gravar", "erro", err.Error())
		}
	}
}

// registrarLancamentoDaLia: o front avisa que a pessoa gravou o que a LIA preparou (a gravação em si é a do módulo).
// O marco sai da própria requisição, no Medir.
func (m *Modulo) registrarLancamentoDaLia(w http.ResponseWriter, _ *http.Request) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type marcosDaEmpresa struct {
	obra, mensagem, lancamento time.Time
	diasDeUso                  int
	teste                      bool
	qualificacao               qualificacao
}

func (m marcosDaEmpresa) ativada() time.Time {
	if m.obra.IsZero() || m.lancamento.IsZero() {
		return time.Time{}
	}
	if m.obra.After(m.lancamento) {
		return m.obra
	}
	return m.lancamento
}

func (m *Modulo) lerMarcos(ctx context.Context, e tenant.EmpresaID) (marcosDaEmpresa, error) {
	var r marcosDaEmpresa
	itens, err := m.particao(ctx, dynamo.DaEmpresa(e), skDosMarcos, skDaQualificacao)
	if err != nil {
		return r, err
	}
	for _, item := range itens {
		switch texto(item, dynamo.SK) {
		case skDosMarcos:
			r.obra, r.mensagem = deMs(numero(item, marcoObra)), deMs(numero(item, marcoMensagem))
			r.lancamento = deMs(numero(item, marcoLancamento))
			if dias, ok := item["diasDeUso"].(*types.AttributeValueMemberSS); ok {
				r.diasDeUso = len(dias.Value)
			}
			r.teste = numero(item, "teste") == 1
		case skDaQualificacao:
			r.qualificacao = qualificacaoDoItem(item)
		}
	}
	return r, nil
}

// ---------------------------------------------------------------------------------------------------------------
// GET e PUT /minha-empresa/qualificacao: as três perguntas opcionais do Início (quem é, quantas obras, como controla
// hoje). Responder tudo vazio = pulou, e não pergunta mais.

type qualificacao struct {
	Papel    *string `json:"papel"`
	Obras    *string `json:"obras"`
	Controle *string `json:"controle"`
}

type respostaDaQualificacao struct {
	Respondida bool `json:"respondida"`
	qualificacao
}

var (
	papeis    = []string{"DONO", "ENGENHEIRO", "ADMINISTRATIVO", "OUTRO"}
	obras     = []string{"UMA", "DE_2_A_5", "DE_6_A_10", "MAIS_DE_10"}
	controles = []string{"PLANILHA", "OUTRO_SISTEMA", "NADA"}
)

func qualificacaoDoItem(item map[string]types.AttributeValue) qualificacao {
	return qualificacao{nuloSeVazio(texto(item, "papel")), nuloSeVazio(texto(item, "obras")),
		nuloSeVazio(texto(item, "controle"))}
}

func (m *Modulo) lerQualificacao(w http.ResponseWriter, r *http.Request) error {
	e, _ := tenant.DoContexto(r.Context())
	out, err := m.c.API.GetItem(r.Context(), &dynamodb.GetItemInput{TableName: aws.String(m.tabela),
		Key: chave(dynamo.DaEmpresa(e), skDaQualificacao)})
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDaQualificacao{out.Item != nil, qualificacaoDoItem(out.Item)})
}

func (m *Modulo) gravarQualificacao(w http.ResponseWriter, r *http.Request) error {
	var p qualificacao
	if err := web.LerJSON(r, &p); err != nil {
		return err
	}
	e, _ := tenant.DoContexto(r.Context())
	item := chave(dynamo.DaEmpresa(e), skDaQualificacao)
	item["respondidaEm"] = n(ms(m.relogio.Agora()))
	for _, campo := range []struct {
		nome    string
		valor   *string
		aceitos []string
	}{{"papel", p.Papel, papeis}, {"obras", p.Obras, obras}, {"controle", p.Controle, controles}} {
		if campo.valor == nil {
			continue
		}
		if !slices.Contains(campo.aceitos, *campo.valor) {
			return dadosInvalidos(campo.nome + " inválido: use " + strings.Join(campo.aceitos, ", "))
		}
		item[campo.nome] = s(*campo.valor)
	}
	if _, err := m.c.Gravar(r.Context(), &dynamodb.PutItemInput{TableName: aws.String(m.tabela), Item: item}); err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, respostaDaQualificacao{true, p})
}
