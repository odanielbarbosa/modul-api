package licencas

import (
	"context"
	"slices"
	"strings"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

var _ api.Contratado = (*Modulo)(nil)

// PlanoELicencas monta a tela "Uso e plano" (ContratoLicencaApiImpl.planoELicencas do Java): só os módulos de negócio
// ligados e licenciáveis entram como "liberados" (o não licenciável, como ATIVIDADE, toda empresa usa); as licenças
// vão todas, por módulo.
func (m *Modulo) PlanoELicencas(ctx context.Context, e tenant.EmpresaID) (api.PlanoELicencas, error) {
	c, _, err := m.s.lerContratacao(ctx, e, false)
	if err != nil {
		return api.PlanoELicencas{}, err
	}
	plano, temPlano, err := m.planoDa(ctx, c)
	if err != nil {
		return api.PlanoELicencas{}, err
	}
	negocio, err := m.negocioLigados(ctx)
	if err != nil {
		return api.PlanoELicencas{}, err
	}
	hoje := m.hoje()
	r := api.PlanoELicencas{Modulos: []api.ModuloLiberado{}, Licencas: []api.LicencaDaEmpresa{}}
	if temPlano {
		r.Plano = &api.PlanoResumo{ID: plano.ID, Codigo: plano.Codigo, Nome: plano.Nome,
			LimiteDeUsuarios: plano.LimiteDeUsuarios, Modulos: slices.Clone(plano.Modulos)}
		if r.Plano.Modulos == nil {
			r.Plano.Modulos = []string{}
		}
	}
	for _, mod := range negocio {
		if !mod.Licenciavel {
			continue
		}
		l, temLicenca := c.Licencas[mod.Codigo]
		vigente := temLicenca && l.Vigente(hoje)
		noPlano := temPlano && plano.incluiModulo(mod.Codigo)
		if !vigente && !noPlano {
			continue
		}
		liberado := api.ModuloLiberado{Codigo: mod.Codigo, Nome: mod.Nome, DoPlano: noPlano, LicencaVigente: vigente}
		if vigente {
			liberado.ValidadeDaLicenca = l.Validade
		}
		r.Modulos = append(r.Modulos, liberado)
	}
	codigos := make([]string, 0, len(c.Licencas))
	for codigo := range c.Licencas {
		codigos = append(codigos, codigo)
	}
	slices.SortFunc(codigos, strings.Compare)
	for _, codigo := range codigos {
		l := c.Licencas[codigo]
		nome := codigo
		if def, ok := catalogo.Buscar(codigo); ok {
			nome = def.Nome
		}
		r.Licencas = append(r.Licencas, api.LicencaDaEmpresa{Modulo: codigo, Nome: nome, Status: l.Status,
			Validade: l.Validade, Vigente: l.Vigente(hoje), Avulsa: l.ContratoID == ""})
	}
	return r, nil
}
