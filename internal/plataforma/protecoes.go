package plataforma

import (
	"context"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
)

// Proteções de quem gerencia usuários:
//
//   - a senha, o e-mail e o usuário (login) valem em TODAS as empresas da pessoa: quem os troca pode entrar como ela em
//     qualquer uma. Por isso só mudam pela empresa de origem e por quem está à altura da pessoa também nas outras;
//   - a empresa nunca fica sem ninguém ativo que possa gerenciar usuários (senão, só o operador a destranca).

var (
	errLoginDeOutraEmpresa = errAcessoNegado("CONTA_DE_OUTRA_EMPRESA",
		"Esta pessoa veio de outra empresa: a senha e o e-mail dela só podem ser alterados na empresa de origem.")
	errLoginComAcessosEmOutraEmpresa = errAcessoNegado("CONTA_COM_MAIS_ACESSOS_EM_OUTRA_EMPRESA",
		"Esta pessoa tem, em outra empresa da conta, acessos que você não possui lá. Peça a quem administra a empresa "+
			"titular da conta para alterar a senha ou o e-mail dela.")
	errInativarASiMesmo = errDadosInvalidos("INATIVAR_A_SI_MESMO",
		"Você não pode inativar o seu próprio usuário. Peça a outro administrador.")
	errEmpresaSemAdministrador = errDadosInvalidos("EMPRESA_SEM_ADMINISTRADOR",
		"Esta é a única pessoa ativa que pode gerenciar os usuários da empresa. Dê o acesso de editar usuários a outra "+
			"pessoa antes.")
)

// acessosNoutraEmpresa são os acessos da pessoa e de quem pede numa mesma empresa da conta, que não é a do token.
type acessosNoutraEmpresa struct {
	daPessoa, deQuemPede []string
}

// temMaisAcessosEmOutra diz se, em alguma das outras empresas, a pessoa tem um acesso que quem pede não tem lá.
func temMaisAcessosEmOutra(outras []acessosNoutraEmpresa) bool {
	for _, o := range outras {
		quem := chamador{acessos: map[string]bool{}}
		for _, a := range o.deQuemPede {
			quem.acessos[a] = true
		}
		for _, a := range o.daPessoa {
			if !catalogo.Retirado(a) && !quem.tem(a) {
				return true
			}
		}
	}
	return false
}

// exigirPodeMudarOLogin confere, além do exigirPodeGerenciar, quem troca a senha, o e-mail ou o usuário de alguém:
// nunca pela empresa em que a pessoa entrou por um vínculo (403 CONTA_DE_OUTRA_EMPRESA; nem a própria pessoa: ela usa o
// perfil); na de origem, se a pessoa tem noutra empresa da conta acessos que quem pede não tem lá, só quem administra
// a titular (403 CONTA_COM_MAIS_ACESSOS_EM_OUTRA_EMPRESA). O operador da plataforma pode sempre.
func (m *Modulo) exigirPodeMudarOLogin(ctx context.Context, ch chamador, alvo Usuario) error {
	if ch.operador() {
		return nil
	}
	if alvo.DeOutraEmpresa() {
		return errLoginDeOutraEmpresa
	}
	if alvo.ID == ch.id || len(alvo.OutrasEmpresas) == 0 {
		return nil
	}
	quem, existe, err := m.usuarios.buscar(ctx, ch.id)
	if err != nil {
		return err
	}
	var outras []acessosNoutraEmpresa
	for _, e := range empresasDaPessoa(alvo)[1:] {
		pessoa, membro, err := m.usuarios.naEmpresa(ctx, alvo, e)
		if err != nil {
			return err
		}
		if !membro {
			continue
		}
		// O vínculo inativo também conta: reativado, a senha e o e-mail trocados valem nele.
		o := acessosNoutraEmpresa{daPessoa: pessoa.Acessos}
		if existe {
			deQuem, membro, err := m.usuarios.naEmpresa(ctx, quem, e)
			if err != nil {
				return err
			}
			if membro && deQuem.Ativo() {
				o.deQuemPede = deQuem.Acessos
			}
		}
		outras = append(outras, o)
	}
	if !temMaisAcessosEmOutra(outras) {
		return nil
	}
	if existe {
		titular, _, err := m.conta(ctx, ch.empresa)
		if err != nil {
			return err
		}
		naTitular, membro, err := m.usuarios.naEmpresa(ctx, quem, titular.ID)
		if err != nil {
			return err
		}
		if membro && administra(naTitular) {
			return nil
		}
	}
	return errLoginComAcessosEmOutraEmpresa
}

// gerenciaUsuarios diz se a pessoa, nesta empresa, pode entrar e gerenciar os usuários (o "administrador ativo" de
// administradoresPorEmpresa). Quem veio de outra empresa e está inativo na de origem não entra em nenhuma.
func gerenciaUsuarios(u Usuario) bool {
	return u.Ativo() && (u.origem == nil || u.origem.Situacao == UsuarioAtivo) && contem(u.Acessos, acessoUsuariosEditar)
}

// outroQueGerencia acha, entre os usuários da empresa, alguém que a gerencie além da pessoa menos.
func outroQueGerencia(usuarios []Usuario, menos string) (Usuario, bool) {
	i := slices.IndexFunc(usuarios, func(u Usuario) bool { return u.ID != menos && gerenciaUsuarios(u) })
	if i < 0 {
		return Usuario{}, false
	}
	return usuarios[i], true
}

// garantirQuemGerencie: a mudança (depois nil = o vínculo removido) não pode tirar da empresa a última pessoa que
// gerencia os usuários (422 EMPRESA_SEM_ADMINISTRADOR). Devolve a conferência para a mesma transação: o outro
// administrador continua como foi lido. Assim, dois que se inativam ao mesmo tempo não passam os dois. O operador da
// plataforma (que sabe destrancar a empresa) não é barrado.
func (m *Modulo) garantirQuemGerencie(ctx context.Context, ch chamador, antes Usuario, depois *Usuario) ([]types.TransactWriteItem, error) {
	if ch.operador() || !gerenciaUsuarios(antes) || (depois != nil && gerenciaUsuarios(*depois)) {
		return nil, nil
	}
	usuarios, err := m.usuarios.daEmpresa(ctx, idDaEmpresa(antes.EmpresaID))
	if err != nil {
		return nil, err
	}
	outro, ok := outroQueGerencia(usuarios, antes.ID)
	if !ok {
		return nil, errEmpresaSemAdministrador
	}
	return []types.TransactWriteItem{{ConditionCheck: &types.ConditionCheck{
		TableName: aws.String(m.tabela), Key: chaveDoUsuario(outro.ID), ConditionExpression: aws.String("versao = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":v": numero(outro.Versao)},
	}}}, nil
}

// conferenciaRecusada diz se a transação caiu na conferência de um item que ela não grava (o outro administrador
// mudou no meio).
func conferenciaRecusada(err error, itens []types.TransactWriteItem) bool {
	i := indiceRecusado(err)
	return i >= 0 && i < len(itens) && itens[i].ConditionCheck != nil
}
