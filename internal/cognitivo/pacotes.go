package cognitivo

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Gestão do ModulAI: o saldo de pedidos da Lia de uma empresa e os pacotes extras que o operador lança depois da
// venda (ou de cortesia). No Java, o LiaDaEmpresaController do módulo operacao, pela CognitivoApi.

const (
	quantidadeMaximaDoPacote = 100_000
	observacaoMaximaDoPacote = 300
	mesesDeValidade          = 12
	// maximoDeCentavos é o maior valor de um NUMERIC(15,2) (o Dinheiro.MAXIMO do Java).
	maximoDeCentavos = 999_999_999_999_999
)

// Dinheiro é um valor em centavos; no JSON, número com 2 casas (150.00), como o BigDecimal do Java.
type Dinheiro int64

// MarshalJSON escreve 1234.50.
func (d Dinheiro) MarshalJSON() ([]byte, error) {
	n := int64(d)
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

// decimal é um BigDecimal da requisição: o valor exato (big.Rat) e o texto como veio (para a mensagem).
type decimal struct {
	presente bool
	valor    *big.Rat
	texto    string
}

// UnmarshalJSON aceita número ou texto numérico (como o Jackson); null = ausente.
func (d *decimal) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if string(b) == "null" {
		*d = decimal{}
		return nil
	}
	texto := string(b)
	if strings.HasPrefix(texto, `"`) {
		if err := json.Unmarshal(b, &texto); err != nil {
			return err
		}
		texto = strings.TrimSpace(texto)
	}
	r, ok := new(big.Rat).SetString(texto)
	if !ok || strings.ContainsAny(texto, "/") {
		return errors.New("valor decimal inválido")
	}
	*d = decimal{presente: true, valor: r, texto: texto}
	return nil
}

// textoPlano é o toPlainString do BigDecimal (sem expoente).
func (d decimal) textoPlano() string {
	if !strings.ContainsAny(d.texto, "eE") {
		return strings.TrimPrefix(d.texto, "+")
	}
	casas := 0
	for den := new(big.Int).Set(d.valor.Denom()); den.Cmp(big.NewInt(1)) > 0; casas++ {
		den.Div(den, big.NewInt(10))
	}
	return d.valor.FloatString(casas)
}

// exato é o Dinheiro.exato do Java: mais de 2 casas ou acima do máximo → 422 COMUM.DINHEIRO_INVALIDO.
func (d decimal) exato() (Dinheiro, error) {
	cem := new(big.Rat).Mul(d.valor, big.NewRat(100, 1))
	if !cem.IsInt() {
		return 0, erros.Novo(erros.RegraDeNegocio, "COMUM.DINHEIRO_INVALIDO",
			"Valor monetário com mais de 2 casas decimais: "+d.textoPlano())
	}
	c := cem.Num()
	if new(big.Int).Abs(c).Cmp(big.NewInt(maximoDeCentavos)) > 0 {
		return 0, erros.Novo(erros.RegraDeNegocio, "COMUM.DINHEIRO_INVALIDO",
			"Valor grande demais: o máximo é R$ 9.999.999.999.999,99.")
	}
	return Dinheiro(c.Int64()), nil
}

// data é um LocalDate da requisição (AAAA-MM-DD); null = ausente.
type data struct {
	presente bool
	t        time.Time
}

func (d *data) UnmarshalJSON(b []byte) error {
	if string(bytes.TrimSpace(b)) == "null" {
		*d = data{}
		return nil
	}
	var texto string
	if err := json.Unmarshal(b, &texto); err != nil {
		return err
	}
	t, err := time.Parse(formatoDeDia, texto)
	if err != nil {
		return err
	}
	*d = data{presente: true, t: t}
	return nil
}

type pedidoDePacote struct {
	Quantidade *int    `json:"quantidade" validate:"required,min=1,max=100000" msg:"required:quantidade é obrigatória|min:quantidade deve ser ao menos 1|max:quantidade deve ser no máximo 100000"`
	ValidoAte  data    `json:"validoAte"`
	Valor      decimal `json:"valor"`
	Cortesia   *bool   `json:"cortesia"`
	Observacao *string `json:"observacao" validate:"omitempty,max=300" msg:"max:observação deve ter no máximo 300 caracteres"`
}

