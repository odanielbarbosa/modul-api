package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comercial"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/lia"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

// As tabelas de nome antigo (as definições de antes de 09/12/2026) e as novas, as do código.
var (
	tabelaLeads     = dynamo.DefinicaoDeTabela{Nome: "leads"}
	tabelaCognitivo = dynamo.DefinicaoDeTabela{Nome: "cognitivo", Indices: 1}
	tabelaComercial = comercial.Tabela
	tabelaLia       = lia.Tabela
)

// ---- códigos de módulo, recurso e acesso ----

// modulosRenomeados: código antigo → novo. Vale também como prefixo dos acessos (GESTAO_FINANCEIRA_VISUALIZAR) e do
// teto da Lia (COGNITIVO_TETO).
var modulosRenomeados = [][2]string{{"GESTAO_FINANCEIRA", "FINANCEIRO"}, {"LEADS", "COMERCIAL"}, {"COGNITIVO", "LIA"}}

// codigoNovo troca o código de módulo, recurso ou acesso antigo pelo novo (ok = era antigo).
func codigoNovo(codigo string) (string, bool) {
	for _, par := range modulosRenomeados {
		if codigo == par[0] {
			return par[1], true
		}
		if resto, ok := strings.CutPrefix(codigo, par[0]+"_"); ok {
			return par[1] + "_" + resto, true
		}
	}
	return codigo, false
}

// moduloNovo troca só o código exato de módulo (não mexe em acesso nem em outro texto).
func moduloNovo(codigo string) (string, bool) {
	for _, par := range modulosRenomeados {
		if codigo == par[0] {
			return par[1], true
		}
	}
	return codigo, false
}

// ---- comum a várias tabelas ----

// renomearAtributo troca o nome do atributo (o valor fica). Os dois nomes ao mesmo tempo = conflito.
func renomearAtributo(it Item, de, para string) (bool, error) {
	v, ok := it[de]
	if !ok {
		return false, nil
	}
	if _, existe := it[para]; existe {
		return false, conflito("tem %s e %s ao mesmo tempo", de, para)
	}
	delete(it, de)
	it[para] = v
	return true, nil
}

// atributosRenomeados: os atributos do Financeiro (conta, regra recorrente, orçamento, anexo) e do Contratos.
var atributosRenomeados = [][2]string{
	{"obraId", "centroDeCustoId"},
	{"obraNome", "centroDeCustoNome"},
	{"contraparteId", "fornecedorOuClienteId"},
	{"contraparteNome", "fornecedorOuClienteNome"},
	{"lancamentoId", "contaId"},
}

func renomearAtributos(it Item, pares [][2]string, tipos *[]string) error {
	for _, par := range pares {
		mudou, err := renomearAtributo(it, par[0], par[1])
		if err != nil {
			return err
		}
		if mudou {
			*tipos = append(*tipos, "atributo "+par[0]+" → "+par[1])
		}
	}
	return nil
}

// ---- Financeiro ----

// prefixosDoFinanceiro: começo da SK antiga → novo. Nenhum novo começa por um antigo (rodar de novo não muda nada).
var prefixosDoFinanceiro = [][2]string{
	{"LANC#", "CONTA#"},
	{"LANCID#", "CONTAID#"},
	{"CONTRATOLANC#", "CONTRATOCONTA#"},
	{"OBRA#", "CENTRO#"},
	{"OBRANOME#", "CENTRONOME#"},
	{"CONTRAPARTE#", "FORNECEDORCLIENTE#"},
	{"CONTRAPARTENOME#", "FORNECEDORCLIENTENOME#"},
	{"RESUMO#OBRA#", "RESUMO#CENTRO#"},
	{"RESUMO#CONTRAPARTE#", "RESUMO#FORNECEDORCLIENTE#"},
	{"RESUMO#CONTA#", "RESUMO#CONTABANCARIA#"},
}

