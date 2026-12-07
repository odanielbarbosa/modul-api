package main

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// itemPlanejado é um item a gravar (ou lido de volta do DynamoDB), com a tabela e a empresa a que pertence. global =
// a chave não é da partição da empresa (e-mail único, CNPJ, planos...), mas o item ainda conta para a empresa dona.
type itemPlanejado struct {
	tabela  string
	empresa string
	global  bool
	item    map[string]types.AttributeValue
}

// classe é o tipo do item no relatório: na partição da empresa, o começo da SK (LANC, CATEGORIA, META...); fora
// dela, o começo da PK com " (global)" (USUARIO, EMAIL, CNPJ...). Nos planos, o começo da SK (PLANO, CODIGO).
func (i itemPlanejado) classe() string {
	pk, sk := atributo(i.item, dynamo.PK), atributo(i.item, dynamo.SK)
	if !i.global {
		return primeiraParte(sk)
	}
	if pk == dynamo.Global("PLANOS") {
		return primeiraParte(sk) + " (global)"
	}
	return primeiraParte(pk) + " (global)"
}

func primeiraParte(s string) string {
	p, _, _ := strings.Cut(s, "#")
	return p
}

func atributo(item map[string]types.AttributeValue, nome string) string {
	if v, ok := item[nome].(*types.AttributeValueMemberS); ok {
		return v.Value
	}
	return ""
}

// arquivoPlanejado é um comprovante ou anexo a copiar do disco do Java para o S3.
type arquivoPlanejado struct {
	modulo  string
	empresa string
	pasta   string
	id      string
	sha256  string
	tipo    string
	tamanho int64
}

// chaveDeContagem identifica uma linha do relatório: tabela e classe (o módulo é o nome da tabela).
type chaveDeContagem struct {
	tabela string
	classe string
}

// plano é tudo o que a cópia vai gravar e o que o Postgres diz que deve existir.
type plano struct {
	o        Opcoes
	agora    time.Time
	empresas []string
	itens    []itemPlanejado
	arquivos []arquivoPlanejado
	// esperados: por linha do relatório e por empresa ("" = sem empresa), quantos itens o Postgres implica.
	esperados map[chaveDeContagem]map[string]int64
	// descricoes explicam de onde vem cada linha do relatório.
	descricoes map[chaveDeContagem]string
	somas      map[string]*somasDaEmpresa
	rel        *Relatorio
}

func novoPlano(o Opcoes, agora time.Time) *plano {
	return &plano{
		o: o, agora: agora, esperados: map[chaveDeContagem]map[string]int64{}, descricoes: map[chaveDeContagem]string{},
		somas: map[string]*somasDaEmpresa{}, rel: &Relatorio{Seco: o.Seco, Modulos: o.Modulos, Empresa: o.Empresa},
	}
}

func (p *plano) empresaValida(e string) bool {
	i := sort.SearchStrings(p.empresas, e)
	return i < len(p.empresas) && p.empresas[i] == e
}

// tenantDe é a empresa sobre a qual a cópia age, lida do próprio banco de origem (como uma rotina).
func tenantDe(e string) tenant.EmpresaID { return tenant.DaRotina(uuid.MustParse(e)) }

// adicionar põe itens no plano; a partição é conferida pela PK (a da empresa ou global).
func (p *plano) adicionar(tabela, empresa string, itens ...map[string]types.AttributeValue) {
	pkDaEmpresa := ""
	if empresa != "" {
		pkDaEmpresa = dynamo.DaEmpresa(tenantDe(empresa))
	}
	for _, item := range itens {
		if item == nil {
			continue
		}
		global := pkDaEmpresa == "" || atributo(item, dynamo.PK) != pkDaEmpresa
		p.itens = append(p.itens, itemPlanejado{tabela: tabela, empresa: empresa, global: global, item: item})
	}
}

// esperar registra quantos itens de uma classe a empresa deve ter (somando, se chamado de novo).
func (p *plano) esperar(tabela, classe, descricao, empresa string, n int64) {
	k := chaveDeContagem{tabela, classe}
	if p.esperados[k] == nil {
		p.esperados[k] = map[string]int64{}
	}
	p.esperados[k][empresa] += n
	if descricao != "" {
		p.descricoes[k] = descricao
	}
}

// esperarPorEmpresa registra uma contagem do Postgres por empresa (só as empresas copiadas; zero também conta, para
// a linha aparecer no relatório).
func (p *plano) esperarPorEmpresa(tabela, classe, descricao string, contas map[string]int64) {
	p.esperar(tabela, classe, descricao, "", 0)
	for e, n := range contas {
		if p.empresaValida(e) {
			p.esperar(tabela, classe, descricao, e, n)
		}
	}
}

func (p *plano) aviso(formato string, args ...any) {
	p.rel.Avisos = append(p.rel.Avisos, fmt.Sprintf(formato, args...))
}

func (p *plano) divergencia(formato string, args ...any) {
	p.rel.Divergencias = append(p.rel.Divergencias, fmt.Sprintf(formato, args...))
}

// conferirChavesRepetidas: dois itens com a mesma chave na mesma tabela seriam um só no DynamoDB (o segundo
// sobrescreve o primeiro), ou seja, dado perdido.
func (p *plano) conferirChavesRepetidas() {
	vistas := map[string]bool{}
	for _, i := range p.itens {
		k := i.tabela + "|" + atributo(i.item, dynamo.PK) + "|" + atributo(i.item, dynamo.SK)
		if vistas[k] {
			p.divergencia("chave repetida na tabela %s: %s / %s", i.tabela, atributo(i.item, dynamo.PK), atributo(i.item, dynamo.SK))
		}
		vistas[k] = true
	}
}

// idDerivado é um id estável (UUID v5) para o que a cópia precisa criar (ex.: categoria que só existe como texto
// no lançamento): rodar de novo dá o mesmo id.
func idDerivado(partes ...string) string {
	return uuid.NewSHA1(espacoDosIDs, []byte(strings.Join(partes, "|"))).String()
}

var espacoDosIDs = uuid.MustParse("6f1c3f0e-6f3a-4f0e-9a51-6d6f64756c61")
