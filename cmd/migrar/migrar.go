package main

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/cognitivo"
	"github.com/odanielbarbosa/modul-api/internal/comum"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/contratos"
	"github.com/odanielbarbosa/modul-api/internal/financeiro"
	"github.com/odanielbarbosa/modul-api/internal/leads"
	"github.com/odanielbarbosa/modul-api/internal/licencas"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

// Relatorio é o resultado da cópia: as contagens por tipo (Postgres × DynamoDB), os totais conferidos, os avisos
// (copiado com ajuste, não impede) e as divergências (fazem o comando sair com 1).
type Relatorio struct {
	Seco         bool
	Modulos      []string
	Empresa      string
	Empresas     int
	Gravados     int
	Duracao      time.Duration
	Linhas       []LinhaDoRelatorio
	Totais       string
	Avisos       []string
	Divergencias []string
}

// LinhaDoRelatorio é uma contagem: quantos itens o Postgres implica e quantos há no DynamoDB (ou no plano, no seco).
type LinhaDoRelatorio struct {
	Tabela, Classe, Origem string
	Postgres, Dynamo       int64
}

// OK diz se não houve divergência.
func (r *Relatorio) OK() bool { return len(r.Divergencias) == 0 }

// Destino é onde a cópia grava (dispensado no modo seco).
type Destino struct {
	Dynamo   *dynamo.Cliente
	Arquivos arquivos.Arquivos
}

// Tabelas que a cópia garante antes de gravar (as mesmas que a API cria).
var Tabelas = []dynamo.DefinicaoDeTabela{comum.Tabela, plataforma.Tabela, licencas.Tabela, financeiro.Tabela,
	contratos.Tabela, cognitivo.Tabela, leads.Tabela}

// NovoDestino liga o DynamoDB e o S3 com as opções (as variáveis da API).
func NovoDestino(ctx context.Context, o Opcoes) (Destino, error) {
	c, err := dynamo.Novo(ctx, dynamo.Opcoes{Endereco: o.EnderecoDoDynamo, Regiao: o.Regiao, PrefixoDasTabelas: o.PrefixoDasTabelas})
	if err != nil {
		return Destino{}, err
	}
	s, err := arquivos.NovoS3(ctx, arquivos.Opcoes{Endereco: o.EnderecoDoS3, Regiao: o.RegiaoDoS3, Bucket: o.BucketDoS3,
		ChaveDeAcesso: o.ChaveDoS3, Segredo: o.SegredoDoS3})
	if err != nil {
		return Destino{}, err
	}
	return Destino{Dynamo: c, Arquivos: s}, nil
}

// Migrar faz a cópia (ou, no seco, só lê, monta e confere).
func Migrar(ctx context.Context, o Opcoes, d Destino) (*Relatorio, error) {
	if err := o.conferir(); err != nil {
		return nil, err
	}
	inicio := relogio.Sistema{}.Agora()
	p := novoPlano(o, inicio)
	org, err := abrirOrigem(ctx, o.URLDoPostgres, o.Empresa)
	if err != nil {
		return nil, err
	}
	defer org.fechar(ctx)
	if err := p.lerEmpresas(ctx, org); err != nil {
		return nil, err
	}
	if o.Empresa != "" && len(p.empresas) == 0 {
		return nil, fmt.Errorf("empresa %s não existe no Postgres", o.Empresa)
	}
	p.rel.Empresas = len(p.empresas)
	leituras := map[string]func(context.Context, *origem) error{
		moduloPlataforma: p.lerPlataforma, moduloLicencas: p.lerLicencas, moduloFinanceiro: p.lerFinanceiro,
		moduloContratos: p.lerContratos, moduloCognitivo: p.lerCognitivo, moduloLeads: p.lerLeads,
	}
	for _, m := range todosOsModulos {
		if o.copia(m) {
			if err := leituras[m](ctx, org); err != nil {
				return p.rel, fmt.Errorf("leitura de %s: %w", m, err)
			}
		}
	}
	org.fechar(ctx) // a leitura acabou: solta a transação do Postgres
	p.conferirChavesRepetidas()

	var conferidos []itemPlanejado
	var s3 arquivos.Arquivos
	if o.Seco {
		conferidos = p.itens
	} else {
		if d.Dynamo == nil || d.Arquivos == nil {
			return p.rel, fmt.Errorf("destino sem DynamoDB ou sem S3")
		}
		c := d.Dynamo
		if err := c.GarantirTabelas(ctx, Tabelas...); err != nil {
			return p.rel, err
		}
		if err := conferirMarca(ctx, c); err != nil {
			return p.rel, err
		}
		if err := gravar(ctx, c, p.itens); err != nil {
			return p.rel, err
		}
		p.rel.Gravados = len(p.itens)
		s3 = d.Arquivos
		if conferidos, err = lerDeVolta(ctx, c, p); err != nil {
			return p.rel, fmt.Errorf("leitura de volta do DynamoDB: %w", err)
		}
	}
	arquivosOK := copiarArquivos(ctx, p, s3)
	p.conferirContagens(conferidos, arquivosOK)
	if o.copia(moduloFinanceiro) {
		if err := p.conferirTotais(conferidos); err != nil {
			return p.rel, err
		}
	}
	p.rel.Duracao = relogio.Sistema{}.Agora().Sub(inicio).Round(time.Second)
	return p.rel, nil
}

