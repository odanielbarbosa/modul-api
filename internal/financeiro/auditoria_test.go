package financeiro

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// tabelaDaTrilha é onde a trilha de teste grava (o teste de um módulo não importa o módulo auditoria).
var tabelaDaTrilha = dynamo.DefinicaoDeTabela{Nome: "trilhateste"}

// trilhaDeTeste implementa a Trilha como o módulo auditoria: um Put por registro, na transação de quem muda. O
// registro fica guardado aqui, e o item no DynamoDB diz se a transação dele foi gravada (rollback = não aparece).
type trilhaDeTeste struct {
	t      *testing.T
	c      *dynamo.Cliente
	tabela string
	falhar error

	mu        sync.Mutex
	registros map[string]auditoriaapi.Registro
}

func novaTrilhaDeTeste(t *testing.T, c *dynamo.Cliente) *trilhaDeTeste {
	return &trilhaDeTeste{t: t, c: c, tabela: c.Tabela(tabelaDaTrilha.Nome), registros: map[string]auditoriaapi.Registro{}}
}

func (tr *trilhaDeTeste) Itens(registros ...auditoriaapi.Registro) ([]types.TransactWriteItem, error) {
	if tr.falhar != nil {
		return nil, tr.falhar
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	var itens []types.TransactWriteItem
	for _, r := range registros {
		if !r.Empresa.Valida() || r.Vazio() {
			continue
		}
		id := uuid.NewString()
		tr.registros[id] = r
		itens = append(itens, types.TransactWriteItem{Put: &types.Put{
			TableName: aws.String(tr.tabela),
			Item: map[string]types.AttributeValue{
				dynamo.PK: &types.AttributeValueMemberS{Value: "TRILHA"},
				dynamo.SK: &types.AttributeValueMemberS{Value: id},
			},
			ConditionExpression: aws.String("attribute_not_exists(PK)"),
		}})
	}
	return itens, nil
}

// gravados são os registros cuja transação foi gravada, na ordem em que foram montados.
func (tr *trilhaDeTeste) gravados() []auditoriaapi.Registro {
	tr.t.Helper()
	out, err := tr.c.API.Scan(context.Background(), &dynamodb.ScanInput{TableName: aws.String(tr.tabela), ConsistentRead: aws.Bool(true)})
	if err != nil {
		tr.t.Fatal(err)
	}
	var chaves []struct {
		SK string `dynamodbav:"SK"`
	}
	if err := attributevalue.UnmarshalListOfMaps(out.Items, &chaves); err != nil {
		tr.t.Fatal(err)
	}
	tr.mu.Lock()
	defer tr.mu.Unlock()
	lista := make([]auditoriaapi.Registro, 0, len(chaves))
	for _, k := range chaves {
		lista = append(lista, tr.registros[k.SK])
	}
	return lista
}

// de filtra os gravados de uma entidade (e, se dado, de um id).
func (tr *trilhaDeTeste) de(entidade, id string) []auditoriaapi.Registro {
	tr.t.Helper()
	var lista []auditoriaapi.Registro
	for _, r := range tr.gravados() {
		if r.Entidade == entidade && (id == "" || r.EntidadeID == id) {
			lista = append(lista, r)
		}
	}
	return lista
}

// uma acha o único registro gravado da entidade com a ação.
func (tr *trilhaDeTeste) uma(entidade, id string, acao auditoriaapi.Acao) auditoriaapi.Registro {
	tr.t.Helper()
	var achados []auditoriaapi.Registro
	for _, r := range tr.de(entidade, id) {
		if r.Acao == acao {
			achados = append(achados, r)
		}
	}
	if len(achados) != 1 {
		tr.t.Fatalf("%s %s %s: esperava 1 registro, veio %d: %+v", entidade, id, acao, len(achados), achados)
	}
	return achados[0]
}

func valorDe(v any) string {
	if v == nil {
		return "<nil>"
	}
	return fmt.Sprint(v)
}

func exigirAlteracao(t *testing.T, r auditoriaapi.Registro, campo, antes, depois string) {
	t.Helper()
	a, ok := r.Alteracoes[campo]
	if !ok || valorDe(a.Antes) != antes || valorDe(a.Depois) != depois {
		t.Fatalf("%s.%s: esperava [%s, %s], veio %+v (todas: %+v)", r.Entidade, campo, antes, depois, a, r.Alteracoes)
	}
}

func TestTrilhaDaConta(t *testing.T) {
	a := montar(t, nil)
	l := a.lancar(a.a, `{"tipo":"DESPESA","valor":"10.5","descricao":"Cimento","categoria":"Material","dataVencimento":"2026-12-10"}`)

	criou := a.trilha.uma(entConta, l.ID, auditoriaapi.Criou)
	if criou.Modulo != "financeiro" || criou.UsuarioID != a.usuarioA || criou.Operador ||
		criou.Empresa != tenant.DaRotina(a.empresaA) {
		t.Fatalf("criou: %+v", criou)
	}
	exigirAlteracao(t, criou, "descricao", "<nil>", "Cimento")
	exigirAlteracao(t, criou, "valor", "<nil>", "10.50")
	exigirAlteracao(t, criou, "dataVencimento", "<nil>", "2026-12-10")
	exigirAlteracao(t, criou, "situacao", "<nil>", Pendente)
	for _, fora := range []string{"id", "versao", "criadoEm", "categoriaId", "dataPagamento", "centroDeCustoId", "quantidadeDeAnexos"} {
		if _, ok := criou.Alteracoes[fora]; ok {
			t.Fatalf("criou com %s: %+v", fora, criou.Alteracoes)
		}
	}
	// a categoria nova do catálogo também entra na trilha
	a.trilha.uma(entCategoria, "", auditoriaapi.Criou)

	a.ok(200, a.a, "PUT", "/contas/"+l.ID, `{"tipo":"DESPESA","valor":10.5,"descricao":"Cimento CP-II",`+
		`"categoria":"Material","dataVencimento":"2026-12-10","versao":0}`, nil)
	alterou := a.trilha.uma(entConta, l.ID, auditoriaapi.Alterou)
	if alterou.UsuarioID != a.usuarioA || len(alterou.Alteracoes) != 1 {
		t.Fatalf("alterou: %+v", alterou)
	}
	exigirAlteracao(t, alterou, "descricao", "Cimento", "Cimento CP-II")

	// editar sem mudar nada não grava
	a.ok(200, a.a, "PUT", "/contas/"+l.ID, `{"tipo":"DESPESA","valor":10.5,"descricao":"Cimento CP-II",`+
		`"categoria":"Material","dataVencimento":"2026-12-10","versao":1}`, nil)
	if n := len(a.trilha.de(entConta, l.ID)); n != 2 {
		t.Fatalf("edição sem mudança gravou: %d", n)
	}

	a.ok(200, a.a, "POST", "/contas/"+l.ID+"/pagar", `{"dataPagamento":"2026-12-05"}`, nil)
	var pagou auditoriaapi.Registro
	for _, r := range a.trilha.de(entConta, l.ID) {
		if _, ok := r.Alteracoes["dataPagamento"]; ok {
			pagou = r
		}
	}
	exigirAlteracao(t, pagou, "situacao", Pendente, Pago)
	exigirAlteracao(t, pagou, "dataPagamento", "<nil>", "2026-12-05")

	// erro de regra (já pago) não grava nada
	a.erro(422, "FINANCEIRO.CONTA_JA_PAGA", a.a, "POST", "/contas/"+l.ID+"/cancelar", "")
	if n := len(a.trilha.de(entConta, l.ID)); n != 3 {
		t.Fatalf("registros do lançamento: %d", n)
	}
}

func TestTrilhaDasExclusoes(t *testing.T) {
	a := montar(t, nil)
	var cat, cp comID
	a.ok(201, a.a, "POST", "/categorias", `{"nome":"Transporte","tipo":"DESPESA"}`, &cat)
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Fornecedor X","tipo":"FORNECEDOR","email":"contato@x.com.br"}`, &cp)
	centroDeCusto := a.criarCentroDeCusto(a.a, "Obra Sul")
	a.ok(204, a.a, "DELETE", "/categorias/"+cat.ID, "", nil)
	a.ok(204, a.a, "DELETE", "/fornecedores-e-clientes/"+cp.ID, "", nil)
	a.ok(204, a.a, "DELETE", "/centros-de-custo/"+centroDeCusto, "", nil)

	excluiu := a.trilha.uma(entCategoria, cat.ID, auditoriaapi.Excluiu)
	exigirAlteracao(t, excluiu, "nome", "Transporte", "<nil>")
	exigirAlteracao(t, excluiu, "tipo", "DESPESA", "<nil>")
	exigirAlteracao(t, excluiu, "ativa", "true", "<nil>")
	if excluiu.UsuarioID != a.usuarioA {
		t.Fatalf("usuário: %+v", excluiu)
	}
	// e-mail sai mascarado (lista central de campos sensíveis)
	exigirAlteracao(t, a.trilha.uma(entFornecedorOuCliente, cp.ID, auditoriaapi.Criou), "email", "<nil>", "c***@x.com.br")
	exigirAlteracao(t, a.trilha.uma(entFornecedorOuCliente, cp.ID, auditoriaapi.Excluiu), "nome", "Fornecedor X", "<nil>")
	exigirAlteracao(t, a.trilha.uma(entCentroDeCusto, centroDeCusto, auditoriaapi.Excluiu), "nome", "Obra Sul", "<nil>")
}

func TestTrilhaNaoGravaSemATransacao(t *testing.T) {
	a := montar(t, nil)
	ctx := context.Background()
	e := tenant.DaRotina(a.empresaA)

	// rollback: o nome único já está tomado (sem categoria), a transação é recusada e o registro vai junto
	item, err := a.m.item(e, skNomeDaCategoria("Fantasma"), nomeUnico{ID: uuid.NewString()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.m.c.Gravar(ctx, &dynamodb.PutItemInput{TableName: aws.String(a.m.tabela), Item: item}); err != nil {
		t.Fatal(err)
	}
	a.erro(409, "FINANCEIRO.CATEGORIA_JA_EXISTE", a.a, "POST", "/categorias", `{"nome":"Fantasma"}`)
	if g := a.trilha.gravados(); len(g) != 0 {
		t.Fatalf("rollback gravou trilha: %+v", g)
	}

	// trilha falhando falha a operação, e nada é gravado
	a.trilha.falhar = errors.New("trilha fora do ar")
	if rec := a.chamar(a.a, "POST", "/centros-de-custo", `{"nome":"Obra Norte"}`); rec.Code != 500 {
		t.Fatalf("esperava 500, veio %d %s", rec.Code, rec.Body.String())
	}
	a.trilha.falhar = nil
	rec := a.ok(200, a.a, "GET", "/centros-de-custo", "", nil)
	if strings.Contains(rec.Body.String(), "Obra Norte") {
		t.Fatalf("centro de custo gravado sem trilha: %s", rec.Body.String())
	}
}

func TestTrilhaDoParceladoEmBlocos(t *testing.T) {
	a := montar(t, nil)
	centroDeCusto := a.criarCentroDeCusto(a.a, "Obra")
	var cp comID
	a.ok(201, a.a, "POST", "/fornecedores-e-clientes", `{"nome":"Banco","tipo":"FORNECEDOR"}`, &cp)
	var parcelas []lanc
	// 3 blocos (30 + 30 + 5), cada um com centro de custo, centro de custo × categoria e fornecedor ou cliente nos
	// resumos: cabe nos 100 itens
	a.ok(201, a.a, "POST", "/contas/parcelado", `{"tipo":"DESPESA","valor":650,"parcelas":65,`+
		`"primeiroVencimento":"2027-01-10","descricao":"Máquina","categoria":"Equipamento","centroDeCustoId":"`+centroDeCusto+
		`","fornecedorOuClienteId":"`+cp.ID+`"}`, &parcelas)
	if len(parcelas) != 65 {
		t.Fatalf("parcelas: %d", len(parcelas))
	}
	criados := a.trilha.de(entConta, "")
	if len(criados) != 65 {
		t.Fatalf("registros das parcelas: %d", len(criados))
	}
	ultima := a.trilha.uma(entConta, parcelas[64].ID, auditoriaapi.Criou)
	exigirAlteracao(t, ultima, "parcela", "<nil>", "65")
	exigirAlteracao(t, ultima, "parcelas", "<nil>", "65")
	exigirAlteracao(t, ultima, "centroDeCustoNome", "<nil>", "Obra")
	exigirAlteracao(t, ultima, "fornecedorOuClienteNome", "<nil>", "Banco")

	var canceladas []lanc
	a.ok(200, a.a, "POST", "/contas/parcelamentos/"+*parcelas[0].ParcelamentoID+"/cancelar", "", &canceladas)
	cancelou := a.trilha.uma(entConta, parcelas[3].ID, auditoriaapi.Alterou)
	exigirAlteracao(t, cancelou, "situacao", Pendente, Cancelado)
}

func TestTrilhaDoOrcamentoRecorrenteAnexoEAviso(t *testing.T) {
	a := montar(t, nil)
	centroDeCusto := a.criarCentroDeCusto(a.a, "Obra")
	a.ok(200, a.a, "PUT", "/centros-de-custo/"+centroDeCusto+"/orcamento", `{"itens":[{"categoria":"Material","valor":100},{"categoria":"Frete","valor":5}]}`, nil)
	if n := len(a.trilha.de(entOrcamento, "")); n != 2 {
		t.Fatalf("orçamento criado: %d", n)
	}
	a.ok(200, a.a, "PUT", "/centros-de-custo/"+centroDeCusto+"/orcamento", `{"itens":[{"categoria":"Material","valor":120}]}`, nil)
	var alterou, excluiu int
	for _, r := range a.trilha.de(entOrcamento, "") {
		switch r.Acao {
		case auditoriaapi.Alterou:
			alterou++
			exigirAlteracao(t, r, "valor", "100.00", "120.00")
		case auditoriaapi.Excluiu:
			excluiu++
			exigirAlteracao(t, r, "categoria", "Frete", "<nil>")
		}
	}
	if alterou != 1 || excluiu != 1 {
		t.Fatalf("orçamento trocado: %d alterou, %d excluiu", alterou, excluiu)
	}

	var regra comID
	a.ok(201, a.a, "POST", "/contas-recorrentes", `{"tipo":"DESPESA","valor":1,"descricao":"Internet","categoria":"x",`+
		`"periodicidade":"MENSAL","dataBase":"2026-01-10","vigenciaInicio":"2026-01-01"}`, &regra)
	a.ok(200, a.a, "POST", "/contas-recorrentes/"+regra.ID+"/cancelar", "", nil)
	exigirAlteracao(t, a.trilha.uma(entRecorrente, regra.ID, auditoriaapi.Criou), "periodicidade", "<nil>", "MENSAL")
	exigirAlteracao(t, a.trilha.uma(entRecorrente, regra.ID, auditoriaapi.Alterou), "ativo", "true", "false")

	a.ok(200, a.a, "PUT", "/avisos/meu", `{"receberPorEmail":true,"diasDeAntecedencia":5}`, nil)
	usuario := a.usuarioA.String()
	ligou := a.trilha.uma(entAviso, usuario, auditoriaapi.Criou)
	exigirAlteracao(t, ligou, "diasDeAntecedencia", "<nil>", "5")
	// a rotina marca o envio sem usuário (como no Java)
	if _, err := a.m.EnviarAvisos(context.Background()); err != nil {
		t.Fatal(err)
	}
	rotina := a.trilha.uma(entAviso, usuario, auditoriaapi.Alterou)
	exigirAlteracao(t, rotina, "ultimoEnvio", "<nil>", "2026-12-07")
	if rotina.UsuarioID != uuid.Nil {
		t.Fatalf("rotina com usuário: %+v", rotina)
	}
}

// TestTrilhaDoOrcamentoCabeNaTransacao: 100 linhas novas de uma vez dão 97 registros por linha e um do centro de custo
// com o resto, para a transação (conferência + orçamento + trilha) não passar de 100 itens.
func TestTrilhaDoOrcamentoCabeNaTransacao(t *testing.T) {
	m := &Modulo{relogio: relogio.NovoFixo(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))}
	e := tenant.DaRotina(uuid.New())
	var itens []ItemDoOrcamento
	for i := range 100 {
		itens = append(itens, ItemDoOrcamento{CategoriaID: fmt.Sprintf("c%03d", i), Categoria: fmt.Sprintf("Cat %03d", i), Valor: 100})
	}
	regs := m.registrosDoOrcamento(context.Background(), e, "centro_de_custo", nil, itens)
	if len(regs) != maximoDeRegistrosDoOrcamento {
		t.Fatalf("registros: %d", len(regs))
	}
	junto := regs[len(regs)-1]
	depois, _ := junto.Alteracoes["itens"].Depois.([]any)
	if junto.EntidadeID != "centro_de_custo" || junto.Acao != auditoriaapi.Alterou || len(depois) != 3 || depois[0] != "Cat 097=1.00" {
		t.Fatalf("registro do centro de custo: %+v", junto)
	}
}