// ler o corpo e validar como o Bean Validation do LancarPacoteDaLiaCommand (400 COMUM.DADOS_INVALIDOS).
func lerPedidoDePacote(r *http.Request) (pedidoDePacote, error) {
	var p pedidoDePacote
	err := web.LerJSON(r, &p)
	var invalidos *web.CamposInvalidos
	if err != nil && !errors.As(err, &invalidos) {
		return p, err
	}
	if p.Valor.presente && p.Valor.valor.Sign() < 0 {
		if invalidos == nil {
			invalidos = &web.CamposInvalidos{}
		}
		invalidos.Campos = append(invalidos.Campos, erros.CampoInvalido{Campo: "valor", Mensagem: "valor não pode ser negativo"})
	}
	if invalidos != nil {
		return p, invalidos
	}
	return p, nil
}

// PacoteResposta é o pacote extra no JSON. Valor nulo = cortesia; vencido = passou da validade.
type pacoteResposta struct {
	ID         string    `json:"id"`
	Quantidade int       `json:"quantidade"`
	Restante   int       `json:"restante"`
	ValidoAte  string    `json:"validoAte"`
	Valor      *Dinheiro `json:"valor"`
	Cortesia   bool      `json:"cortesia"`
	Observacao *string   `json:"observacao"`
	CriadoEm   string    `json:"criadoEm"`
	Vencido    bool      `json:"vencido"`
}

func instante(ms int64) string {
	t := time.UnixMilli(ms).UTC()
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05Z")
	}
	return t.Format("2006-01-02T15:04:05.000Z")
}

func pacoteDe(p pacote, hoje string) pacoteResposta {
	r := pacoteResposta{ID: p.ID, Quantidade: p.Quantidade, Restante: p.Restante, ValidoAte: p.ValidoAte,
		Cortesia: p.Cortesia, Observacao: p.Observacao, CriadoEm: instante(p.CriadoEm), Vencido: !p.valeEm(hoje)}
	if p.Valor != nil {
		v := Dinheiro(*p.Valor)
		r.Valor = &v
	}
	return r
}

type liaDaEmpresa struct {
	EmpresaID   string `json:"empresaId"`
	RazaoSocial string `json:"razaoSocial"`
	Saldo
	Pacotes []pacoteResposta `json:"pacotes"`
}

var errIDInvalido = func(nome, valor string) error {
	return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "Parâmetro '"+nome+"' inválido: "+valor)
}

// empresaDoCaminho é a empresa sobre a qual o operador age ({empresaId} do caminho), que precisa existir (404
// OPERACAO.EMPRESA_NAO_ENCONTRADA). Devolve também a razão social.
func (m *Modulo) empresaDoCaminho(r *http.Request) (tenant.EmpresaID, string, error) {
	e, err := idDaEmpresa(r)
	if err != nil {
		return tenant.EmpresaID{}, "", err
	}
	razao, ok, err := m.empresas.RazaoSocial(r.Context(), e)
	if err != nil {
		return tenant.EmpresaID{}, "", err
	}
	if !ok {
		return tenant.EmpresaID{}, "", erros.Novo(erros.NaoEncontrado, "OPERACAO.EMPRESA_NAO_ENCONTRADA",
			"Empresa não encontrada: "+e.String())
	}
	return e, razao, nil
}

// idDaEmpresa lê o {empresaId} do caminho (400 COMUM.REQUISICAO_INVALIDA se não for UUID).
func idDaEmpresa(r *http.Request) (tenant.EmpresaID, error) {
	valor := r.PathValue("empresaId")
	id, err := uuid.Parse(valor)
	if err != nil || id == uuid.Nil {
		return tenant.EmpresaID{}, errIDInvalido("empresaId", valor)
	}
	return tenant.ParaOperador(id), nil
}

