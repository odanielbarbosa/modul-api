package licencas

import (
	"net/http"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// pedidoDeContrato é o corpo do POST /contratos-de-licenca (o CriarContratoRequest do Java): operação do operador da plataforma
// que mira a empresa do corpo.
type pedidoDeContrato struct {
	EmpresaID      *uuid.UUID `json:"empresaId" validate:"required" msg:"required:empresaId é obrigatório"`
	InicioVigencia *data      `json:"inicioVigencia" validate:"required" msg:"required:início da vigência é obrigatório"`
	FimVigencia    *data      `json:"fimVigencia"`
	Modulos        []string   `json:"modulos" validate:"required,min=1" msg:"required,min:informe ao menos um módulo"`
}

type contratoResposta struct {
	ID             string     `json:"id"`
	EmpresaID      string     `json:"empresaId"`
	Status         string     `json:"status"`
	InicioVigencia string     `json:"inicioVigencia"`
	FimVigencia    *string    `json:"fimVigencia"`
	CriadoEm       *time.Time `json:"criadoEm"`
}

// criarContrato cria um contrato com a vigência pedida e dá uma licença ATIVA por módulo, com validade = fim da
// vigência (nulo = sem expiração), como o CriarContratoUseCase do Java. Com uma licença por módulo (ver o roteiro,
// fase 2), a do contrato novo toma o lugar da que a empresa tinha do mesmo módulo.
func (m *Modulo) criarContrato(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeContrato
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	empresa := tenant.ParaOperador(*pedido.EmpresaID)
	if err := m.exigirEmpresaAtiva(ctx, empresa); err != nil {
		return err
	}
	codigos := make([]string, 0, len(pedido.Modulos))
	for _, nome := range pedido.Modulos {
		codigo, err := m.exigirModuloDeNegocio(ctx, nome)
		if err != nil {
			return err
		}
		codigos = append(codigos, codigo)
	}
	inicio, fim := string(*pedido.InicioVigencia), ""
	if pedido.FimVigencia != nil {
		fim = string(*pedido.FimVigencia)
	}
	if fim != "" && fim < inicio {
		return dadosInvalidos("DADOS_INVALIDOS", "Fim da vigência não pode ser antes do início.")
	}
	agora := m.relogio.Agora().UnixMilli()
	k := contrato{ID: uuid.NewString(), Status: ContratoAtivo, InicioVigencia: inicio, FimVigencia: fim, CriadoEm: agora}
	item, err := m.s.putDoContrato(empresa, k)
	if err != nil {
		return err
	}
	_, err = m.s.alterarContratacao(ctx, empresa, func(c *contratacao) ([]types.TransactWriteItem, error) {
		for _, codigo := range codigos {
			c.Licencas[codigo] = Licenca{Modulo: codigo, ContratoID: k.ID, Status: LicencaAtiva, Validade: fim, CriadaEm: agora}
		}
		return []types.TransactWriteItem{item}, nil
	})
	if err != nil {
		return err
	}
	m.acesso.limpar()
	w.Header().Set("Location", "/contratos-de-licenca/"+k.ID)
	return web.JSON(w, http.StatusCreated, contratoResposta{
		ID: k.ID, EmpresaID: empresa.String(), Status: k.Status, InicioVigencia: inicio, FimVigencia: opcional(fim),
		CriadoEm: instante(agora),
	})
}
