package licencas

import (
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

// A implementação de api.Licencas, para os outros módulos.

// EmpresaTemAcessoAoModulo diz se o módulo está no plano da empresa ou com licença vigente hoje. Guarda a resposta por até 60 s.
func (m *Modulo) EmpresaTemAcessoAoModulo(ctx context.Context, e tenant.EmpresaID, modulo string) (bool, error) {
	if !e.Valida() {
		return false, nil
	}
	codigo := strings.ToUpper(strings.TrimSpace(modulo))
	return m.acesso.obter(e.String()+"|"+codigo, func() (bool, error) {
		c, err := m.contratacaoQueVale(ctx, e)
		if err != nil {
			return false, err
		}
		if l, ok := c.Licencas[codigo]; ok && l.Vigente(m.hoje()) {
			return true, nil
		}
		plano, ok, err := m.planoDa(ctx, c)
		return ok && plano.incluiModulo(codigo), err
	})
}

// ModuloLigado diz que o módulo não está desligado pelo ambiente nem pelo operador (só vale para módulo que ele pode desligar).
func (m *Modulo) ModuloLigado(ctx context.Context, modulo string) (bool, error) {
	definicao, ok := catalogo.Buscar(modulo)
	if !ok {
		return true, nil
	}
	if m.ambiente[definicao.Codigo] {
		return false, nil
	}
	if !definicao.DesligavelPeloOperador() {
		return true, nil
	}
	desligados, err := m.desligadosPeloOperador(ctx)
	if err != nil {
		return false, err
	}
	_, desligado := desligados[definicao.Codigo]
	return !desligado, nil
}

func (m *Modulo) desligadosPeloOperador(ctx context.Context) (map[string]desligado, error) {
	return m.desligado.obter(struct{}{}, func() (map[string]desligado, error) { return m.s.listarDesligados(ctx) })
}

// ItensDaEmpresaNova implementa api.Licencas.ItensDaEmpresaNova.
func (m *Modulo) ItensDaEmpresaNova(ctx context.Context, e tenant.EmpresaID, informados []string) (api.EmpresaNova, error) {
	agora := m.relogio.Agora().UnixMilli()
	c := contratacao{Licencas: map[string]Licenca{}}
	var extras []types.TransactWriteItem
	modulos := informados
	codigos := informados
	if len(informados) == 0 {
		padrao, ok, err := m.s.buscarPadrao(ctx)
		if err != nil {
			return api.EmpresaNova{}, err
		}
		if ok {
			c.PlanoID, c.PlanoAtribuidoEm = padrao.ID, agora
			extras = append(extras, m.s.conferirPlanoAtivo(padrao.ID))
			modulos, codigos = padrao.Modulos, nil
		} else {
			modulos = catalogo.PadraoNoContrato()
			codigos = modulos
		}
	}
	var novo *contrato
	if len(codigos) > 0 {
		k, item, err := m.novoContrato(ctx, e, &c, codigos, "", agora)
		if err != nil {
			return api.EmpresaNova{}, err
		}
		novo = &k
		extras = append(extras, item)
	}
	put, err := m.s.putDaContratacao(e, c, false)
	if err != nil {
		return api.EmpresaNova{}, err
	}
	auditoria, err := m.auditarEmpresaNova(ctx, e, c, novo)
	if err != nil {
		return api.EmpresaNova{}, err
	}
	itens := append([]types.TransactWriteItem{{Put: put}}, extras...)
	return api.EmpresaNova{Itens: append(itens, auditoria...), Modulos: append([]string(nil), modulos...)}, nil
}

// ItensDoCadastro monta o trial do cadastro, como o CadastroUseCase do Java: um contrato com os módulos até fim
// (AAAA-MM-DD, inclusive) e o plano padrão, se houver (o que fica depois do trial). Modulos = os do trial mais os do
// plano.
func (m *Modulo) ItensDoCadastro(ctx context.Context, e tenant.EmpresaID, modulos []string, fim string) (api.EmpresaNova, error) {
	agora := m.relogio.Agora().UnixMilli()
	c := contratacao{Licencas: map[string]Licenca{}}
	k, item, err := m.novoContrato(ctx, e, &c, modulos, fim, agora)
	if err != nil {
		return api.EmpresaNova{}, err
	}
	extras := []types.TransactWriteItem{item}
	liberados := append([]string(nil), modulos...)
	padrao, ok, err := m.s.buscarPadrao(ctx)
	if err != nil {
		return api.EmpresaNova{}, err
	}
	if ok {
		c.PlanoID, c.PlanoAtribuidoEm = padrao.ID, agora
		extras = append(extras, m.s.conferirPlanoAtivo(padrao.ID))
		for _, p := range padrao.Modulos {
			if !slices.Contains(liberados, p) {
				liberados = append(liberados, p)
			}
		}
		sort.Strings(liberados)
	}
	put, err := m.s.putDaContratacao(e, c, false)
	if err != nil {
		return api.EmpresaNova{}, err
	}
	auditoria, err := m.auditarEmpresaNova(ctx, e, c, &k)
	if err != nil {
		return api.EmpresaNova{}, err
	}
	itens := append([]types.TransactWriteItem{{Put: put}}, extras...)
	return api.EmpresaNova{Itens: append(itens, auditoria...), Modulos: liberados}, nil
}

// auditarEmpresaNova são os itens da trilha da contratação da empresa nova (vão no fim da lista): o contrato criado,
// se houver, as licenças e o plano.
func (m *Modulo) auditarEmpresaNova(ctx context.Context, e tenant.EmpresaID, c contratacao, k *contrato) ([]types.TransactWriteItem, error) {
	var registros []auditoriaapi.Registro
	if k != nil {
		registros = append(registros, m.registro(ctx, e, "contrato", k.ID, nil, contratoAuditado(*k)))
	}
	registros = append(registros, m.registrosDaContratacao(ctx, e, contratacao{}, c)...)
	return m.itensDeAuditoria(registros...)
}

// novoContrato valida os módulos (de negócio), põe uma licença por módulo na contratação e devolve o item do
// contrato e o item dele. fim vazio = sem expiração.
func (m *Modulo) novoContrato(ctx context.Context, e tenant.EmpresaID, c *contratacao, modulos []string, fim string,
	agora int64) (contrato, types.TransactWriteItem, error) {
	var codigos []string
	for _, nome := range modulos {
		codigo, err := m.exigirModuloDeNegocio(ctx, nome)
		if err != nil {
			return contrato{}, types.TransactWriteItem{}, err
		}
		codigos = append(codigos, codigo)
	}
	k := contrato{ID: uuid.NewString(), Status: ContratoAtivo, InicioVigencia: m.hoje(), FimVigencia: fim, CriadoEm: agora}
	for _, codigo := range codigos {
		c.Licencas[codigo] = Licenca{Modulo: codigo, ContratoID: k.ID, Status: LicencaAtiva, Validade: fim, CriadaEm: agora}
	}
	item, err := m.s.putDoContrato(e, k)
	return k, item, err
}

// LimiteDeUsuarios devolve o limite do plano da empresa (o da titular da conta); nil = sem limite.
func (m *Modulo) LimiteDeUsuarios(ctx context.Context, e tenant.EmpresaID) (*int, error) {
	c, err := m.contratacaoQueVale(ctx, e)
	if err != nil {
		return nil, err
	}
	plano, ok, err := m.planoDa(ctx, c)
	if err != nil || !ok {
		return nil, err
	}
	return plano.LimiteDeUsuarios, nil
}

// PedidosDaLiaPorMes é o saldo mensal de pedidos da Lia do plano da empresa; nil = sem plano ou plano sem o número
// (vale o padrão do ambiente).
func (m *Modulo) PedidosDaLiaPorMes(ctx context.Context, e tenant.EmpresaID) (*int, error) {
	c, err := m.contratacaoQueVale(ctx, e)
	if err != nil {
		return nil, err
	}
	plano, ok, err := m.planoDa(ctx, c)
	if err != nil || !ok {
		return nil, err
	}
	return plano.PedidosDaLiaPorMes, nil
}

// LimiteDeEmpresas devolve quantas empresas a conta pode ter: as do plano da titular (sem plano, plano vencido ou
// plano de antes do multiempresa: 1) mais as empresas extras vigentes liberadas para a titular.
func (m *Modulo) LimiteDeEmpresas(ctx context.Context, e tenant.EmpresaID) (api.LimiteDeEmpresas, error) {
	titular, err := m.titularDe(ctx, e)
	if err != nil {
		return api.LimiteDeEmpresas{}, err
	}
	limite := api.LimiteDeEmpresas{DoPlano: 1}
	c, _, err := m.s.lerContratacao(ctx, titular, false)
	if err != nil {
		return limite, err
	}
	plano, ok, err := m.planoDa(ctx, c)
	if err != nil {
		return limite, err
	}
	if ok {
		limite.DoPlano = plano.empresas()
	}
	extras, err := m.s.empresasExtras(ctx, titular)
	if err != nil {
		return limite, err
	}
	limite.Extras = extrasVigentes(extras, m.hoje())
	return limite, nil
}

// planoDa é o plano da empresa, se houver e estiver no prazo (o pago vence; o sem prazo não).
func (m *Modulo) planoDa(ctx context.Context, c contratacao) (Plano, bool, error) {
	if c.PlanoID == "" || !c.planoNoPrazo(m.hoje()) {
		return Plano{}, false, nil
	}
	return m.s.buscarPlano(ctx, c.PlanoID)
}

// LimparEmpresa apaga um lote dos itens da empresa no módulo (a exclusão definitiva de empresa da plataforma): a
// contratação (licenças e plano) e os contratos. Devolve quantos apagou; 0 = acabou. Pode rodar de novo depois de uma
// falha.
func (m *Modulo) LimparEmpresa(ctx context.Context, e tenant.EmpresaID, lote int) (int, error) {
	n, err := m.s.limparEmpresa(ctx, e, lote)
	if n > 0 {
		m.acesso.limpar()
	}
	return n, err
}