// skNova é a SK do Financeiro no formato novo; o segundo valor descreve a troca (vazio = já estava nova).
func skNova(sk string) (string, string) {
	if sk == "SEQ#LANC" {
		return "SEQ#CONTA", "SEQ#LANC → SEQ#CONTA"
	}
	for _, par := range prefixosDoFinanceiro {
		if resto, ok := strings.CutPrefix(sk, par[0]); ok {
			return par[1] + resto, par[0] + " → " + par[1]
		}
	}
	return sk, ""
}

// regraDoFinanceiro: SK e índices com os termos novos, o ponteiro da conta (onde) e os atributos renomeados.
//
//	SK, GSI1SK, GSI2SK, GSI4SK   a SK da conta ou da regra (LANC#... → CONTA#...)
//	GSI1PK                       EMPRESA#<e>#OBRA#<id> → EMPRESA#<e>#CENTRO#<id>
//	GSI2PK                       EMPRESA#<e>#CONTRAPARTE#<id> → EMPRESA#<e>#FORNECEDORCLIENTE#<id>
//	GSI5SK                       <empresa>#<SK do resumo>
//	onde                         a SK para onde o ponteiro LANCID# aponta
func regraDoFinanceiro(it Item) ([]string, error) {
	var tipos []string
	if sk, troca := skNova(texto(it, dynamo.SK)); troca != "" {
		it[dynamo.SK] = s(sk)
		tipos = append(tipos, "SK "+troca)
	}
	indices := false
	for _, n := range []int{1, 2, 4} {
		_, _, gsk := dynamo.Indice(n)
		if v, troca := skNova(texto(it, gsk)); troca != "" {
			it[gsk], indices = s(v), true
		}
	}
	for n, par := range map[int][2]string{1: {"OBRA", "CENTRO"}, 2: {"CONTRAPARTE", "FORNECEDORCLIENTE"}} {
		_, gpk, _ := dynamo.Indice(n)
		// EMPRESA#<e>#<TIPO>#<id>: o tipo é a terceira parte
		if partes := strings.Split(texto(it, gpk), "#"); len(partes) == 4 && partes[2] == par[0] {
			partes[2] = par[1]
			it[gpk], indices = s(strings.Join(partes, "#")), true
		}
	}
	_, _, gsk5 := dynamo.Indice(5)
	if empresa, sk, ok := strings.Cut(texto(it, gsk5), "#"); ok {
		if v, troca := skNova(sk); troca != "" {
			it[gsk5], indices = s(empresa+"#"+v), true
		}
	}
	if indices {
		tipos = append(tipos, "chaves dos índices (GSI)")
	}
	if onde, troca := skNova(texto(it, "onde")); troca != "" {
		it["onde"] = s(onde)
		tipos = append(tipos, "ponteiro da conta (onde)")
	}
	err := renomearAtributos(it, atributosRenomeados, &tipos)
	return tipos, err
}

// regraDosContratos: o contrato liga ao centro de custo pelo centroDeCustoId (era obraId).
func regraDosContratos(it Item) ([]string, error) {
	var tipos []string
	err := renomearAtributos(it, atributosRenomeados[:1], &tipos)
	return tipos, err
}

// ---- Licenças ----

