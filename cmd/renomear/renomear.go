package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
)

// Item é um item do DynamoDB.
type Item = map[string]types.AttributeValue

// Regra transforma um item (uma cópia: pode mexer à vontade). Devolve o que mudou, uma descrição por tipo de mudança;
// nada = o item já está no formato novo. Erro de conflito (errConflito) = o item não pode ser migrado sem perder dado.
type Regra func(it Item) ([]string, error)

// errConflito marca um item que a regra recusou (ex.: o atributo novo já existe ao lado do antigo).
type errConflito struct{ motivo string }

func (e errConflito) Error() string { return e.motivo }

func conflito(formato string, args ...any) error { return errConflito{fmt.Sprintf(formato, args...)} }

// Resumo é o que mudou (ou mudaria, no --seco), por tabela.
type Resumo struct {
	Tabelas   []*ResumoDaTabela
	Conflitos []string
}

// ResumoDaTabela conta os itens gravados e cada tipo de mudança.
type ResumoDaTabela struct {
	Nome string
	// Itens gravados (ou copiados); ChavesNovas, quantos deles mudaram de chave.
	Itens, ChavesNovas int
	// JaCopiados: na cópia de tabela, os itens que já estavam iguais no destino (não contam como mudança).
	JaCopiados int
	// Aviso: a tabela não existe, nada a fazer.
	Aviso string
	Tipos map[string]int
}

// Mudancas é o total de itens gravados (ou que seriam gravados) em todas as tabelas.
func (r *Resumo) Mudancas() int {
	n := 0
	for _, t := range r.Tabelas {
		n += t.Itens
	}
	return n
}

// Tabela devolve o resumo da tabela de nome dado (nil se não houver).
func (r *Resumo) Tabela(nome string) *ResumoDaTabela {
	for _, t := range r.Tabelas {
		if t.Nome == nome {
			return t
		}
	}
	return nil
}

func (r *Resumo) nova(nome string) *ResumoDaTabela {
	t := &ResumoDaTabela{Nome: nome, Tipos: map[string]int{}}
	r.Tabelas = append(r.Tabelas, t)
	return t
}

// Imprimir mostra o resumo, tabela por tabela, com os tipos de mudança em ordem alfabética.
func (r *Resumo) Imprimir(w io.Writer, seco bool) {
	verbo := "gravados"
	if seco {
		verbo = "a gravar"
		_, _ = fmt.Fprintln(w, "SIMULAÇÃO (--seco): nada foi gravado.")
	}
	for _, t := range r.Tabelas {
		if t.Aviso != "" {
			_, _ = fmt.Fprintf(w, "%s: %s\n", t.Nome, t.Aviso)
			continue
		}
		linha := fmt.Sprintf("%s: %d itens %s", t.Nome, t.Itens, verbo)
		if t.ChavesNovas > 0 {
			linha += fmt.Sprintf(" (%d com chave nova)", t.ChavesNovas)
		}
		if t.JaCopiados > 0 {
			linha += fmt.Sprintf(", %d já copiados antes", t.JaCopiados)
		}
		_, _ = fmt.Fprintln(w, linha)
		for _, tipo := range slices.Sorted(maps.Keys(t.Tipos)) {
			_, _ = fmt.Fprintf(w, "  %-62s %d\n", tipo, t.Tipos[tipo])
		}
	}
	for _, c := range r.Conflitos {
		_, _ = fmt.Fprintln(w, "CONFLITO:", c)
	}
	_, _ = fmt.Fprintf(w, "total: %d itens %s, %d conflito(s)\n", r.Mudancas(), verbo, len(r.Conflitos))
}

