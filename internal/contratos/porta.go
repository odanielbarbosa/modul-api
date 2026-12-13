package contratos

import (
	"context"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	contratosapi "github.com/odanielbarbosa/modul-api/internal/contratos/api"
)

var _ contratosapi.Contratos = (*Modulo)(nil)

// CriarContratoComCliente implementa api.Contratos: o contrato do orçamento ganho (Orçamentos).
func (m *Modulo) CriarContratoComCliente(ctx context.Context, e tenant.EmpresaID, novo contratosapi.NovoContrato) (
	contratosapi.ContratoCriado, error) {
	id, err := uuid.Parse(novo.ID)
	if err != nil {
		return contratosapi.ContratoCriado{}, dadosInvalidos("Identificador do contrato inválido.")
	}
	if atual, ok, err := m.contrato(ctx, e, id.String()); err != nil {
		return contratosapi.ContratoCriado{}, err
	} else if ok {
		return contratosapi.ContratoCriado{ID: atual.ID, Numero: atual.Numero}, nil
	}
	inicio, ok := lerData(novo.DataInicio)
	if !ok {
		return contratosapi.ContratoCriado{}, dadosInvalidos("Data de início é obrigatória.")
	}
	d := dados{tipo: Cliente, titulo: novo.Titulo, parteNome: strings.TrimSpace(novo.ParteNome), inicio: inicio,
		indice: Nenhum, dias: diasDeAvisoPadrao, observacoes: novo.Observacoes, periodicidade: Unico}
	if d.parteNome == "" {
		return contratosapi.ContratoCriado{}, dadosInvalidos("Nome da parte é obrigatório.")
	}
	if tamanho(d.parteNome) > tamanhoMaximoDoNome {
		return contratosapi.ContratoCriado{}, dadosInvalidos("Nome da parte deve ter no máximo " +
			strconv.Itoa(tamanhoMaximoDoNome) + " caracteres.")
	}
	if strings.TrimSpace(novo.ParteDocumento) != "" {
		if d.parteDocumento, err = cpfOuCnpj(novo.ParteDocumento); err != nil {
			return contratosapi.ContratoCriado{}, err
		}
	}
	if strings.TrimSpace(novo.ParteEmail) != "" {
		if d.parteMail, ok = emailValido(novo.ParteEmail); !ok {
			return contratosapi.ContratoCriado{}, dadosInvalidos("E-mail da parte inválido.")
		}
	}
	if novo.Centavos != nil {
		v := Dinheiro(*novo.Centavos)
		d.valor = &v
	}
	if err := d.validar(); err != nil {
		return contratosapi.ContratoCriado{}, err
	}
	c := Contrato{ID: id.String(), CriadoEm: m.agora().UnixMilli()}
	d.aplicar(&c)
	if err := m.gravarNovo(ctx, e, &c); err != nil {
		return contratosapi.ContratoCriado{}, err
	}
	return contratosapi.ContratoCriado{ID: c.ID, Numero: c.Numero}, nil
}