// regraDasLicencas: o mapa de licenças da CONTRATACAO (chave e modulo de cada uma), a lista de módulos dos planos e
// os módulos desligados pelo operador (MODULOS_DESLIGADOS / <código>, com o código no atributo codigo).
func regraDasLicencas(it Item) ([]string, error) {
	var tipos []string
	if mapa, ok := it["licencas"].(*types.AttributeValueMemberM); ok {
		novo := make(map[string]types.AttributeValue, len(mapa.Value))
		mudou := false
		for codigo, licenca := range mapa.Value {
			if c, ok := moduloNovo(codigo); ok {
				codigo, mudou = c, true
			}
			if l, ok := licenca.(*types.AttributeValueMemberM); ok {
				if c, ok := moduloNovo(texto(l.Value, "modulo")); ok {
					campos := copiar(l.Value)
					campos["modulo"], mudou = s(c), true
					licenca = &types.AttributeValueMemberM{Value: campos}
				}
			}
			if _, repetida := novo[codigo]; repetida {
				return nil, conflito("licença de %s com o código antigo e o novo", codigo)
			}
			novo[codigo] = licenca
		}
		if mudou {
			it["licencas"] = &types.AttributeValueMemberM{Value: novo}
			tipos = append(tipos, "licenças da empresa (código do módulo)")
		}
	}
	if lista, ok := it["modulos"].(*types.AttributeValueMemberL); ok {
		var novos []types.AttributeValue
		var vistos []string
		mudou := false
		for _, v := range lista.Value {
			if t, ok := v.(*types.AttributeValueMemberS); ok {
				c, trocou := moduloNovo(t.Value)
				mudou = mudou || trocou
				if slices.Contains(vistos, c) {
					mudou = true
					continue
				}
				vistos = append(vistos, c)
				v = s(c)
			}
			novos = append(novos, v)
		}
		if mudou {
			it["modulos"] = &types.AttributeValueMemberL{Value: novos}
			tipos = append(tipos, "módulos do plano")
		}
	}
	if texto(it, dynamo.PK) == dynamo.Global("MODULOS_DESLIGADOS") {
		if c, ok := moduloNovo(texto(it, dynamo.SK)); ok {
			it[dynamo.SK] = s(c)
			tipos = append(tipos, "módulo desligado (SK)")
		}
		if c, ok := moduloNovo(texto(it, "codigo")); ok {
			it["codigo"] = s(c)
		}
	}
	return tipos, nil
}

// ---- Plataforma ----

// regraDaPlataforma: os acessos dos usuários (GESTAO_FINANCEIRA_EDITAR → FINANCEIRO_EDITAR...), normalizados como a
// API grava. A versão do cadastro sobe: o token com os acessos antigos deixa de valer e o front renova (como numa
// troca de acessos pelo administrador).
func regraDaPlataforma(it Item) ([]string, error) {
	lista, ok := it["acessos"].(*types.AttributeValueMemberL)
	if !ok {
		return nil, nil
	}
	acessos := make([]string, 0, len(lista.Value))
	mudou := false
	for _, v := range lista.Value {
		t, ok := v.(*types.AttributeValueMemberS)
		if !ok {
			return nil, fmt.Errorf("acesso que não é texto: %T", v)
		}
		c, trocou := codigoNovo(t.Value)
		mudou = mudou || trocou
		acessos = append(acessos, c)
	}
	if !mudou {
		return nil, nil
	}
	novos := make([]types.AttributeValue, 0, len(acessos))
	for _, a := range plataforma.NormalizarAcessos(acessos) {
		novos = append(novos, s(a))
	}
	it["acessos"] = &types.AttributeValueMemberL{Value: novos}
	versao, ok := it["versao"].(*types.AttributeValueMemberN)
	if !ok {
		return nil, conflito("usuário sem versão")
	}
	v, err := strconv.ParseInt(versao.Value, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("versão do usuário: %w", err)
	}
	it["versao"] = &types.AttributeValueMemberN{Value: strconv.FormatInt(v+1, 10)}
	return []string{"acessos do usuário (e a versão do cadastro)"}, nil
}

// ---- Auditoria ----

var (
	modulosDaTrilha = map[string]string{"gestaofinanceira": "financeiro", "leads": "comercial"}
	// entidades do Financeiro na trilha
	entidadesRenomeadas = map[string]string{
		"lancamento": "conta", "lancamento_recorrente": "conta_recorrente", "obra": "centro_de_custo",
		"contraparte": "fornecedor_ou_cliente",
	}
)

func campoNovo(campo string) (string, bool) {
	for _, par := range atributosRenomeados {
		if campo == par[0] {
			return par[1], true
		}
	}
	return campo, false
}

