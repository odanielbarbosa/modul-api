package contratos

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	contratosapi "github.com/odanielbarbosa/modul-api/internal/contratos/api"
)

func TestCriarContratoComClientePelaPorta(t *testing.T) {
	a := montar(t, nil)
	ctx := context.Background()
	centavos := int64(1_500_050)
	novo := contratosapi.NovoContrato{ID: uuid.NewString(), Titulo: "Reforma da cozinha", ParteNome: "Maria Lima",
		ParteDocumento: "529.982.247-25", ParteEmail: "Maria@Email.com", Centavos: &centavos, DataInicio: "2026-12-07",
		Observacoes: "Criado a partir do orçamento nº 3."}
	criado, err := a.m.CriarContratoComCliente(ctx, tenant.DaRotina(a.empresaA), novo)
	if err != nil || criado.ID != novo.ID || criado.Numero != 1 {
		t.Fatalf("criado: %+v %v", criado, err)
	}
	// repetir com o mesmo id devolve o mesmo contrato, sem criar outro
	repetido, err := a.m.CriarContratoComCliente(ctx, tenant.DaRotina(a.empresaA), novo)
	if err != nil || repetido != criado {
		t.Fatalf("repetido: %+v %v", repetido, err)
	}
	c, ok, err := a.m.contrato(ctx, tenant.DaRotina(a.empresaA), novo.ID)
	if err != nil || !ok || c.Tipo != Cliente || c.Periodicidade != Unico || c.Valor == nil || *c.Valor != 1_500_050 ||
		c.ParteDocumento != "52998224725" || c.ParteEmail != "maria@email.com" || c.DataInicio != "2026-12-07" ||
		c.IndiceDeReajuste != Nenhum {
		t.Fatalf("contrato: %+v %v %v", c, ok, err)
	}
	// a outra empresa não enxerga o contrato
	if _, ok, _ := a.m.contrato(ctx, tenant.DaRotina(a.empresaB), novo.ID); ok {
		t.Fatal("contrato vazou para outra empresa")
	}
	// dado inválido volta o erro dos Contratos
	novo.ID, novo.ParteDocumento = uuid.NewString(), "123"
	_, err = a.m.CriarContratoComCliente(ctx, tenant.DaRotina(a.empresaA), novo)
	if e, ok := erros.Como(err); !ok || e.Codigo != "COMUM.CPF_OU_CNPJ_INVALIDO" {
		t.Fatalf("documento inválido: %v", err)
	}
}
