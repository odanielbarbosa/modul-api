package web

import (
	"errors"
	"reflect"
	"strings"

	"github.com/go-playground/validator/v10"

	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
)

// CamposInvalidos é o erro de validação de um corpo: vira 400 COMUM.DADOS_INVALIDOS com a lista dos campos.
type CamposInvalidos struct {
	Campos []erros.CampoInvalido
}

func (c *CamposInvalidos) Error() string {
	partes := make([]string, 0, len(c.Campos))
	for _, campo := range c.Campos {
		partes = append(partes, campo.Campo+": "+campo.Mensagem)
	}
	return strings.Join(partes, "; ")
}

var validador = novoValidador()

func novoValidador() *validator.Validate {
	v := validator.New(validator.WithRequiredStructEnabled())
	// naovazio é o @NotBlank do Java: texto com algo além de espaços.
	_ = v.RegisterValidation("naovazio", func(f validator.FieldLevel) bool {
		return strings.TrimSpace(f.Field().String()) != ""
	})
	// O nome do campo na resposta é o do JSON, como no Java.
	v.RegisterTagNameFunc(func(f reflect.StructField) string {
		nome, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if nome == "-" {
			return ""
		}
		if nome == "" {
			return f.Name
		}
		return nome
	})
	return v
}

// Validar confere as tags "validate" de uma struct.
func Validar(destino any) error {
	err := validador.Struct(destino)
	if err == nil {
		return nil
	}
	var lista validator.ValidationErrors
	if !errors.As(err, &lista) {
		var tipoInvalido *validator.InvalidValidationError
		if errors.As(err, &tipoInvalido) {
			return nil // não é struct: nada a validar
		}
		return err
	}
	invalidos := &CamposInvalidos{}
	tipo := reflect.TypeOf(destino)
	for _, f := range lista {
		texto := mensagemDoCampo(tipo, f)
		if texto == "" {
			texto = mensagem(f)
		}
		invalidos.Campos = append(invalidos.Campos, erros.CampoInvalido{Campo: caminhoDoCampo(f), Mensagem: texto})
	}
	return invalidos
}

// mensagemDoCampo lê a mensagem própria do campo, como a do Java em @NotBlank(message = "..."), na tag "msg":
//
//	`msg:"required:e-mail é obrigatório|min,max:senha deve ter de 8 a 72 caracteres"`
//
// Vazio quando o campo não declara mensagem para a regra que falhou.
func mensagemDoCampo(tipo reflect.Type, f validator.FieldError) string {
	for tipo != nil && tipo.Kind() == reflect.Pointer {
		tipo = tipo.Elem()
	}
	partes := strings.Split(f.StructNamespace(), ".")
	var campo reflect.StructField
	for _, nome := range partes[1:] {
		nome, _, _ = strings.Cut(nome, "[")
		if tipo == nil || tipo.Kind() != reflect.Struct {
			return ""
		}
		var ok bool
		if campo, ok = tipo.FieldByName(nome); !ok {
			return ""
		}
		tipo = campo.Type
		for tipo.Kind() == reflect.Pointer || tipo.Kind() == reflect.Slice {
			tipo = tipo.Elem()
		}
	}
	for _, regra := range strings.Split(campo.Tag.Get("msg"), "|") {
		tags, texto, ok := strings.Cut(regra, ":")
		if !ok {
			continue
		}
		for _, tag := range strings.Split(tags, ",") {
			if strings.TrimSpace(tag) == f.Tag() {
				return texto
			}
		}
	}
	return ""
}

// caminhoDoCampo tira o nome da struct de fora: "Pedido.itens[0].nome" → "itens[0].nome".
func caminhoDoCampo(f validator.FieldError) string {
	_, resto, ok := strings.Cut(f.Namespace(), ".")
	if !ok {
		return f.Field()
	}
	return resto
}

// mensagem traduz a regra para as mensagens do Bean Validation em português, as que o front já mostra hoje.
func mensagem(f validator.FieldError) string {
	switch f.Tag() {
	case "naovazio":
		return "não deve estar em branco"
	case "required":
		if f.Kind() == reflect.String {
			return "não deve estar em branco"
		}
		return "não deve ser nulo"
	case "email":
		return "deve ser um endereço de e-mail bem formado"
	case "max":
		if f.Kind() == reflect.String || f.Kind() == reflect.Slice {
			return "tamanho deve ser entre 0 e " + f.Param()
		}
		return "deve ser menor que ou igual à " + f.Param()
	case "min":
		if f.Kind() == reflect.String || f.Kind() == reflect.Slice {
			return "tamanho deve ser maior que ou igual a " + f.Param()
		}
		return "deve ser maior que ou igual à " + f.Param()
	case "gt":
		return "deve ser maior que " + f.Param()
	case "gte":
		return "deve ser maior que ou igual à " + f.Param()
	case "uuid", "uuid4":
		return "deve ser um UUID"
	case "oneof":
		return "deve ser um destes valores: " + strings.ReplaceAll(f.Param(), " ", ", ")
	}
	return "valor inválido"
}