// Renomear migra todas as tabelas. seco = só conta. Erro do banco para tudo; conflito não (fica no resumo).
func Renomear(ctx context.Context, c *dynamo.Cliente, seco bool) (*Resumo, error) {
	m := &migracao{c: c, seco: seco, r: &Resumo{}}
	passos := []func(context.Context) error{
		func(ctx context.Context) error { return m.copiar(ctx, tabelaLeads, tabelaComercial, nil) },
		func(ctx context.Context) error { return m.copiar(ctx, tabelaCognitivo, tabelaLia, regraDaLia) },
		func(ctx context.Context) error { return m.reescrever(ctx, "financeiro", regraDoFinanceiro) },
		func(ctx context.Context) error { return m.reescrever(ctx, "contratos", regraDosContratos) },
		func(ctx context.Context) error { return m.reescrever(ctx, "licencas", regraDasLicencas) },
		func(ctx context.Context) error { return m.reescrever(ctx, "plataforma", regraDaPlataforma) },
		func(ctx context.Context) error { return m.reescrever(ctx, "auditoria", regraDaAuditoria) },
		func(ctx context.Context) error { return m.reescrever(ctx, "operacao", regraDaOperacao) },
		func(ctx context.Context) error { return m.reescrever(ctx, "comum", regraDaFila) },
	}
	for _, p := range passos {
		if err := p(ctx); err != nil {
			return m.r, err
		}
	}
	return m.r, nil
}

type migracao struct {
	c    *dynamo.Cliente
	seco bool
	r    *Resumo
}

// existe diz se a tabela existe.
func (m *migracao) existe(ctx context.Context, tabela string) (bool, error) {
	_, err := m.c.API.DescribeTable(ctx, &dynamodb.DescribeTableInput{TableName: aws.String(tabela)})
	var naoExiste *types.ResourceNotFoundException
	if errors.As(err, &naoExiste) {
		return false, nil
	}
	return err == nil, err
}