// regraDaAuditoria: o registro REG#<id> com o módulo, a entidade e os campos de hoje (a Atividade mostra o histórico
// inteiro com os rótulos novos). O módulo e a entidade não entram em chave nenhuma da trilha.
//
//	modulo        gestaofinanceira → financeiro, leads → comercial
//	entidade      do Financeiro: lancamento → conta, obra → centro_de_custo...
//	entidadeId    da licença (contratolicenca / licenca), que é o código do módulo
//	campos        a lista dos campos alterados, com os nomes novos
//	alteracoes    o JSON {"campo": [antes, depois]}: os nomes novos, o código do módulo no campo "modulo" (licença)
//	              e os acessos no campo "acessos" (usuário, em CSV)
func regraDaAuditoria(it Item) ([]string, error) {
	if !strings.HasPrefix(texto(it, dynamo.SK), "REG#") {
		return nil, nil
	}
	var tipos []string
	modulo := texto(it, "modulo")
	if novo, ok := modulosDaTrilha[modulo]; ok {
		modulo = novo
		it["modulo"] = s(novo)
		tipos = append(tipos, "módulo do registro")
	}
	if modulo == "financeiro" {
		if novo, ok := entidadesRenomeadas[texto(it, "entidade")]; ok {
			it["entidade"] = s(novo)
			tipos = append(tipos, "entidade do registro")
		}
	}
	if texto(it, "entidade") == "licenca" {
		if c, ok := moduloNovo(texto(it, "entidadeId")); ok {
			it["entidadeId"] = s(c)
			tipos = append(tipos, "entidadeId da licença")
		}
	}
	if lista, ok := it["campos"].(*types.AttributeValueMemberL); ok {
		campos := make([]string, 0, len(lista.Value))
		mudou := false
		for _, v := range lista.Value {
			c, trocou := campoNovo(texto(Item{"c": v}, "c"))
			mudou = mudou || trocou
			campos = append(campos, c)
		}
		if mudou {
			slices.Sort(campos)
			novos := make([]types.AttributeValue, 0, len(campos))
			for _, c := range campos {
				novos = append(novos, s(c))
			}
			it["campos"] = &types.AttributeValueMemberL{Value: novos}
			tipos = append(tipos, "nomes dos campos alterados")
		}
	}
	if bruto := texto(it, "alteracoes"); bruto != "" {
		novo, mudou, err := alteracoesNovas(bruto)
		if err != nil {
			return nil, fmt.Errorf("alterações: %w", err)
		}
		if mudou {
			it["alteracoes"] = s(novo)
			tipos = append(tipos, "alterações (campos e valores)")
		}
	}
	return tipos, nil
}

// alteracoesNovas reescreve o JSON das alterações. Os valores que não mudam passam como estavam (json.RawMessage),
// e o mapa sai com as chaves em ordem, como o json.Marshal da API grava.
func alteracoesNovas(bruto string) (string, bool, error) {
	var pares map[string]json.RawMessage
	if err := json.Unmarshal([]byte(bruto), &pares); err != nil {
		return "", false, err
	}
	novos := make(map[string]json.RawMessage, len(pares))
	mudou := false
	for campo, valor := range pares {
		if c, ok := campoNovo(campo); ok {
			campo, mudou = c, true
		}
		var trocar func(string) (string, bool)
		switch campo {
		case "modulo":
			trocar = moduloNovo
		case "acessos":
			trocar = acessosNovos
		}
		if trocar != nil {
			v, trocou, err := trocarTextos(valor, trocar)
			if err != nil {
				return "", false, fmt.Errorf("campo %s: %w", campo, err)
			}
			valor, mudou = v, mudou || trocou
		}
		if _, repetido := novos[campo]; repetido {
			return "", false, conflito("campo %s com o nome antigo e o novo", campo)
		}
		novos[campo] = valor
	}
	if !mudou {
		return bruto, false, nil
	}
	saida, err := json.Marshal(novos)
	return string(saida), true, err
}

// trocarTextos aplica trocar a cada texto do par [antes, depois] (nulo fica nulo).
func trocarTextos(valor json.RawMessage, trocar func(string) (string, bool)) (json.RawMessage, bool, error) {
	var par []*string
	if err := json.Unmarshal(valor, &par); err != nil {
		return nil, false, err
	}
	mudou := false
	for _, v := range par {
		if v == nil {
			continue
		}
		if novo, ok := trocar(*v); ok {
			*v, mudou = novo, true
		}
	}
	if !mudou {
		return valor, false, nil
	}
	saida, err := json.Marshal(par)
	return saida, true, err
}