// conferirContagens compara, por tabela, tipo e empresa, o que o Postgres implica com o que está no DynamoDB.
// Classe sem expectativa (item a mais na partição) também é divergência.
func (p *plano) conferirContagens(itens []itemPlanejado, arquivosOK map[[2]string]int64) {
	achados := map[chaveDeContagem]map[string]int64{}
	for _, i := range itens {
		k := chaveDeContagem{i.tabela, i.classe()}
		if achados[k] == nil {
			achados[k] = map[string]int64{}
		}
		achados[k][i.empresa]++
	}
	for _, a := range p.arquivos {
		p.esperar("s3", a.pasta, "arquivos do disco do Java ("+a.modulo+")", a.empresa, 1)
		k := chaveDeContagem{"s3", a.pasta}
		if achados[k] == nil {
			achados[k] = map[string]int64{}
		}
		achados[k][a.empresa] = arquivosOK[[2]string{a.modulo, a.empresa}]
	}
	chaves := map[chaveDeContagem]bool{}
	for k := range p.esperados {
		chaves[k] = true
	}
	for k := range achados {
		chaves[k] = true
	}
	lista := make([]chaveDeContagem, 0, len(chaves))
	for k := range chaves {
		lista = append(lista, k)
	}
	ordem := map[string]int{}
	for i, m := range append(append([]string{}, todosOsModulos...), "s3") {
		ordem[m] = i
	}
	sort.Slice(lista, func(i, j int) bool {
		if lista[i].tabela != lista[j].tabela {
			return ordem[lista[i].tabela] < ordem[lista[j].tabela]
		}
		return lista[i].classe < lista[j].classe
	})
	for _, k := range lista {
		linha := LinhaDoRelatorio{Tabela: k.tabela, Classe: k.classe, Origem: p.descricoes[k]}
		if _, esperado := p.esperados[k]; !esperado {
			linha.Origem = "(nada no Postgres)"
		}
		for _, e := range unirChaves(p.esperados[k], achados[k]) {
			esperado, achado := p.esperados[k][e], achados[k][e]
			linha.Postgres += esperado
			linha.Dynamo += achado
			if esperado != achado {
				quem := "sem empresa"
				if e != "" {
					quem = "empresa " + e
				}
				p.divergencia("%s %s: %s: Postgres %d, DynamoDB %d", k.tabela, k.classe, quem, esperado, achado)
			}
		}
		p.rel.Linhas = append(p.rel.Linhas, linha)
	}
}

// Imprimir escreve o relatório.
func (r *Relatorio) Imprimir(w io.Writer) {
	modo := "cópia"
	coluna := "DYNAMODB"
	if r.Seco {
		modo, coluna = "modo seco (nada gravado)", "A GRAVAR"
	}
	escopo := "todas as empresas"
	if r.Empresa != "" {
		escopo = "empresa " + r.Empresa
	}
	_, _ = fmt.Fprintf(w, "Cópia Postgres → DynamoDB: %s; módulos %s; %s (%d); %d itens gravados em %s\n\n", modo,
		strings.Join(r.Modulos, ", "), escopo, r.Empresas, r.Gravados, r.Duracao)
	t := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(t, "TABELA\tTIPO\tPOSTGRES\t%s\t\t ORIGEM\n", coluna)
	for _, l := range r.Linhas {
		situacao := "ok"
		if l.Postgres != l.Dynamo {
			situacao = "DIVERGE"
		}
		_, _ = fmt.Fprintf(t, "%s\t%s\t%d\t%d\t%s\t %s\n", l.Tabela, l.Classe, l.Postgres, l.Dynamo, situacao, l.Origem)
	}
	_ = t.Flush()
	if r.Totais != "" {
		_, _ = fmt.Fprintf(w, "\nTotais do financeiro: %s.\n", r.Totais)
	}
	if len(r.Avisos) > 0 {
		_, _ = fmt.Fprintf(w, "\nAvisos (%d, não impedem):\n", len(r.Avisos))
		for _, a := range r.Avisos {
			_, _ = fmt.Fprintf(w, "  - %s\n", a)
		}
	}
	if len(r.Divergencias) > 0 {
		_, _ = fmt.Fprintf(w, "\nDivergências (%d):\n", len(r.Divergencias))
		for _, d := range r.Divergencias {
			_, _ = fmt.Fprintf(w, "  - %s\n", d)
		}
		_, _ = fmt.Fprintln(w, "\nResultado: DIVERGENTE")
		return
	}
	_, _ = fmt.Fprintln(w, "\nResultado: OK")
}
