package financeiro

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// lerCorpo lê o JSON e valida como o @Valid do Java: as tags "validate" e as regras que as tags não cobrem (os
// valores monetários), todas juntas num 400 COMUM.DADOS_INVALIDOS. Corpo vazio com opcional = destino zerado.
func lerCorpo(r *http.Request, destino any, opcional bool, manuais func() []erros.CampoInvalido) error {
	corpo := http.MaxBytesReader(nil, r.Body, web.MaximoDoCorpo)
	if err := json.NewDecoder(corpo).Decode(destino); err != nil {
		var grande *http.MaxBytesError
		switch {
		case errors.As(err, &grande):
			return erros.Novo(erros.RequisicaoInvalida, "COMUM.CORPO_GRANDE_DEMAIS", "O corpo da requisição é grande demais.")
		case errors.Is(err, io.EOF) && opcional:
			return nil
		case errors.Is(err, io.EOF):
			return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "O corpo da requisição está vazio.")
		}
		return erros.Novo(erros.RequisicaoInvalida, "COMUM.REQUISICAO_INVALIDA", "O corpo da requisição não é um JSON válido.")
	}
	var campos []erros.CampoInvalido
	if err := web.Validar(destino); err != nil {
		var invalidos *web.CamposInvalidos
		if !errors.As(err, &invalidos) {
			return err
		}
		campos = invalidos.Campos
	}
	if manuais != nil {
		campos = append(campos, manuais()...)
	}
	if len(campos) > 0 {
		return &web.CamposInvalidos{Campos: campos}
	}
	return nil
}

// regrasDoValor são o @NotNull, o @Positive e o @PositiveOrZero de um BigDecimal.
type regrasDoValor struct {
	campo                   string
	obrigatorio, positivo   bool
	naoNegativo             bool
	msgNulo, msgSinal       string
	permiteAusenteSemRegras bool
}

func (rv regrasDoValor) conferir(v valorInformado) []erros.CampoInvalido {
	switch {
	case !v.presente && rv.obrigatorio:
		return []erros.CampoInvalido{{Campo: rv.campo, Mensagem: rv.msgNulo}}
	case !v.presente:
		return nil
	case rv.positivo && v.sinal <= 0, rv.naoNegativo && v.sinal < 0:
		return []erros.CampoInvalido{{Campo: rv.campo, Mensagem: rv.msgSinal}}
	}
	return nil
}

// valorGrande recusa o que não cabe no NUMERIC(15,2).
func valorGrande(v valorInformado) error {
	if v.grande {
		return regra("VALOR_INVALIDO", "Valor muito alto.")
	}
	return nil
}
