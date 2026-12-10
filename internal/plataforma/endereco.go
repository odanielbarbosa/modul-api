package plataforma

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Endereco da empresa (opcional). Vai para o Asaas no cliente e no checkout da assinatura, que pede endereço completo.
type Endereco struct {
	Cep         string `dynamodbav:"cep" json:"cep"`
	Logradouro  string `dynamodbav:"logradouro" json:"logradouro"`
	Numero      string `dynamodbav:"numero" json:"numero"`
	Complemento string `dynamodbav:"complemento,omitempty" json:"complemento"`
	Bairro      string `dynamodbav:"bairro" json:"bairro"`
	Cidade      string `dynamodbav:"cidade" json:"cidade"`
	Uf          string `dynamodbav:"uf" json:"uf"`
}

var (
	soDigitos = regexp.MustCompile(`\D`)
	ufs       = map[string]bool{"AC": true, "AL": true, "AP": true, "AM": true, "BA": true, "CE": true, "DF": true,
		"ES": true, "GO": true, "MA": true, "MT": true, "MS": true, "MG": true, "PA": true, "PB": true, "PR": true,
		"PE": true, "PI": true, "RJ": true, "RN": true, "RS": true, "RO": true, "RR": true, "SC": true, "SP": true,
		"SE": true, "TO": true}
)

// errDadosDaEmpresa é o 400 de validação com o campo (o front põe a mensagem no campo).
func errDadosDaEmpresa(campo, mensagem string) error {
	return &web.CamposInvalidos{Campos: []erros.CampoInvalido{{Campo: campo, Mensagem: mensagem}}}
}

// normalizarTelefone deixa só os dígitos (DDD + número, 10 ou 11; o +55 sai). Vazio = sem telefone.
func normalizarTelefone(s string) (string, error) {
	d := soDigitos.ReplaceAllString(s, "")
	if (len(d) == 12 || len(d) == 13) && strings.HasPrefix(d, "55") {
		d = d[2:] // +55 do Brasil
	}
	if d == "" {
		return "", nil
	}
	if len(d) != 10 && len(d) != 11 {
		return "", errDadosDaEmpresa("telefone", "informe DDD e número (10 ou 11 dígitos)")
	}
	return d, nil
}

// normalizarCep deixa só os 8 dígitos.
func normalizarCep(s string) (string, error) {
	d := soDigitos.ReplaceAllString(s, "")
	if len(d) != 8 {
		return "", errDadosDaEmpresa("endereco.cep", "o CEP tem 8 dígitos")
	}
	return d, nil
}

// normalizarEndereco apara os campos; tudo vazio = sem endereço (nil). Preenchido, pede CEP, logradouro, número,
// bairro, cidade e UF (o complemento é opcional).
func normalizarEndereco(p Endereco) (*Endereco, error) {
	e := Endereco{Cep: strings.TrimSpace(p.Cep), Logradouro: strings.TrimSpace(p.Logradouro),
		Numero: strings.TrimSpace(p.Numero), Complemento: strings.TrimSpace(p.Complemento),
		Bairro: strings.TrimSpace(p.Bairro), Cidade: strings.TrimSpace(p.Cidade),
		Uf: strings.ToUpper(strings.TrimSpace(p.Uf))}
	if e == (Endereco{}) {
		return nil, nil
	}
	cep, err := normalizarCep(e.Cep)
	if err != nil {
		return nil, err
	}
	e.Cep = cep
	for campo, valor := range map[string]string{"logradouro": e.Logradouro, "numero": e.Numero,
		"bairro": e.Bairro, "cidade": e.Cidade} {
		if valor == "" {
			return nil, errDadosDaEmpresa("endereco."+campo, campo+" é obrigatório no endereço")
		}
	}
	if !ufs[e.Uf] {
		return nil, errDadosDaEmpresa("endereco.uf", "UF inválida")
	}
	return &e, nil
}

// respostaDoCep é o endereço de um CEP (GET /cep/{cep}), para completar o formulário.
type respostaDoCep struct {
	Cep        string `json:"cep"`
	Logradouro string `json:"logradouro"`
	Bairro     string `json:"bairro"`
	Cidade     string `json:"cidade"`
	Uf         string `json:"uf"`
}

var (
	errCepNaoEncontrado = erros.Novo(erros.NaoEncontrado, "PLATAFORMA.CEP_NAO_ENCONTRADO", "CEP não encontrado.")
	errCepIndisponivel  = erros.Novo(erros.Indisponivel, "PLATAFORMA.CEP_INDISPONIVEL",
		"A busca de CEP está fora do ar. Preencha o endereço à mão.")
	clienteDoCep = &http.Client{Timeout: 5 * time.Second}
)

// buscarCep consulta o ViaCEP (o front não chama fora da própria origem: a CSP só deixa a API).
func (m *Modulo) buscarCep(w http.ResponseWriter, r *http.Request) error {
	cep, err := normalizarCep(r.PathValue("cep"))
	if err != nil {
		return err
	}
	base := m.cfg.URLDoCep
	if base == "" {
		base = "https://viacep.com.br/ws"
	}
	// o host é o da configuração e o cep, só os 8 dígitos (normalizarCep): nada do pedido escolhe o destino
	url := strings.TrimRight(base, "/") + "/" + cep + "/json/"
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, url, nil) //nolint:gosec // G704: ver acima
	if err != nil {
		return err
	}
	resp, err := clienteDoCep.Do(req) //nolint:gosec // G704: destino fixo (ver acima)
	if err != nil {
		slog.WarnContext(r.Context(), "viacep fora do alcance", "erro", err)
		return errCepIndisponivel
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusBadRequest {
		return errCepNaoEncontrado
	}
	if resp.StatusCode != http.StatusOK {
		slog.WarnContext(r.Context(), "viacep falhou", "status", resp.StatusCode)
		return errCepIndisponivel
	}
	var v struct {
		Erro       any    `json:"erro"`
		Logradouro string `json:"logradouro"`
		Bairro     string `json:"bairro"`
		Localidade string `json:"localidade"`
		Uf         string `json:"uf"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&v); err != nil {
		return errCepIndisponivel
	}
	if v.Erro != nil && v.Erro != false && v.Erro != "false" {
		return errCepNaoEncontrado
	}
	return web.JSON(w, http.StatusOK, respostaDoCep{Cep: cep, Logradouro: v.Logradouro, Bairro: v.Bairro,
		Cidade: v.Localidade, Uf: v.Uf})
}