// varrer passa por todos os itens da tabela (Scan paginado, leitura consistente).
func (m *migracao) varrer(ctx context.Context, tabela string, f func(Item) error) error {
	p := dynamodb.NewScanPaginator(m.c.API, &dynamodb.ScanInput{TableName: aws.String(tabela), ConsistentRead: aws.Bool(true)})
	for p.HasMorePages() {
		pagina, err := p.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("ler %s: %w", tabela, err)
		}
		for _, it := range pagina.Items {
			if err := f(it); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *migracao) ler(ctx context.Context, tabela string, chave Item) (Item, error) {
	out, err := m.c.API.GetItem(ctx, &dynamodb.GetItemInput{TableName: aws.String(tabela), Key: chave, ConsistentRead: aws.Bool(true)})
	if err != nil {
		var naoExiste *types.ResourceNotFoundException
		if errors.As(err, &naoExiste) {
			return nil, nil
		}
		return nil, fmt.Errorf("ler %s %s: %w", tabela, descreverChave(chave), err)
	}
	return out.Item, nil
}

// reescrever aplica a regra a cada item da tabela e grava o que mudou: mesma chave = o item inteiro de novo (some o
// atributo de nome antigo); chave nova = o novo e a exclusão do antigo na mesma transação.
func (m *migracao) reescrever(ctx context.Context, nome string, regra Regra) error {
	tabela := m.c.Tabela(nome)
	t := m.r.nova(nome)
	if ok, err := m.existe(ctx, tabela); err != nil {
		return err
	} else if !ok {
		t.Aviso = "a tabela não existe, nada a fazer"
		return nil
	}
	return m.varrer(ctx, tabela, func(antigo Item) error {
		novo := copiar(antigo)
		tipos, err := regra(novo)
		var c errConflito
		if errors.As(err, &c) {
			m.r.Conflitos = append(m.r.Conflitos, fmt.Sprintf("%s %s: %s", nome, descreverChave(antigo), c.motivo))
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s %s: %w", nome, descreverChave(antigo), err)
		}
		if len(tipos) == 0 {
			return nil
		}
		chaveAntiga, chaveNova := chaveDo(antigo), chaveDo(novo)
		moveu := !reflect.DeepEqual(chaveAntiga, chaveNova)
		if moveu {
			ja, err := m.ler(ctx, tabela, chaveNova)
			if err != nil {
				return err
			}
			if ja != nil {
				m.r.Conflitos = append(m.r.Conflitos, fmt.Sprintf("%s %s: o item novo %s já existe; o antigo ficou",
					nome, descreverChave(antigo), descreverChave(chaveNova)))
				return nil
			}
		}
		if !m.seco {
			if err := m.gravar(ctx, tabela, chaveAntiga, novo, moveu); err != nil {
				var cancelada *types.TransactionCanceledException
				if errors.As(err, &cancelada) {
					m.r.Conflitos = append(m.r.Conflitos, fmt.Sprintf("%s %s: mudou durante a migração (%v); ficou como estava",
						nome, descreverChave(antigo), err))
					return nil
				}
				return fmt.Errorf("gravar %s %s: %w", nome, descreverChave(chaveNova), err)
			}
		}
		t.Itens++
		if moveu {
			t.ChavesNovas++
		}
		for _, tipo := range tipos {
			t.Tipos[tipo]++
		}
		return nil
	})
}

// gravar põe o item novo. Chave nova: o novo (que não pode existir) e a exclusão do antigo, numa transação.
// Mesma chave: o item inteiro, só se ainda existir.
func (m *migracao) gravar(ctx context.Context, tabela string, chaveAntiga, novo Item, moveu bool) error {
	itens := []types.TransactWriteItem{{Put: &types.Put{
		TableName: aws.String(tabela), Item: novo, ConditionExpression: aws.String("attribute_exists(PK)"),
	}}}
	if moveu {
		itens = []types.TransactWriteItem{
			{Put: &types.Put{TableName: aws.String(tabela), Item: novo, ConditionExpression: aws.String("attribute_not_exists(PK)")}},
			{Delete: &types.Delete{TableName: aws.String(tabela), Key: chaveAntiga, ConditionExpression: aws.String("attribute_exists(PK)")}},
		}
	}
	_, err := m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	return err
}

// copiar copia cada item de "de" para "para" (criada como a API cria), passando pela regra (nil = igual). A tabela
// de origem não muda. Item que já está igual no destino é pulado; diferente é conflito.
func (m *migracao) copiar(ctx context.Context, de, para dynamo.DefinicaoDeTabela, regra Regra) error {
	origem, destino := m.c.Tabela(de.Nome), m.c.Tabela(para.Nome)
	t := m.r.nova(de.Nome + " → " + para.Nome)
	if ok, err := m.existe(ctx, origem); err != nil {
		return err
	} else if !ok {
		t.Aviso = "a tabela " + de.Nome + " não existe, nada a copiar"
		return nil
	}
	if !m.seco {
		if err := m.c.GarantirTabelas(ctx, para); err != nil {
			return err
		}
	}
	return m.varrer(ctx, origem, func(antigo Item) error {
		novo := copiar(antigo)
		var tipos []string
		if regra != nil {
			var err error
			if tipos, err = regra(novo); err != nil {
				return fmt.Errorf("%s %s: %w", de.Nome, descreverChave(antigo), err)
			}
		}
		ja, err := m.ler(ctx, destino, chaveDo(novo))
		if err != nil {
			return err
		}
		if ja != nil {
			if reflect.DeepEqual(ja, novo) {
				t.JaCopiados++
			} else {
				m.r.Conflitos = append(m.r.Conflitos, fmt.Sprintf("%s %s: já existe diferente em %s; não sobrescrevi",
					de.Nome, descreverChave(chaveDo(novo)), para.Nome))
			}
			return nil
		}
		if !m.seco {
			_, err := m.c.Gravar(ctx, &dynamodb.PutItemInput{
				TableName: aws.String(destino), Item: novo, ConditionExpression: aws.String("attribute_not_exists(PK)"),
			})
			if dynamo.CondicaoFalhou(err) {
				m.r.Conflitos = append(m.r.Conflitos, fmt.Sprintf("%s %s: apareceu em %s durante a cópia",
					de.Nome, descreverChave(chaveDo(novo)), para.Nome))
				return nil
			}
			if err != nil {
				return fmt.Errorf("copiar %s %s: %w", de.Nome, descreverChave(chaveDo(novo)), err)
			}
		}
		t.Itens++
		for _, tipo := range append(tipos, "copiado") {
			t.Tipos[tipo]++
		}
		return nil
	})
}

func copiar(it Item) Item { return maps.Clone(it) }

func chaveDo(it Item) Item { return Item{dynamo.PK: it[dynamo.PK], dynamo.SK: it[dynamo.SK]} }

func descreverChave(it Item) string { return texto(it, dynamo.PK) + " / " + texto(it, dynamo.SK) }

// texto devolve o atributo de texto (vazio se não for texto ou não existir).
func texto(it Item, nome string) string {
	if v, ok := it[nome].(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

func s(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }
