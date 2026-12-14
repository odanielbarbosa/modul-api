package contratos

import (
	"context"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	financeiroapi "github.com/odanielbarbosa/modul-api/internal/financeiro/api"
)

// A porta das contas das medições no financeiro falso: a conta entra nas contas do contrato.

var _ financeiroapi.ContasDasMedicoes = (*financeiroFalso)(nil)

func (f *financeiroFalso) LancarContaDaMedicao(_ context.Context, e tenant.EmpresaID, p financeiroapi.ContaDaMedicao) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(p.MedicaoID)).String()
	if f.porID == nil {
		f.porID = map[string]*contaFalsa{}
	}
	if _, ok := f.porID[e.String()+"|"+id]; ok {
		return id, nil
	}
	f.medicoesLancadas = append(f.medicoesLancadas, p)
	c := &contaFalsa{p.Vencimento, p.Centavos, "PENDENTE"}
	f.porID[e.String()+"|"+id] = c
	f.contas[e.String()+"|"+p.ContratoID] = append(f.contas[e.String()+"|"+p.ContratoID], c)
	return id, nil
}

func (f *financeiroFalso) CancelarContaDaMedicao(_ context.Context, e tenant.EmpresaID, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.porID[e.String()+"|"+id]
	switch {
	case !ok:
		return false, nil
	case c.situacao == "PAGO":
		return true, nil
	}
	c.situacao = "CANCELADO"
	return false, nil
}

func (f *financeiroFalso) SituacoesDasContas(_ context.Context, e tenant.EmpresaID, ids []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := map[string]string{}
	for _, id := range ids {
		if c, ok := f.porID[e.String()+"|"+id]; ok {
			r[id] = c.situacao
		}
	}
	return r, nil
}

// pagar marca a conta como paga.
func (f *financeiroFalso) pagar(e uuid.UUID, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.porID[e.String()+"|"+id].situacao = "PAGO"
}

// empresaFalsa é a Minha empresa do boletim.
type empresaFalsa struct{}

func (empresaFalsa) Dados(context.Context, tenant.EmpresaID) (DadosDaEmpresa, bool, error) {
	return DadosDaEmpresa{RazaoSocial: "CONSTRUTORA SOL LTDA", NomeFantasia: "Construtora Sol", Cnpj: "11222333000181"}, true, nil
}
