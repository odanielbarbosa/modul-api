package financeiro

import (
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Cópia do Postgres (cmd/migrar, fase 6): os itens da Gestão Financeira de uma empresa, montados pelas mesmas
// funções de chave, de índice e de resumo que as rotas usam. Os resumos saem recalculados dos lançamentos (como a
// conferência noturna), com o valor absoluto: gravar de novo dá o mesmo item.

// PastaDosArquivos é a pasta dos comprovantes no serviço de arquivos (<empresa>/<pasta>/<id>, a mesma do Java).
const PastaDosArquivos = pastaDosArquivos

// DadosDaMigracao é tudo o que a empresa tem no módulo. Os lançamentos e as regras já vêm com o id e a cópia do
// nome da categoria (ChaveDoNome acha a categoria pelo texto do Java), da obra e da contraparte.
type DadosDaMigracao struct {
	Categorias   []Categoria
	Contrapartes []Contraparte
	Obras        []Obra
	Orcamentos   []Orcamento
	Lancamentos  []Lancamento
	Recorrentes  []Recorrente
	Anexos       []Anexo
	Avisos       []Aviso
	// UltimoNumero é o último número de lançamento usado (a sequência do Java).
	UltimoNumero int64
}

// ChaveDoNome é como o nome de categoria, obra ou contraparte fica único (espaços únicos, sem diferenciar
// maiúsculas): serve para achar a categoria pelo texto gravado no lançamento do Java.
func ChaveDoNome(nome string) string { return chaveDeNome(espacosUnicos(nome)) }

// ItensDaMigracao monta todos os itens da empresa na tabela financeiro.
func ItensDaMigracao(e tenant.EmpresaID, d DadosDaMigracao) ([]map[string]types.AttributeValue, error) {
	m := &Modulo{}
	var itens []map[string]types.AttributeValue
	add := func(sk string, v any, extras map[string]string) error {
		item, err := m.item(e, sk, v, extras)
		if err == nil {
			itens = append(itens, item)
		}
		return err
	}
	for _, c := range d.Categorias {
		if err := add(skCategoria(c.ID), c, nil); err != nil {
			return nil, err
		}
		if err := add(skNomeDaCategoria(c.Nome), nomeUnico{ID: c.ID}, nil); err != nil {
			return nil, err
		}
	}
	for _, c := range d.Contrapartes {
		if err := add(skContraparte(c.ID), c, nil); err != nil {
			return nil, err
		}
		if err := add(skNomeDaContraparte(c.Nome), nomeUnico{ID: c.ID}, nil); err != nil {
			return nil, err
		}
	}
	for _, o := range d.Obras {
		if err := add(skObra(o.ID), o, nil); err != nil {
			return nil, err
		}
		if err := add(skNomeDaObra(o.Nome), nomeUnico{ID: o.ID}, nil); err != nil {
			return nil, err
		}
	}
	for _, o := range d.Orcamentos {
		if o.Itens == nil {
			o.Itens = []ItemDoOrcamento{}
		}
		if err := add(skOrcamento(o.ObraID), o, nil); err != nil {
			return nil, err
		}
	}

	anexosPorLancamento := map[string]int64{}
	for _, a := range d.Anexos {
		anexosPorLancamento[a.LancamentoID]++
		if err := add(skAnexo(a.LancamentoID, a.ID), a, nil); err != nil {
			return nil, err
		}
	}
	lancs := append([]Lancamento(nil), d.Lancamentos...)
	sort.SliceStable(lancs, func(i, j int) bool { return lancs[i].Numero < lancs[j].Numero })
	parcelamentos := map[string][]Lancamento{}
	doContrato := map[string][]string{}
	var ordemDosContratos []string
	resumos := deltas{}
	for _, l := range lancs {
		l.QuantidadeDeAnexos = anexosPorLancamento[l.ID]
		sk := skLancamento(l.DataVencimento, l.ID)
		if err := add(sk, l, indicesDoLancamento(e, sk, l)); err != nil {
			return nil, err
		}
		if err := add(skPonteiro(l.ID), ponteiro{Onde: sk}, nil); err != nil {
			return nil, err
		}
		if l.ParcelamentoID != "" {
			parcelamentos[l.ParcelamentoID] = append(parcelamentos[l.ParcelamentoID], l)
		}
		if l.ContratoID != "" {
			if doContrato[l.ContratoID] == nil {
				ordemDosContratos = append(ordemDosContratos, l.ContratoID)
			}
			doContrato[l.ContratoID] = append(doContrato[l.ContratoID], l.ID)
		}
		resumos.somar(l, 1)
	}
	ids := make([]string, 0, len(parcelamentos))
	for id := range parcelamentos {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		parcelas := parcelamentos[id]
		sort.SliceStable(parcelas, func(i, j int) bool { return parcelas[i].Parcela < parcelas[j].Parcela })
		p := Parcelamento{ID: id}
		for _, l := range parcelas {
			p.IDs = append(p.IDs, l.ID)
		}
		if err := add(skParcelamento(id), p, nil); err != nil {
			return nil, err
		}
	}
	for _, c := range ordemDosContratos {
		if err := add(skDoContrato(c), contasDoContrato{IDs: doContrato[c]}, nil); err != nil {
			return nil, err
		}
	}
	for _, r := range d.Recorrentes {
		sk := skRecorrente(r.ID)
		extras := map[string]string{}
		por := func(i int, pk string) {
			_, a, b := dynamo.Indice(i)
			extras[a], extras[b] = pk, sk
		}
		if r.ObraID != "" {
			por(1, pkPorObra(e, r.ObraID))
		}
		if r.ContraparteID != "" {
			por(2, pkPorContraparte(e, r.ContraparteID))
		}
		por(4, pkPorCategoria(e, r.CategoriaID))
		if err := add(sk, r, extras); err != nil {
			return nil, err
		}
	}
	for _, a := range d.Avisos {
		extras := map[string]string{}
		if a.ReceberPorEmail {
			_, gpk, gsk := dynamo.Indice(5)
			extras[gpk], extras[gsk] = pkDasRotinas("AVISOS"), e.String()+"#"+a.UsuarioID
		}
		if err := add(skAviso(a.UsuarioID), a, extras); err != nil {
			return nil, err
		}
	}
	ultimo := d.UltimoNumero
	for _, l := range lancs {
		ultimo = max(ultimo, l.Numero)
	}
	if ultimo > 0 {
		if err := add(skSequencia, sequencia{Ultimo: ultimo}, nil); err != nil {
			return nil, err
		}
	}
	return append(itens, itensDosResumos(m, e, resumos)...), nil
}

// itensDosResumos grava os totais como a conferência noturna corrige: o valor absoluto de cada campo, no GSI5 das
// rotinas, com versão 1.
func itensDosResumos(m *Modulo, e tenant.EmpresaID, d deltas) []map[string]types.AttributeValue {
	chaves := make([]string, 0, len(d))
	for sk := range d {
		chaves = append(chaves, sk)
	}
	sort.Strings(chaves)
	_, gpk, gsk := dynamo.Indice(5)
	var itens []map[string]types.AttributeValue
	for _, sk := range chaves {
		x := d[sk]
		item := m.chave(e, sk)
		for _, c := range camposDoResumo(sk) {
			item[c] = n(x.campos[c])
		}
		for f, v := range x.fixos {
			item[f] = s(v)
		}
		item["versao"] = n(1)
		item[gpk], item[gsk] = s(pkDasRotinas("RESUMOS")), s(e.String()+"#"+sk)
		itens = append(itens, item)
	}
	return itens
}

// Resumos são os totais gravados nos itens de resumo da empresa.
type Resumos struct {
	Obras        map[string]Totais
	Contrapartes map[string]Totais
	// ObraCategoria: obra → categoria → despesas.
	ObraCategoria map[string]map[string]TotalDaCategoria
}

// ResumosDosItens lê os totais dos itens de resumo entre os itens da partição da empresa (a conferência da cópia
// compara com as somas do Postgres).
func ResumosDosItens(itens []map[string]types.AttributeValue) (Resumos, error) {
	r := Resumos{Obras: map[string]Totais{}, Contrapartes: map[string]Totais{},
		ObraCategoria: map[string]map[string]TotalDaCategoria{}}
	for _, item := range itens {
		sk, _ := item[dynamo.SK].(*types.AttributeValueMemberS)
		if sk == nil {
			continue
		}
		resto, ok := strings.CutPrefix(sk.Value, "RESUMO#")
		if !ok {
			continue
		}
		if id, ok := strings.CutPrefix(resto, "CONTRAPARTE#"); ok {
			var t Totais
			if err := attributevalue.UnmarshalMap(item, &t); err != nil {
				return r, err
			}
			r.Contrapartes[id] = t
			continue
		}
		obra, ok := strings.CutPrefix(resto, "OBRA#")
		if !ok {
			continue
		}
		if obra, categoria, porCategoria := strings.Cut(obra, "#CAT#"); porCategoria {
			var t TotalDaCategoria
			if err := attributevalue.UnmarshalMap(item, &t); err != nil {
				return r, err
			}
			if r.ObraCategoria[obra] == nil {
				r.ObraCategoria[obra] = map[string]TotalDaCategoria{}
			}
			r.ObraCategoria[obra][categoria] = t
			continue
		}
		var t Totais
		if err := attributevalue.UnmarshalMap(item, &t); err != nil {
			return r, err
		}
		r.Obras[obra] = t
	}
	return r, nil
}

// LancamentosDosItens lê os lançamentos entre os itens da partição da empresa.
func LancamentosDosItens(itens []map[string]types.AttributeValue) ([]Lancamento, error) {
	var lista []Lancamento
	for _, item := range itens {
		sk, _ := item[dynamo.SK].(*types.AttributeValueMemberS)
		if sk == nil || !strings.HasPrefix(sk.Value, "LANC#") {
			continue
		}
		var l Lancamento
		if err := attributevalue.UnmarshalMap(item, &l); err != nil {
			return nil, err
		}
		lista = append(lista, l)
	}
	return lista, nil
}
