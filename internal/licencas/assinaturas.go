package licencas

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/licencas/api"
)

var _ api.Assinaturas = (*Modulo)(nil)

// planoNoPrazo: plano sem prazo ou com prazo até hoje (inclusive).
func (c contratacao) planoNoPrazo(hoje string) bool {
	return c.PlanoValidoAte == "" || hoje <= c.PlanoValidoAte
}

// PlanosAVenda são os planos ativos com algum preço, por nome.
func (m *Modulo) PlanosAVenda(ctx context.Context) ([]api.PlanoAVenda, error) {
	planos, err := m.s.listarPlanos(ctx)
	if err != nil {
		return nil, err
	}
	lista := []api.PlanoAVenda{}
	for _, p := range planos {
		if !p.Ativo || (p.PrecoMensal == nil && p.PrecoAnual == nil) {
			continue
		}
		lista = append(lista, api.PlanoAVenda{ID: p.ID, Codigo: p.Codigo, Nome: p.Nome, Descricao: p.Descricao,
			Modulos: slices.Clone(p.Modulos), LimiteDeUsuarios: p.LimiteDeUsuarios, PrecoMensal: p.PrecoMensal,
			PrecoAnual: p.PrecoAnual})
	}
	return lista, nil
}

// SituacaoDoPlano é o plano da empresa, o prazo dele e o fim do teste.
func (m *Modulo) SituacaoDoPlano(ctx context.Context, e tenant.EmpresaID) (api.SituacaoDoPlano, error) {
	c, _, err := m.s.lerContratacao(ctx, e, true)
	if err != nil {
		return api.SituacaoDoPlano{}, err
	}
	s := api.SituacaoDoPlano{PlanoID: c.PlanoID, ValidoAte: c.PlanoValidoAte}
	for _, l := range c.Licencas {
		if l.Status == LicencaAtiva && l.Validade > s.TesteAte {
			s.TesteAte = l.Validade
		}
	}
	return s, nil
}

// RenovarPlanoPago põe o plano pago na empresa até ate, sem encurtar o prazo que havia.
func (m *Modulo) RenovarPlanoPago(ctx context.Context, e tenant.EmpresaID, planoID, ate string) error {
	if _, err := time.Parse(time.DateOnly, ate); err != nil {
		return err
	}
	if _, err := m.s.alterarContratacao(ctx, e, func(c *contratacao) ([]types.TransactWriteItem, error) {
		if c.PlanoID != planoID {
			c.PlanoID, c.PlanoAtribuidoEm = planoID, m.relogio.Agora().UnixMilli()
		} else if c.PlanoValidoAte == "" {
			return nil, nil // o operador deu o plano sem prazo: o pagamento não o encurta
		}
		if ate > c.PlanoValidoAte {
			c.PlanoValidoAte = ate
		}
		return nil, nil
	}); err != nil {
		return err
	}
	m.acesso.limpar()
	return nil
}

// EncerrarPlanoPago faz o plano pago vencer ontem.
func (m *Modulo) EncerrarPlanoPago(ctx context.Context, e tenant.EmpresaID) error {
	ontem := m.relogio.Agora().In(fuso).AddDate(0, 0, -1).Format(time.DateOnly)
	if _, err := m.s.alterarContratacao(ctx, e, func(c *contratacao) ([]types.TransactWriteItem, error) {
		if c.PlanoID != "" && c.PlanoValidoAte != "" && c.PlanoValidoAte > ontem {
			c.PlanoValidoAte = ontem
		}
		return nil, nil
	}); err != nil {
		return err
	}
	m.acesso.limpar()
	return nil
}

// Centavos é um preço: no JSON, número em reais com 2 casas (49.90), como o BigDecimal do Java.
type Centavos int64

// maximoDeCentavos é o Dinheiro.MAXIMO do Java (9.999.999.999.999,99).
const maximoDeCentavos = 999_999_999_999_999

// MarshalJSON escreve 49.90.
func (c Centavos) MarshalJSON() ([]byte, error) {
	n := int64(c)
	sinal := ""
	if n < 0 {
		sinal, n = "-", -n
	}
	centavos := strconv.FormatInt(n%100, 10)
	if len(centavos) == 1 {
		centavos = "0" + centavos
	}
	return []byte(sinal + strconv.FormatInt(n/100, 10) + "." + centavos), nil
}

// UnmarshalJSON aceita número ou texto numérico com até 2 casas.
func (c *Centavos) UnmarshalJSON(b []byte) error {
	texto := string(bytes.TrimSpace(b))
	if strings.HasPrefix(texto, `"`) {
		if err := json.Unmarshal(b, &texto); err != nil {
			return err
		}
		texto = strings.TrimSpace(texto)
	}
	r, ok := new(big.Rat).SetString(texto)
	if !ok || strings.Contains(texto, "/") {
		return errors.New("preço inválido")
	}
	r.Mul(r, big.NewRat(100, 1))
	if !r.IsInt() || r.Num().CmpAbs(big.NewInt(maximoDeCentavos)) > 0 {
		return errors.New("preço com mais de 2 casas decimais ou grande demais")
	}
	*c = Centavos(r.Num().Int64())
	return nil
}

func deCentavos(v *int64) *Centavos {
	if v == nil {
		return nil
	}
	c := Centavos(*v)
	return &c
}

func paraCentavos(c *Centavos) *int64 {
	if c == nil {
		return nil
	}
	v := int64(*c)
	return &v
}
