package financeiro

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/eventos"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// categoriaPadrao é uma das categorias com que a empresa nova começa. Tipo vazio = serve para entradas e saídas.
type categoriaPadrao struct{ nome, tipo string }

// categoriasPadrao são as mais comuns de uma construtora ou prestadora de serviço (as do CategoriasDaEmpresaNova do
// Java), para o primeiro lançamento não pedir que a pessoa invente nomes. Dá para renomear, desativar ou excluir
// depois em Categorias.
var categoriasPadrao = []categoriaPadrao{
	{"Material", "DESPESA"},
	{"Mão de obra", "DESPESA"},
	{"Aluguel", "DESPESA"},
	{"Combustível", "DESPESA"},
	{"Impostos", "DESPESA"},
	{"Serviços", ""},
	{"Medição", "RECEITA"},
	{"Vendas", "RECEITA"},
}

// categoriasDaEmpresaNova trata a mensagem EmpresaCriada: cadastra as categorias comuns. A que já existir (pelo
// nome, sem diferenciar maiúsculas) fica como está, então rodar de novo não duplica nada.
func (m *Modulo) categoriasDaEmpresaNova(ctx context.Context, msg fila.Mensagem) error {
	var d eventos.DadosDaEmpresaCriada
	if err := json.Unmarshal(msg.Dados, &d); err != nil {
		return err
	}
	id, err := uuid.Parse(d.EmpresaID)
	if err != nil {
		return err
	}
	return m.garantirCategoriasPadrao(ctx, tenant.DaRotina(id))
}

func (m *Modulo) garantirCategoriasPadrao(ctx context.Context, e tenant.EmpresaID) error {
	for _, p := range categoriasPadrao {
		_, existe, err := m.categoriaPorNome(ctx, e, p.nome)
		if err != nil {
			return err
		}
		if existe {
			continue
		}
		nova := Categoria{ID: uuid.NewString(), Nome: p.nome, Tipo: p.tipo, Ativa: true, CriadoEm: m.agora().UnixMilli()}
		if _, err := m.gravarNovaCategoria(ctx, e, nova); err != nil { // falso = outra cópia gravou antes: tudo bem
			return err
		}
	}
	return nil
}
