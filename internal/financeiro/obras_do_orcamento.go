package financeiro

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
	"github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// A porta internal/financeiro/api.ObrasDoOrcamento: o orçamento ganho abre a obra (centro de custo do tipo OBRA). O id
// vem dos Orçamentos (sempre o mesmo para o orçamento), então repetir devolve a obra que já existe.

var _ api.ObrasDoOrcamento = (*Modulo)(nil)

// maximoDoNomeDoCentro é o limite do nome e do cliente do centro de custo.
const maximoDoNomeDoCentro = 150

// AbrirObraDoOrcamento cria a obra (ou devolve a que já existe com o mesmo id).
func (m *Modulo) AbrirObraDoOrcamento(ctx context.Context, e tenant.EmpresaID, n api.NovaObra) (api.ObraAberta, error) {
	id, err := uuid.Parse(n.ID)
	if err != nil {
		return api.ObraAberta{}, dadosInvalidos("Identificador do centro de custo inválido.")
	}
	if atual, ok, err := m.centroDeCusto(ctx, e, id.String()); err != nil || ok {
		return api.ObraAberta{ID: atual.ID, Nome: atual.Nome}, err
	}
	base := strings.TrimSpace(n.Nome)
	if base == "" {
		return api.ObraAberta{}, dadosInvalidos("Nome do centro de custo é obrigatório.")
	}
	nomes := []string{cortarTexto(base, maximoDoNomeDoCentro)}
	if ref := strings.TrimSpace(n.Referencia); ref != "" {
		sufixo := " (" + ref + ")"
		nomes = append(nomes, cortarTexto(base, maximoDoNomeDoCentro-tamanho(sufixo))+sufixo)
	}
	valor := Dinheiro(max(n.Centavos, 0))
	for _, nome := range nomes {
		if _, existe, err := m.centroDeCustoPorNome(ctx, e, nome); err != nil {
			return api.ObraAberta{}, err
		} else if existe {
			continue
		}
		o := CentroDeCusto{ID: id.String(), Nome: nome, Cliente: cortarTexto(strings.TrimSpace(n.Cliente), maximoDoNomeDoCentro),
			DataInicio: n.DataInicio, Situacao: EmAndamento, ValorContratado: &valor, Tipo: CentroObra,
			CriadoEm: m.agora().UnixMilli()}
		item, err := m.item(e, skCentroDeCusto(o.ID), o, nil)
		if err != nil {
			return api.ObraAberta{}, err
		}
		unico, err := m.item(e, skNomeDoCentroDeCusto(o.Nome), nomeUnico{ID: o.ID}, nil)
		if err != nil {
			return api.ObraAberta{}, err
		}
		t := m.novaTransacao()
		t.gravar(item, naoExiste, nil)
		t.gravar(unico, naoExiste, nil)
		if err := m.auditar(ctx, t, e, entCentroDeCusto, o.ID, nil, camposDoCentroDeCusto(o)); err != nil {
			return api.ObraAberta{}, err
		}
		err = m.executar(ctx, t)
		if err == nil {
			web.Anotar(ctx, web.AnotacaoObraCriada, o.ID)
			return api.ObraAberta{ID: o.ID, Nome: o.Nome}, nil
		}
		if !dynamo.CondicaoFalhou(err) {
			return api.ObraAberta{}, err
		}
		// outra chamada abriu a mesma obra ao mesmo tempo, ou o nome foi tomado no meio
		if atual, ok, err := m.centroDeCusto(ctx, e, o.ID); err != nil || ok {
			return api.ObraAberta{ID: atual.ID, Nome: atual.Nome}, err
		}
	}
	return api.ObraAberta{}, erroCentroDeCustoJaExiste(nomes[len(nomes)-1])
}

// cortarTexto deixa o texto com no máximo n caracteres (sem espaço no fim).
func cortarTexto(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n]))
}
