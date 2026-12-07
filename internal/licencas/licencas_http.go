package licencas

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

type licencaResposta struct {
	Modulo   string  `json:"modulo"`
	Nome     string  `json:"nome"`
	Status   string  `json:"status"`
	Validade *string `json:"validade"`
	Vigente  bool    `json:"vigente"`
}

// daLicenca: o nome vem do catálogo; licença de um módulo que não existe mais mostra o próprio código.
func daLicenca(l Licenca, hoje string) licencaResposta {
	nome := l.Modulo
	if mod, ok := catalogo.Buscar(l.Modulo); ok {
		nome = mod.Nome
	}
	return licencaResposta{Modulo: l.Modulo, Nome: nome, Status: l.Status, Validade: opcional(l.Validade),
		Vigente: l.Vigente(hoje)}
}

// data é uma data AAAA-MM-DD no JSON (LocalDate do Java).
type data string

func (d *data) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if _, err := time.Parse(time.DateOnly, s); err != nil {
		return err
	}
	*d = data(s)
	return nil
}

var errLicencaNaoEncontrada = func(e tenant.EmpresaID, modulo string) error {
	return erros.Novo(erros.NaoEncontrado, "CONTRATO_LICENCA.LICENCA_NAO_ENCONTRADA",
		"Licença não encontrada para o módulo "+modulo+" da empresa "+e.String()+".")
}

// listarLicencas: todas as licenças da empresa, por módulo.
func (m *Modulo) listarLicencas(w http.ResponseWriter, r *http.Request) error {
	empresa, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	c, _, err := m.s.lerContratacao(r.Context(), empresa, false)
	if err != nil {
		return err
	}
	modulos := make([]string, 0, len(c.Licencas))
	for codigo := range c.Licencas {
		modulos = append(modulos, codigo)
	}
	slices.Sort(modulos)
	hoje := m.hoje()
	lista := make([]licencaResposta, 0, len(modulos))
	for _, codigo := range modulos {
		lista = append(lista, daLicenca(c.Licencas[codigo], hoje))
	}
	return web.JSON(w, http.StatusOK, lista)
}

type pedidoDeLicenca struct {
	Modulo   string `json:"modulo" validate:"naovazio" msg:"naovazio:módulo é obrigatório"`
	Validade *data  `json:"validade"`
}

// concederLicenca concede (ou renova) a licença avulsa de um módulo: ATIVA com a validade pedida (nula = sem
// expiração). Idempotente por módulo.
func (m *Modulo) concederLicenca(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	empresa, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	var pedido pedidoDeLicenca
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	if err := m.exigirEmpresaAtiva(ctx, empresa); err != nil {
		return err
	}
	codigo, err := m.exigirModuloDeNegocio(ctx, pedido.Modulo)
	if err != nil {
		return err
	}
	validade := ""
	if pedido.Validade != nil {
		validade = string(*pedido.Validade)
	}
	c, err := m.s.alterarContratacao(ctx, empresa, func(c *contratacao) ([]types.TransactWriteItem, error) {
		l, existe := c.Licencas[codigo]
		if !existe {
			l = Licenca{Modulo: codigo, CriadaEm: m.relogio.Agora().UnixMilli()}
		}
		l.Status, l.Validade = LicencaAtiva, validade
		c.Licencas[codigo] = l
		return nil, nil
	})
	if err != nil {
		return err
	}
	m.acesso.limpar()
	return web.JSON(w, http.StatusOK, daLicenca(c.Licencas[codigo], m.hoje()))
}

func (m *Modulo) suspenderLicenca(w http.ResponseWriter, r *http.Request) error {
	return m.mudarSituacao(w, r, LicencaSuspensa)
}

func (m *Modulo) reativarLicenca(w http.ResponseWriter, r *http.Request) error {
	return m.mudarSituacao(w, r, LicencaAtiva)
}

// mudarSituacao suspende ou reativa a licença de um módulo da empresa (404 se ela não tem licença dele).
func (m *Modulo) mudarSituacao(w http.ResponseWriter, r *http.Request, situacao string) error {
	ctx := r.Context()
	empresa, err := empresaDoCaminho(r)
	if err != nil {
		return err
	}
	codigo, err := normalizar(r.PathValue("modulo"))
	if err != nil {
		return err
	}
	c, err := m.s.alterarContratacao(ctx, empresa, func(c *contratacao) ([]types.TransactWriteItem, error) {
		l, existe := c.Licencas[codigo]
		if !existe {
			return nil, errLicencaNaoEncontrada(empresa, codigo)
		}
		l.Status = situacao
		c.Licencas[codigo] = l
		return nil, nil
	})
	if err != nil {
		return err
	}
	m.acesso.limpar()
	return web.JSON(w, http.StatusOK, daLicenca(c.Licencas[codigo], m.hoje()))
}
