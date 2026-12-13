package plataforma

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
)

// Trilha de auditoria das entidades que o Java auditava neste módulo (a captura automática do Hibernate,
// AuditoriaDeEntidades): a empresa (schema empresa, tabela empresa; a empresa do registro é o próprio id) e o usuário
// (schema identidadeacesso, tabela usuario; o operador da plataforma não tem empresa e não gera registro). Convites,
// pedidos de acesso, sessões e links de senha/confirmação não eram auditados.
//
// Os campos são as propriedades das entidades JPA do Java (EmpresaEntity, UsuarioEntity), com os valores como o
// listener gravava: enum pelo nome, Instant pelo toString, acessos em CSV. O que não era propriedade da entidade não
// entra: a geração das sessões e os links vigentes (no Java, outras tabelas), o último acesso (só leitura no
// mapeamento, gravado por UPDATE direto) e o pedido de exclusão (gravado por SQL direto).
const (
	moduloDaEmpresa = "empresa"
	entidadeEmpresa = "empresa"
	moduloDoUsuario = "identidadeacesso"
	entidadeUsuario = "usuario"
)

// instanteDoJava é o Instant.toString do Java (2026-12-07T12:00:00Z, com milissegundos se houver); zero = nulo.
func instanteDoJava(ms int64) any {
	if ms == 0 {
		return nil
	}
	t := time.UnixMilli(ms).UTC()
	if ms%1000 == 0 {
		return t.Format("2006-01-02T15:04:05Z")
	}
	return t.Format("2006-01-02T15:04:05.000Z")
}

// textoOuNulo: texto vazio é coluna nula no Java.
func textoOuNulo(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// camposDaEmpresa são as propriedades auditadas da EmpresaEntity (nil = a empresa não existe).
func camposDaEmpresa(e *Empresa) map[string]any {
	if e == nil {
		return nil
	}
	return map[string]any{
		"razaoSocial":     e.RazaoSocial,
		"nomeFantasia":    textoOuNulo(e.NomeFantasia),
		"cnpj":            textoOuNulo(e.Cnpj),
		"telefone":        textoOuNulo(e.Telefone),
		"endereco":        enderecoAuditado(e.Endereco),
		"dominio":         e.Dominio,
		"situacao":        e.Situacao,
		"termosVersao":    textoOuNulo(e.TermosVersao),
		"termosAceitosEm": instanteDoJava(e.TermosAceitosEm),
		// multiempresa (não existiam no Java): a titular da conta, as secundárias e as empresas extras liberadas.
		"titularId":      textoOuNulo(e.TitularID),
		"secundarias":    textoOuNulo(strings.Join(slices.Sorted(slices.Values(e.Secundarias)), ",")),
		"empresasExtras": numeroOuNulo(e.EmpresasExtras),
	}
}

// numeroOuNulo: zero é nulo (campo que não existia).
func numeroOuNulo(n int) any {
	if n == 0 {
		return nil
	}
	return n
}

// camposDoUsuario são as propriedades auditadas da UsuarioEntity (nil = o usuário não existe). senhaHash sai
// "[omitido]" (auditoriaapi.Proteger) e o e-mail, mascarado.
func camposDoUsuario(u *Usuario) map[string]any {
	if u == nil {
		return nil
	}
	return map[string]any{
		"tipo":                   u.Tipo,
		"nome":                   u.Nome,
		"email":                  u.Email,
		"senhaHash":              u.SenhaHash,
		"acessos":                strings.Join(u.Acessos, ","),
		"situacao":               u.Situacao,
		"senhaProvisoria":        u.SenhaProvisoria,
		"primeiroAcessoPendente": u.PrimeiroAcessoPendente,
		"emailConfirmadoEm":      instanteDoJava(u.EmailConfirmadoEm),
	}
}

// acaoDe: sem antes = criou; sem depois = excluiu; os dois = alterou.
func acaoDe(temAntes, temDepois bool) auditoriaapi.Acao {
	switch {
	case !temAntes:
		return auditoriaapi.Criou
	case !temDepois:
		return auditoriaapi.Excluiu
	}
	return auditoriaapi.Alterou
}

// registroDaEmpresa é o registro de uma mudança na empresa (antes nil = criada; depois nil = excluída).
func (m *Modulo) registroDaEmpresa(ctx context.Context, antes, depois *Empresa) auditoriaapi.Registro {
	e := depois
	if e == nil {
		e = antes
	}
	return auditoriaapi.DoRequest(ctx, idDaEmpresa(e.ID), m.relogio.Agora(), moduloDaEmpresa, entidadeEmpresa, e.ID,
		acaoDe(antes != nil, depois != nil), auditoriaapi.Diferenca(camposDaEmpresa(antes), camposDaEmpresa(depois)))
}

// registroDoUsuario é o registro de uma mudança no usuário (antes nil = criado; depois nil = excluído). Do operador
// sai sem empresa, e a trilha o pula.
func (m *Modulo) registroDoUsuario(ctx context.Context, antes, depois *Usuario) auditoriaapi.Registro {
	u := depois
	if u == nil {
		u = antes
	}
	return auditoriaapi.DoRequest(ctx, u.Empresa(), m.relogio.Agora(), moduloDoUsuario, entidadeUsuario, u.ID,
		acaoDe(antes != nil, depois != nil), auditoriaapi.Diferenca(camposDoUsuario(antes), camposDoUsuario(depois)))
}

// itensDaTrilha são os itens dos registros para a transação da mudança. Vão sempre no FIM da transação: quem lê a
// posição do item recusado (indiceRecusado) conta só os itens de antes.
func (m *Modulo) itensDaTrilha(registros ...auditoriaapi.Registro) ([]types.TransactWriteItem, error) {
	return m.trilha.Itens(registros...)
}

// enderecoAuditado é o endereço como texto (nil = sem endereço).
func enderecoAuditado(e *Endereco) any {
	if e == nil {
		return nil
	}
	return e.Logradouro + ", " + e.Numero + " " + e.Complemento + " - " + e.Bairro + ", " + e.Cidade + "/" + e.Uf +
		" - CEP " + e.Cep
}
