package financeiro

import (
	"context"
	"sort"
	"strings"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Trilha de auditoria (no Java, a captura automática do Hibernate sobre as entidades de gestaofinanceira): cada escrita
// de conta, categoria, fornecedor ou cliente, centro de custo, item de orçamento, regra recorrente, anexo e aviso de
// vencimento põe o registro na MESMA transação (rollback desfaz o registro junto). Os campos levam os nomes de
// propriedade das entidades JPA do Java (os que a tela Atividade traduz); ficam de fora os de controle (id, criadoEm,
// versao...) e os que só existem no Go (categoriaId). centroDeCustoNome e fornecedorOuClienteNome (no Java, @Formula)
// vão junto: a tela mostra o nome em vez do id. quantidadeDeAnexos só aparece quando não é zero e não muda pela trilha
// da conta (o comprovante tem a trilha dele, do anexo).
//
// Como no Java, não auditam: as trocas em lote da cópia de um nome renomeado (fila), a conferência dos resumos
// (resumo não é entidade), a migração e a limpeza de empresa.

// moduloAuditado é o schema do Java dono das tabelas.
const moduloAuditado = "financeiro"

// Entidades (as tabelas do Java).
const (
	entConta               = "conta"
	entCategoria           = "categoria"
	entFornecedorOuCliente = "fornecedor_ou_cliente"
	entCentroDeCusto       = "centro_de_custo"
	entOrcamento           = "orcamento_item"
	entRecorrente          = "conta_recorrente"
	entAnexo               = "anexo"
	entAviso               = "aviso_de_vencimento"
	// Só do Go (o Java não tinha caixa e bancos).
	entContaBancaria = "conta_bancaria"
	entTransferencia = "transferencia"
)

// campos é a entidade como vai para a trilha (nome de propriedade do Java → valor simples). nil = não existe.
type campos map[string]any

// texto vazio é nulo (a coluna sem valor do Java).
func textoOuNulo(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func inteiroOuNulo(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func camposDaConta(l Conta) campos {
	return campos{
		"numero": l.Numero, "tipo": l.Tipo, "valor": l.Valor, "descricao": l.Descricao, "categoria": l.Categoria,
		"situacao": l.Situacao, "dataVencimento": textoOuNulo(l.DataVencimento),
		"dataPagamento": textoOuNulo(l.DataPagamento), "recorrenteId": textoOuNulo(l.RecorrenteID),
		"centroDeCustoId": textoOuNulo(l.CentroDeCustoID), "centroDeCustoNome": textoOuNulo(l.CentroDeCustoNome),
		"fornecedorOuClienteId": textoOuNulo(l.FornecedorOuClienteID), "fornecedorOuClienteNome": textoOuNulo(l.FornecedorOuClienteNome),
		"parcelamentoId": textoOuNulo(l.ParcelamentoID), "parcela": inteiroOuNulo(l.Parcela),
		"parcelas": inteiroOuNulo(l.Parcelas), "contratoId": textoOuNulo(l.ContratoID),
		"contaBancariaId":    textoOuNulo(l.ContaBancariaID),
		"quantidadeDeAnexos": inteiroOuNulo(int(l.QuantidadeDeAnexos)),
		"competencia":        textoOuNulo(l.Competencia), "desconto": dinheiroOuNulo(l.Desconto),
		"acrescimo": dinheiroOuNulo(l.Acrescimo), "formaDePagamento": textoOuNulo(l.FormaDePagamento),
		"etiquetas": textoOuNulo(strings.Join(l.Etiquetas, ", ")),
	}
}

func dinheiroOuNulo(v Dinheiro) any {
	if v == 0 {
		return nil
	}
	return v
}

func camposDaCategoria(c Categoria) campos {
	return campos{"nome": c.Nome, "tipo": textoOuNulo(c.Tipo), "ativa": c.Ativa}
}

func camposDoFornecedorOuCliente(c FornecedorOuCliente) campos {
	return campos{
		"nome": c.Nome, "tipo": c.Tipo, "documento": textoOuNulo(c.Documento), "telefone": textoOuNulo(c.Telefone),
		"email": textoOuNulo(c.Email), "observacoes": textoOuNulo(c.Observacoes), "ativa": c.Ativa,
		"funcao": textoOuNulo(c.Funcao), "chavePix": textoOuNulo(c.ChavePix), "salario": dinheiroOuNulo(c.Salario), "diaria": dinheiroOuNulo(c.Diaria),
	}
}

func camposDaContaBancaria(c ContaBancaria) campos {
	return campos{"nome": c.Nome, "tipo": c.Tipo, "banco": textoOuNulo(c.Banco), "saldoInicial": c.SaldoInicial,
		"ativa": c.Ativa}
}

func camposDaTransferencia(t Transferencia) campos {
	return campos{"origemId": t.OrigemID, "destinoId": t.DestinoID, "valor": t.Valor, "data": t.Data,
		"descricao": textoOuNulo(t.Descricao)}
}

func camposDoCentroDeCusto(o CentroDeCusto) campos {
	c := campos{
		"nome": o.Nome, "cliente": textoOuNulo(o.Cliente), "endereco": textoOuNulo(o.Endereco),
		"dataInicio": textoOuNulo(o.DataInicio), "dataFim": textoOuNulo(o.DataFim), "situacao": o.Situacao,
		"tipo": o.Tipo,
	}
	if o.ValorContratado != nil {
		c["valorContratado"] = *o.ValorContratado
	}
	return c
}

func camposDoItemDoOrcamento(centroDeCusto string, it ItemDoOrcamento) campos {
	return campos{"centroDeCustoId": centroDeCusto, "categoria": it.Categoria, "valor": it.Valor}
}

func camposDaRecorrente(r Recorrente) campos {
	return campos{
		"tipo": r.Tipo, "valor": r.Valor, "descricao": r.Descricao, "categoria": r.Categoria,
		"periodicidade": r.Periodicidade, "dataBase": textoOuNulo(r.DataBase),
		"vigenciaInicio": textoOuNulo(r.VigenciaInicio), "vigenciaFim": textoOuNulo(r.VigenciaFim), "ativo": r.Ativo,
		"centroDeCustoId": textoOuNulo(r.CentroDeCustoID), "centroDeCustoNome": textoOuNulo(r.CentroDeCustoNome),
		"fornecedorOuClienteId": textoOuNulo(r.FornecedorOuClienteID), "fornecedorOuClienteNome": textoOuNulo(r.FornecedorOuClienteNome),
	}
}

func camposDoAnexo(a Anexo) campos {
	return campos{
		"contaId": a.ContaID, "nomeArquivo": a.NomeArquivo, "tipoConteudo": a.TipoConteudo,
		"tamanho": a.Tamanho, "sha256": a.Sha256,
	}
}

func camposDoAviso(a Aviso) campos {
	return campos{
		"usuarioId": a.UsuarioID, "receberPorEmail": a.ReceberPorEmail, "diasDeAntecedencia": a.DiasDeAntecedencia,
		"ultimoEnvio": textoOuNulo(a.UltimoEnvio),
	}
}

// registro monta o registro da mudança de antes para depois (antes nil = criou; depois nil = excluiu), com o
// usuário da requisição (vazio nas rotinas, como no Java) e a hora do relógio do módulo.
func (m *Modulo) registro(ctx context.Context, e tenant.EmpresaID, entidade, id string, antes, depois campos) auditoriaapi.Registro {
	acao := auditoriaapi.Alterou
	switch {
	case antes == nil:
		acao = auditoriaapi.Criou
	case depois == nil:
		acao = auditoriaapi.Excluiu
	}
	return auditoriaapi.DoRequest(ctx, e, m.relogio.Agora(), moduloAuditado, entidade, id, acao,
		auditoriaapi.Diferenca(antes, depois))
}

// auditar põe na transação o registro da mudança (nada se for uma alteração sem mudança real).
func (m *Modulo) auditar(ctx context.Context, t *transacao, e tenant.EmpresaID, entidade, id string, antes, depois campos) error {
	return m.auditarTodos(t, m.registro(ctx, e, entidade, id, antes, depois))
}

// auditarTodos põe na transação os registros já montados (um item por registro não vazio).
func (m *Modulo) auditarTodos(t *transacao, registros ...auditoriaapi.Registro) error {
	itens, err := m.trilha.Itens(registros...)
	if err != nil {
		return err
	}
	t.itens = append(t.itens, itens...)
	return nil
}

// maximoDeRegistrosDoOrcamento é quanto da transação do orçamento sobra para a trilha: o limite de 100 itens do
// TransactWriteItems menos a conferência do centro de custo e a gravação (ou exclusão) do orçamento.
const maximoDeRegistrosDoOrcamento = 100 - 2

// registrosDoOrcamento são as mudanças do orçamento do centro de custo, uma por linha (categoria), como os itens de
// orcamento_item do Java: linha nova CRIOU, valor trocado ALTEROU, linha tirada EXCLUIU (o Java apagava em lote, sem
// trilha, e criava todas de novo; aqui fica só o que mudou). O id de cada linha é <centro de custo>:<categoria>, porque
// no Go a linha não tem id próprio.
//
// O orçamento tem até 100 linhas e a transação, até 100 itens: se mais de maximoDeRegistrosDoOrcamento linhas mudarem
// de uma vez, as que passam disso viram UM registro ALTEROU do centro de custo inteiro (entidadeId = o centro de custo)
// com o campo "itens" [antes, depois] em "categoria=valor". Assim a trilha nunca sai da transação da mudança.
func (m *Modulo) registrosDoOrcamento(ctx context.Context, e tenant.EmpresaID, centroDeCusto string, antes, depois []ItemDoOrcamento) []auditoriaapi.Registro {
	porCategoria := func(itens []ItemDoOrcamento) map[string]ItemDoOrcamento {
		x := make(map[string]ItemDoOrcamento, len(itens))
		for _, it := range itens {
			x[it.CategoriaID] = it
		}
		return x
	}
	a, d := porCategoria(antes), porCategoria(depois)
	ids := make([]string, 0, len(a)+len(d))
	for id := range a {
		ids = append(ids, id)
	}
	for id := range d {
		if _, ok := a[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	var registros []auditoriaapi.Registro
	var listaAntes, listaDepois []any
	for _, id := range ids {
		var ca, cd campos
		itemAntes, temAntes := a[id]
		itemDepois, temDepois := d[id]
		if temAntes {
			ca = camposDoItemDoOrcamento(centroDeCusto, itemAntes)
		}
		if temDepois {
			cd = camposDoItemDoOrcamento(centroDeCusto, itemDepois)
		}
		r := m.registro(ctx, e, entOrcamento, centroDeCusto+":"+id, ca, cd)
		if r.Vazio() {
			continue
		}
		if len(registros) < maximoDeRegistrosDoOrcamento-1 {
			registros = append(registros, r)
			continue
		}
		// passou do que cabe na transação: vai para o registro único do centro de custo
		if temAntes {
			listaAntes = append(listaAntes, itemAntes.Categoria+"="+itemAntes.Valor.texto())
		}
		if temDepois {
			listaDepois = append(listaDepois, itemDepois.Categoria+"="+itemDepois.Valor.texto())
		}
	}
	if len(listaAntes)+len(listaDepois) > 0 {
		registros = append(registros, auditoriaapi.DoRequest(ctx, e, m.relogio.Agora(), moduloAuditado, entOrcamento,
			centroDeCusto, auditoriaapi.Alterou, map[string]auditoriaapi.Alteracao{"itens": {Antes: listaAntes, Depois: listaDepois}}))
	}
	return registros
}