// acessosNovos troca os acessos em CSV (o formato da trilha do usuário), normalizados como a API grava.
func acessosNovos(csv string) (string, bool) {
	if csv == "" {
		return csv, false
	}
	lista := strings.Split(csv, ",")
	mudou := false
	for i, a := range lista {
		if c, ok := codigoNovo(a); ok {
			lista[i], mudou = c, true
		}
	}
	if !mudou {
		return csv, false
	}
	return strings.Join(plataforma.NormalizarAcessos(lista), ","), true
}

// ---- Console de Operação ----

// regraDaOperacao: o módulo das medidas de requisição e dos erros.
//
//	REQMIN#<hora> / <minuto>#<módulo>, REQHORA#<dia> / <hora>#<módulo>, REQDIA#<mês> / <dia>#<módulo>   SK
//	EMPRESA#<e> / ERRODIA#<dia>#<módulo>                                                               SK
//	atributo modulo                    nessas, nas por endpoint, nos grupos de erro e nas linhas de log
func regraDaOperacao(it Item) ([]string, error) {
	var tipos []string
	pk, sk := texto(it, dynamo.PK), texto(it, dynamo.SK)
	porModulo := strings.HasPrefix(sk, "ERRODIA#")
	for _, p := range []string{"REQMIN#", "REQHORA#", "REQDIA#"} {
		porModulo = porModulo || strings.HasPrefix(pk, p)
	}
	if i := strings.LastIndex(sk, "#"); porModulo && i >= 0 {
		if c, ok := moduloNovo(sk[i+1:]); ok {
			it[dynamo.SK] = s(sk[:i+1] + c)
			tipo, _, _ := strings.Cut(pk, "#")
			if strings.HasPrefix(sk, "ERRODIA#") {
				tipo = "ERRODIA"
			}
			tipos = append(tipos, "SK com o módulo ("+tipo+")")
		}
	}
	if c, ok := moduloNovo(texto(it, "modulo")); ok {
		it["modulo"] = s(c)
		tipos = append(tipos, "atributo modulo")
	}
	return tipos, nil
}

// ---- Fila (tabela comum) ----

var tiposDaFila = map[string]string{
	"FINANCEIRO.OBRA_RENOMEADA":        "FINANCEIRO.CENTRO_DE_CUSTO_RENOMEADO",
	"FINANCEIRO.CONTRAPARTE_RENOMEADA": "FINANCEIRO.FORNECEDOR_OU_CLIENTE_RENOMEADO",
}

// regraDaFila: o tipo das mensagens de renomear do Financeiro (o corpo, {empresaId, id, nome}, não mudou).
func regraDaFila(it Item) ([]string, error) {
	if !strings.HasPrefix(texto(it, dynamo.PK), dynamo.Global("FILA", "")) {
		return nil, nil
	}
	novo, ok := tiposDaFila[texto(it, "tipo")]
	if !ok {
		return nil, nil
	}
	tipo := texto(it, "tipo")
	it["tipo"] = s(novo)
	return []string{"mensagem " + tipo + " → " + novo}, nil
}

// ---- Lia ----

// regraDaLia: o teto global do dia, COGNITIVO_TETO#<dia> / COGNITIVO_TETO → LIA_TETO#<dia> / LIA_TETO. O resto da
// tabela é da empresa (EMPRESA#...) e vai igual.
func regraDaLia(it Item) ([]string, error) {
	resto, ok := strings.CutPrefix(texto(it, dynamo.PK), "COGNITIVO_TETO#")
	if !ok || texto(it, dynamo.SK) != "COGNITIVO_TETO" {
		return nil, nil
	}
	it[dynamo.PK], it[dynamo.SK] = s(dynamo.Global("LIA_TETO", resto)), s("LIA_TETO")
	return []string{"teto do dia COGNITIVO_TETO → LIA_TETO"}, nil
}
