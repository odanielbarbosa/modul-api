package contratos

import (
	"context"

	auditoriaapi "github.com/odanielbarbosa/modul-api/internal/auditoria/api"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
)

// Trilha de auditoria (a captura automática do Java, AuditoriaDeEntidades): toda gravação de contrato, alteração e
// anexo põe o registro na MESMA transação, com o schema do Java (contratos) como módulo e a tabela como entidade.
// Os campos têm os nomes das propriedades das entidades do Java (ContratoEntity, AlteracaoEntity, AnexoEntity).
const moduloNaTrilha = "contratos"

// Entidades (as tabelas do Java).
const (
	entidadeContrato  = "contrato"
	entidadeAlteracao = "alteracao"
	entidadeAnexo     = "anexo"
)

// auditar põe na transação o registro da mudança de uma entidade (sem usuário fora de requisição: a rotina).
func (m *Modulo) auditar(ctx context.Context, t *transacao, e tenant.EmpresaID, entidade, id string,
	acao auditoriaapi.Acao, alteracoes map[string]auditoriaapi.Alteracao) error {
	itens, err := m.trilha.Itens(auditoriaapi.DoRequest(ctx, e, m.agora(), moduloNaTrilha, entidade, id, acao,
		alteracoes))
	if err != nil {
		return err
	}
	t.auditoria = append(t.auditoria, itens...)
	return nil
}

// opcional: vazio é nulo (a coluna nula do Java).
func opcional(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// naTrilha é o contrato como a ContratoEntity do Java (sem os campos de controle, que a trilha ignora).
func (c Contrato) naTrilha() map[string]any {
	var meses any
	if c.MesesDeRenovacao != 0 {
		meses = c.MesesDeRenovacao
	}
	var valor any
	if c.Valor != nil {
		valor = *c.Valor
	}
	var inicioDoAviso any
	if c.DataFim != "" && c.DiasDeAviso != 0 {
		inicioDoAviso = c.fim().MaisDias(-c.DiasDeAviso).String()
	}
	return map[string]any{
		"numero": c.Numero, "tipo": c.Tipo, "titulo": c.Titulo, "parteNome": c.ParteNome,
		"parteDocumento": opcional(c.ParteDocumento), "parteEmail": opcional(c.ParteEmail), "valor": valor,
		"periodicidade": opcional(c.Periodicidade), "dataInicio": opcional(c.DataInicio),
		"dataFim": opcional(c.DataFim), "renovacaoAutomatica": c.RenovacaoAutomatica, "mesesDeRenovacao": meses,
		"indiceDeReajuste": c.IndiceDeReajuste, "diasDeAviso": c.DiasDeAviso, "inicioDoAviso": inicioDoAviso,
		"emailDeAviso": opcional(c.EmailDeAviso), "observacoes": opcional(c.Observacoes),
		"encerradoEm": opcional(c.EncerradoEm), "motivoDoEncerramento": opcional(c.MotivoEncerramento),
		"avisoEnviadoParaFim": opcional(c.AvisoEnviadoParaFim), "ultimoReajusteEm": opcional(c.UltimoReajusteEm),
		"avisoReajusteEnviadoPara": opcional(c.AvisoDeReajusteEnviadoPara), "centroDeCustoId": opcional(c.CentroDeCustoID),
		"comoCobra": opcional(c.ComoCobra), "retencao": percentualOuNulo(c.Retencao),
	}
}

// naTrilha é a alteração do histórico como a AlteracaoEntity do Java.
func (a Alteracao) naTrilha() map[string]any {
	var anterior, novo, percentual any
	if a.ValorAnterior != nil {
		anterior = *a.ValorAnterior
	}
	if a.ValorNovo != nil {
		novo = *a.ValorNovo
	}
	if a.Percentual != nil {
		percentual = *a.Percentual
	}
	return map[string]any{
		"contratoId": a.ContratoID, "tipo": a.Tipo, "data": opcional(a.Data), "descricao": a.Descricao,
		"valorAnterior": anterior, "valorNovo": novo, "fimAnterior": opcional(a.FimAnterior),
		"fimNovo": opcional(a.FimNovo), "percentual": percentual, "usuarioId": opcional(a.UsuarioID),
		"usuarioNome": opcional(a.UsuarioNome),
	}
}

// naTrilha é o anexo como a AnexoEntity do Java.
func (a Anexo) naTrilha() map[string]any {
	return map[string]any{
		"contratoId": a.ContratoID, "nomeArquivo": a.NomeArquivo, "tamanho": a.Tamanho, "sha256": a.Sha256,
	}
}

// percentualOuNulo: zero é nulo (a coluna que não foi informada).
func percentualOuNulo(p Percentual) any {
	if p == 0 {
		return nil
	}
	return p
}