// consultarLia: GET /operacao/empresas/{empresaId}/lia — o saldo da Lia da empresa e os pacotes, do mais novo ao
// mais antigo.
func (m *Modulo) consultarLia(w http.ResponseWriter, r *http.Request) error {
	e, razao, err := m.empresaDoCaminho(r)
	if err != nil {
		return err
	}
	ctx := r.Context()
	lista, err := m.pacotes(ctx, e)
	if err != nil {
		return err
	}
	hoje := m.hoje()
	s, err := m.saldo(ctx, e, hoje, append([]pacote{}, lista...))
	if err != nil {
		return err
	}
	resposta := liaDaEmpresa{EmpresaID: e.String(), RazaoSocial: razao, Saldo: s, Pacotes: []pacoteResposta{}}
	for _, p := range lista {
		resposta.Pacotes = append(resposta.Pacotes, pacoteDe(p, hoje.Format(formatoDeDia)))
	}
	return web.JSON(w, http.StatusOK, resposta)
}

// lancarPacote: POST /operacao/empresas/{empresaId}/lia/pacotes — 201 com o pacote. Sem validade, vale 12 meses;
// cortesia não tem valor. Regra quebrada: 422 COGNITIVO.PACOTE_INVALIDO.
func (m *Modulo) lancarPacote(w http.ResponseWriter, r *http.Request) error {
	if _, err := idDaEmpresa(r); err != nil {
		return err
	}
	corpo, err := lerPedidoDePacote(r)
	if err != nil {
		return err
	}
	e, _, err := m.empresaDoCaminho(r)
	if err != nil {
		return err
	}
	u, _ := auth.UsuarioDoContexto(r.Context())
	hoje := m.hoje()
	validoAte := maisMeses(hoje, mesesDeValidade)
	if corpo.ValidoAte.presente {
		validoAte = corpo.ValidoAte.t
	}
	var valor *Dinheiro
	if corpo.Valor.presente {
		v, err := corpo.Valor.exato()
		if err != nil {
			return err
		}
		valor = &v
	}
	cortesia := corpo.Cortesia != nil && *corpo.Cortesia
	p, err := novoPacote(*corpo.Quantidade, validoAte, valor, cortesia, corpo.Observacao, hoje)
	if err != nil {
		return err
	}
	p.ID = uuid.NewString()
	p.LancadoPor = u.ID.String()
	p.CriadoEm = m.relogio.Agora().UnixMilli()
	if err := m.salvarPacote(r.Context(), e, p); err != nil {
		return err
	}
	return web.JSON(w, http.StatusCreated, pacoteDe(p, hoje.Format(formatoDeDia)))
}

// novoPacote aplica as regras do Pacote.novo do Java: 1 a 100 mil pedidos, validade a partir de hoje, valor não
// negativo, observação de até 300 caracteres (em branco = nenhuma).
func novoPacote(quantidade int, validoAte time.Time, valor *Dinheiro, cortesia bool, observacao *string,
	hoje time.Time) (pacote, error) {
	if quantidade < 1 || quantidade > quantidadeMaximaDoPacote {
		return pacote{}, regra("PACOTE_INVALIDO", "A quantidade de pedidos do pacote vai de 1 a "+
			strconv.Itoa(quantidadeMaximaDoPacote)+".")
	}
	if validoAte.Before(hoje) {
		return pacote{}, regra("PACOTE_INVALIDO", "A validade do pacote não pode ser antes de hoje.")
	}
	if valor != nil && *valor < 0 {
		return pacote{}, regra("PACOTE_INVALIDO", "O valor do pacote não pode ser negativo.")
	}
	var obs *string
	if observacao != nil && strings.TrimSpace(*observacao) != "" {
		t := strings.TrimSpace(*observacao)
		if tamanhoJava(t) > observacaoMaximaDoPacote {
			return pacote{}, regra("PACOTE_INVALIDO", "A observação do pacote tem no máximo "+
				strconv.Itoa(observacaoMaximaDoPacote)+" caracteres.")
		}
		obs = &t
	}
	p := pacote{Quantidade: quantidade, Restante: quantidade, ValidoAte: validoAte.Format(formatoDeDia),
		Cortesia: cortesia, Observacao: obs}
	if valor != nil && !cortesia {
		c := int64(*valor)
		p.Valor = &c
	}
	return p, nil
}
