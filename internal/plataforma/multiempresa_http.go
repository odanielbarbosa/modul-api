package plataforma

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/catalogo"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/erros"
	"github.com/odanielbarbosa/modul-api/internal/comum/web"
)

// Rotas do multiempresa (ver multiempresa.go). A empresa sempre vem do token: trocar de empresa emite um token novo
// (POST /auth/trocar-empresa) depois de conferir o vínculo; nenhuma rota de negócio aceita a empresa por parâmetro.
func (m *Modulo) rotasDeMultiempresa(rt *web.Roteador) {
	rt.Handle("GET /minhas-empresas", auth.ExigirEmpresa(web.Handler(m.minhasEmpresas)))
	rt.Handle("POST /minhas-empresas", auth.ExigirEmpresa(web.Handler(m.criarEmpresaDaConta)))
	rt.Handle("GET /minhas-empresas/{id}/logo", auth.ExigirEmpresa(web.Handler(m.logoDeMinhaEmpresa)))
	rt.Handle("POST /auth/trocar-empresa", auth.ExigirEmpresa(web.Handler(m.trocarEmpresa)))
	editar := auth.ExigirAcesso(acessoUsuariosEditar)
	rt.Handle("GET /usuarios/da-conta", editar(web.Handler(m.pessoasDaConta)))
	rt.Handle("POST /usuarios/{id}/vinculo", editar(web.Handler(m.criarVinculo)))
	rt.Handle("DELETE /usuarios/{id}/vinculo", editar(web.Handler(m.excluirVinculo)))
	rt.Handle("PUT /empresas/{id}/empresas-extras", auth.ExigirAcesso(acessoEmpresasEditar)(web.Handler(m.alterarEmpresasExtras)))
}

// Papéis da pessoa numa empresa, no seletor: quem tem MINHA_EMPRESA_EDITAR administra.
const (
	papelAdministrador = "ADMINISTRADOR"
	papelMembro        = "MEMBRO"
)

var (
	errEmpresaNaoVinculada = erros.Novo(erros.NaoEncontrado, "IDENTIDADE_ACESSO.EMPRESA_NAO_VINCULADA",
		"Você não tem acesso a esta empresa.")
	errCriarEmpresaNegado = erros.Novo(erros.AcessoNegado, "EMPRESA.CRIAR_EMPRESA_ACESSO_NEGADO",
		"Só quem administra a empresa titular da conta pode adicionar empresas.")
	errNaoETitular = erros.Novo(erros.RegraDeNegocio, "EMPRESA.NAO_E_TITULAR",
		"As empresas extras ficam na empresa titular da conta.")
	errJaEMembro = erros.Novo(erros.Conflito, "IDENTIDADE_ACESSO.JA_E_MEMBRO",
		"Esta pessoa já tem acesso a esta empresa.")
	errVinculoDeOrigem = errDadosInvalidos("VINCULO_DE_ORIGEM",
		"Esta pessoa é desta empresa: para tirar o acesso, inative o usuário.")
	errProprioVinculo = errDadosInvalidos("REMOVER_O_PROPRIO_VINCULO",
		"Você não pode tirar o seu próprio acesso a esta empresa.")
)

// nomeDeExibicao da empresa no seletor: o nome fantasia ou, sem ele, a razão social.
func nomeNoSeletor(e Empresa) string {
	if strings.TrimSpace(e.NomeFantasia) != "" {
		return e.NomeFantasia
	}
	return e.RazaoSocial
}

type minhaEmpresa struct {
	ID           string  `json:"id"`
	Nome         string  `json:"nome"`
	RazaoSocial  string  `json:"razaoSocial"`
	NomeFantasia *string `json:"nomeFantasia"`
	// LogoAtualizadoEm: null = sem logo; com logo, GET /minhas-empresas/{id}/logo?v=<este instante>.
	LogoAtualizadoEm *time.Time `json:"logoAtualizadoEm"`
	// Papel: ADMINISTRADOR (tem MINHA_EMPRESA_EDITAR) ou MEMBRO.
	Papel   string `json:"papel"`
	Titular bool   `json:"titular"`
	// Atual: a empresa do token.
	Atual bool `json:"atual"`
}

type respostaDeMinhasEmpresas struct {
	Empresas []minhaEmpresa `json:"empresas"`
	// PodeCriar: a pessoa administra a titular da conta (o "Adicionar empresa" aparece para ela).
	PodeCriar bool `json:"podeCriar"`
	// LimiteDeEmpresas: as do plano da titular mais as extras; null = sem limite.
	LimiteDeEmpresas *int `json:"limiteDeEmpresas"`
	// EmpresasNaConta: quantas empresas a conta tem (titular e secundárias).
	EmpresasNaConta int `json:"empresasNaConta"`
	// LimiteAtingido: a conta já tem o limite de empresas (criar outra dá 422 EMPRESA.LIMITE_DE_EMPRESAS).
	LimiteAtingido bool `json:"limiteAtingido"`
}

// administra diz se a visão tem o acesso de administrar a empresa.
func administra(u Usuario) bool {
	return u.Ativo() && contem(u.Acessos, acessoMinhaEmpresaEditar)
}

// minhasEmpresas lista as empresas ativas em que a pessoa é membro (a de origem e os vínculos ativos), para o
// seletor do topo do app, e se ela pode adicionar outra.
func (m *Modulo) minhasEmpresas(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	quem, _ := auth.UsuarioDoContexto(ctx)
	pessoa, existe, err := m.usuarios.buscar(ctx, quem.ID.String())
	if err != nil {
		return err
	}
	if !existe {
		return errUsuarioNaoEncontrado(quem.ID.String())
	}
	empresas, err := m.empresas.buscarVarias(ctx, empresasDaPessoa(pessoa))
	if err != nil {
		return err
	}
	resposta := respostaDeMinhasEmpresas{Empresas: []minhaEmpresa{}}
	for _, e := range empresas {
		atual := e.ID == quem.Empresa.String()
		if e.Situacao != EmpresaAtiva && !atual {
			continue
		}
		visao, membro, err := m.usuarios.naEmpresa(ctx, pessoa, e.ID)
		if err != nil {
			return err
		}
		if !membro || (!visao.Ativo() && !atual) {
			continue
		}
		item := minhaEmpresa{ID: e.ID, Nome: nomeNoSeletor(e), RazaoSocial: e.RazaoSocial, Papel: papelMembro,
			Titular: e.Titular(), Atual: atual}
		if e.NomeFantasia != "" {
			item.NomeFantasia = &e.NomeFantasia
		}
		if e.LogoTipo != "" {
			t := instante(e.LogoAtualizadoEm)
			item.LogoAtualizadoEm = &t
		}
		if administra(visao) {
			item.Papel = papelAdministrador
		}
		resposta.Empresas = append(resposta.Empresas, item)
	}
	titular, todas, err := m.conta(ctx, quem.Empresa.String())
	if err != nil {
		return err
	}
	if titular.ID != "" {
		resposta.EmpresasNaConta = len(todas)
		naTitular, membro, err := m.usuarios.naEmpresa(ctx, pessoa, titular.ID)
		if err != nil {
			return err
		}
		resposta.PodeCriar = membro && administra(naTitular)
		if resposta.LimiteDeEmpresas, err = m.limiteDeEmpresas(ctx, titular); err != nil {
			return err
		}
		resposta.LimiteAtingido = resposta.LimiteDeEmpresas != nil && len(todas) >= *resposta.LimiteDeEmpresas
	}
	return web.JSON(w, http.StatusOK, resposta)
}

type pedidoDeTrocarEmpresa struct {
	EmpresaID string `json:"empresaId" validate:"naovazio" msg:"naovazio:empresaId é obrigatório"`
}

// trocarEmpresa: a pessoa passa a usar outra empresa da conta. Confere o vínculo (404 EMPRESA_NAO_VINCULADA) e a
// empresa ativa (403 EMPRESA_INATIVA), rotaciona a sessão do cookie para a empresa nova (mesma família: o teto de
// 8 h do login continua) e devolve o token dela. O próximo login entra nela.
func (m *Modulo) trocarEmpresa(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	if err := m.consumir(ctx, limiteDoRefresh, web.IPDoCliente(r)); err != nil {
		return err
	}
	var pedido pedidoDeTrocarEmpresa
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	id, err := uuidDoTexto("empresaId", pedido.EmpresaID)
	if err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	pessoa, existe, err := m.usuarios.buscar(ctx, quem.ID.String())
	if err != nil {
		return err
	}
	if !existe || !pessoa.Ativo() {
		return errSessaoUsuarioInativo
	}
	visao, membro, err := m.usuarios.naEmpresa(ctx, pessoa, id)
	if err != nil {
		return err
	}
	if !membro || !visao.Ativo() {
		return errEmpresaNaoVinculada
	}
	ativa, err := m.empresas.ativa(ctx, idDaEmpresa(id))
	if err != nil {
		return err
	}
	if !ativa {
		return errEmpresaInativa
	}
	cookie := m.lerCookie(r)
	agora := m.relogio.Agora()
	sessao, encontrada, encerrada, err := m.sessoes.buscar(ctx, cookie)
	if err != nil {
		return err
	}
	if cookie == "" || !encontrada || encerrada || sessao.UsuarioID != pessoa.ID ||
		!sessao.Vale(agora, m.cfg.ValidadeDaSessao, m.cfg.DuracaoMaximaDaSessao) {
		return errSessaoInvalida
	}
	if _, err := m.sessoes.marcarUsada(ctx, cookie, agora); err != nil {
		return err
	}
	if err := m.marcarUltimaEmpresa(ctx, pessoa.ID, id); err != nil {
		return err
	}
	proxima := novaSessao(visao, sessao.Familia, time.UnixMilli(sessao.IniciadaEm), agora,
		m.cfg.ValidadeDaSessao, m.cfg.DuracaoMaximaDaSessao)
	if err := m.sessoes.gravar(ctx, proxima); err != nil {
		return err
	}
	token, err := m.emissor.Emitir(visao.DadosDoToken())
	if err != nil {
		return err
	}
	m.escreverCookie(w, proxima)
	return web.JSON(w, http.StatusOK, doToken(token))
}

// marcarUltimaEmpresa grava a empresa em que a pessoa entrou por último (sem mexer na versão: o token não cai).
func (m *Modulo) marcarUltimaEmpresa(ctx context.Context, usuarioID, empresa string) error {
	_, err := m.c.Atualizar(ctx, &dynamodb.UpdateItemInput{
		TableName: aws.String(m.tabela), Key: chaveDoUsuario(usuarioID),
		UpdateExpression:          aws.String("SET ultimaEmpresaId = :e"),
		ConditionExpression:       aws.String("attribute_exists(PK)"),
		ExpressionAttributeValues: map[string]types.AttributeValue{":e": texto(empresa)},
	})
	if dynamo.CondicaoFalhou(err) {
		return nil
	}
	return err
}

// logoDeMinhaEmpresa devolve o logo de uma empresa em que a pessoa é membro (o seletor mostra o de cada uma).
func (m *Modulo) logoDeMinhaEmpresa(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id, err := uuidDoTexto("id", r.PathValue("id"))
	if err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	pessoa, existe, err := m.usuarios.buscar(ctx, quem.ID.String())
	if err != nil {
		return err
	}
	if !existe {
		return errSemLogo
	}
	if _, membro, err := m.usuarios.naEmpresa(ctx, pessoa, id); err != nil || !membro {
		if err != nil {
			return err
		}
		return errSemLogo
	}
	return m.escreverLogo(w, r, idDaEmpresa(id))
}

type pedidoDeEmpresaDaConta struct {
	RazaoSocial  string `json:"razaoSocial" validate:"naovazio,max=200" msg:"naovazio:razão social é obrigatória|max:razão social deve ter no máximo 200 caracteres"`
	NomeFantasia string `json:"nomeFantasia" validate:"max=200" msg:"max:nome fantasia deve ter no máximo 200 caracteres"`
	// Cnpj é opcional (pode ser informado depois em Minha empresa, uma vez).
	Cnpj string `json:"cnpj" validate:"max=30" msg:"max:CNPJ inválido"`
}

// criarEmpresaDaConta: quem administra a titular (MINHA_EMPRESA_EDITAR nela) cria uma empresa secundária da conta.
// Ela herda o plano e os módulos da titular; quem criou vira administrador dela (um vínculo). Acima do limite (as do
// plano mais as extras), 422 EMPRESA.LIMITE_DE_EMPRESAS. A lista de secundárias da titular muda com a versão dela na
// condição: duas criações ao mesmo tempo não passam do limite.
func (m *Modulo) criarEmpresaDaConta(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeEmpresaDaConta
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	pessoa, existe, err := m.usuarios.buscar(ctx, quem.ID.String())
	if err != nil {
		return err
	}
	if !existe {
		return errUsuarioNaoEncontrado(quem.ID.String())
	}
	titular, todas, err := m.conta(ctx, quem.Empresa.String())
	if err != nil {
		return err
	}
	if titular.ID == "" {
		return errEmpresaNaoEncontrada(quem.Empresa.String())
	}
	naTitular, membro, err := m.usuarios.naEmpresa(ctx, pessoa, titular.ID)
	if err != nil {
		return err
	}
	if !membro || !administra(naTitular) {
		return errCriarEmpresaNegado
	}
	limite, err := m.limiteDeEmpresas(ctx, titular)
	if err != nil {
		return err
	}
	if limite != nil && len(todas) >= *limite {
		return errLimiteDeEmpresas(*limite)
	}
	cnpj := SomenteDigitos(pedido.Cnpj)
	if strings.TrimSpace(pedido.Cnpj) != "" {
		if !CnpjValido(cnpj) {
			return errCnpjInvalido(pedido.Cnpj)
		}
		if usado, err := m.empresas.existe(ctx, dynamo.Global("CNPJ", cnpj)); err != nil || usado {
			if err != nil {
				return err
			}
			return errCnpjJaCadastrado(cnpj)
		}
	}
	agora := m.relogio.Agora().UnixMilli()
	nova := Empresa{ID: uuid.NewString(), RazaoSocial: strings.TrimSpace(pedido.RazaoSocial),
		NomeFantasia: strings.TrimSpace(pedido.NomeFantasia), Cnpj: cnpj, Situacao: EmpresaAtiva, CriadaEm: agora,
		TitularID: titular.ID}
	admin := projetar(pessoa, vinculo{ID: pessoa.ID, Tipo: pessoa.Tipo, EmpresaID: nova.ID,
		Acessos: NormalizarAcessos(catalogo.AcessosDoAdminDaEmpresa()), Situacao: UsuarioAtivo, CriadoEm: agora})
	for tentativa := 0; ; tentativa++ {
		if nova.Dominio, err = m.empresas.dominioLivre(ctx, nova.RazaoSocial); err != nil {
			return err
		}
		err = m.gravarEmpresaDaConta(ctx, titular, nova, pessoa, admin)
		if !errors.Is(err, errDominioOcupado) || tentativa == 3 {
			break
		}
	}
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/empresas/"+nova.ID)
	return web.JSON(w, http.StatusCreated, daEmpresa(nova))
}

// gravarEmpresaDaConta grava, numa transação, a empresa nova (CNPJ e domínio únicos), o vínculo de quem criou, a
// empresa nova na lista da pessoa e na de secundárias da titular (com a versão das duas na condição) e a trilha.
func (m *Modulo) gravarEmpresaDaConta(ctx context.Context, titular, nova Empresa, pessoa, admin Usuario) error {
	daEmpresa, posicoes, err := m.empresas.itensParaCriar(nova, idDaEmpresa(nova.ID))
	if err != nil {
		return err
	}
	doVinculo, err := itemDoVinculo(admin, admin.origem.VinculoCriadoEm)
	if err != nil {
		return err
	}
	trilha, err := m.itensDaTrilha(m.registroDaEmpresa(ctx, nil, &nova), m.registroDoUsuario(ctx, nil, &admin))
	if err != nil {
		return err
	}
	extras := append(daEmpresa,
		types.TransactWriteItem{Put: &types.Put{TableName: aws.String(m.tabela), Item: doVinculo,
			ConditionExpression: aws.String("attribute_not_exists(PK)")}},
		m.entrarNaEmpresa(pessoa, nova.ID))
	daPessoa := len(extras) - 1
	extras = append(extras, trilha...)
	depois := titular
	depois.Secundarias = append(slices.Clone(titular.Secundarias), nova.ID)
	_, err = m.salvarEmpresa(ctx, titular, depois, extras...)
	if recusado := (*extraRecusado)(nil); errors.As(err, &recusado) {
		switch recusado.indice {
		case posicoes.cnpj:
			return errCnpjJaCadastrado(nova.Cnpj)
		case posicoes.dominio:
			return errDominioOcupado
		case daPessoa:
			return erros.VersaoDesatualizada
		}
	}
	return err
}

// entrarNaEmpresa põe a empresa na lista de empresas da pessoa (versão + 1, condicionada à lida: o token dela é
// renovado e uma gravação do cadastro ao mesmo tempo não apaga a lista).
func (m *Modulo) entrarNaEmpresa(pessoa Usuario, empresa string) types.TransactWriteItem {
	return types.TransactWriteItem{Update: &types.Update{
		TableName: aws.String(m.tabela), Key: chaveDoUsuario(pessoa.ID),
		UpdateExpression:    aws.String("ADD outrasEmpresas :e, versao :um"),
		ConditionExpression: aws.String("versao = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":e": &types.AttributeValueMemberSS{Value: []string{empresa}}, ":um": numero(1), ":v": numero(pessoa.cadastro().Versao),
		},
	}}
}

// sairDaEmpresa tira a empresa da lista de empresas da pessoa (versão + 1, condicionada à lida).
func (m *Modulo) sairDaEmpresa(pessoa Usuario, empresa string) types.TransactWriteItem {
	return types.TransactWriteItem{Update: &types.Update{
		TableName: aws.String(m.tabela), Key: chaveDoUsuario(pessoa.ID),
		UpdateExpression:    aws.String("DELETE outrasEmpresas :e ADD versao :um"),
		ConditionExpression: aws.String("versao = :v"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":e": &types.AttributeValueMemberSS{Value: []string{empresa}}, ":um": numero(1), ":v": numero(pessoa.Versao),
		},
	}}
}

type pessoaDaConta struct {
	ID          string `json:"id"`
	Nome        string `json:"nome"`
	Usuario     string `json:"usuario"`
	EmpresaID   string `json:"empresaId"`
	EmpresaNome string `json:"empresaNome"`
}

// pessoasDaConta: as pessoas ativas das outras empresas da conta que ainda não têm acesso à empresa do token (o
// "Dar acesso a alguém de outra empresa" de Usuários), por nome.
func (m *Modulo) pessoasDaConta(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	quem, _ := auth.UsuarioDoContexto(ctx)
	if quem.Operador() {
		return erros.OperadorSemEmpresa
	}
	atual := quem.Empresa.String()
	_, todas, err := m.conta(ctx, atual)
	if err != nil {
		return err
	}
	lista := []pessoaDaConta{}
	for _, e := range todas {
		if e.ID == atual {
			continue
		}
		usuarios, err := m.usuarios.deOrigem(ctx, idDaEmpresa(e.ID))
		if err != nil {
			return err
		}
		for _, u := range usuarios {
			if !u.Ativo() || u.Operador() || slices.Contains(u.OutrasEmpresas, atual) {
				continue
			}
			lista = append(lista, pessoaDaConta{ID: u.ID, Nome: u.Nome, Usuario: u.Login, EmpresaID: e.ID,
				EmpresaNome: nomeNoSeletor(e)})
		}
	}
	slices.SortFunc(lista, func(a, b pessoaDaConta) int {
		return strings.Compare(chaveDeTexto(a.Nome), chaveDeTexto(b.Nome))
	})
	return web.JSON(w, http.StatusOK, lista)
}

type pedidoDeVinculo struct {
	Acessos []string `json:"acessos"`
}

// criarVinculo dá a uma pessoa de outra empresa da conta acesso à empresa do token, com os acessos pedidos (só os que
// quem pede tem). Não ocupa vaga do plano: a pessoa já conta na empresa de origem.
func (m *Modulo) criarVinculo(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	var pedido pedidoDeVinculo
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(ctx)
	if quem.Operador() {
		return erros.OperadorSemEmpresa
	}
	ch := chamadorDe(quem)
	id, err := uuidDoTexto("id", r.PathValue("id"))
	if err != nil {
		return err
	}
	pessoa, existe, err := m.usuarios.buscar(ctx, id)
	if err != nil {
		return err
	}
	if !existe || pessoa.Operador() {
		return errUsuarioNaoEncontrado(id)
	}
	if slices.Contains(empresasDaPessoa(pessoa), ch.empresa) {
		return errJaEMembro
	}
	_, todas, err := m.conta(ctx, ch.empresa)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(todas, func(e Empresa) bool { return e.ID == pessoa.EmpresaID }) {
		return errUsuarioNaoEncontrado(id) // de outra conta: como se não existisse
	}
	if err := ch.exigirPodeConceder(pedido.Acessos); err != nil {
		return err
	}
	acessos, err := acessosValidados(pedido.Acessos, false)
	if err != nil {
		return err
	}
	visao := projetar(pessoa, vinculo{ID: pessoa.ID, Tipo: pessoa.Tipo, EmpresaID: ch.empresa, Acessos: acessos,
		Situacao: UsuarioAtivo, CriadoEm: m.relogio.Agora().UnixMilli()})
	item, err := itemDoVinculo(visao, visao.origem.VinculoCriadoEm)
	if err != nil {
		return err
	}
	trilha, err := m.itensDaTrilha(m.registroDoUsuario(ctx, nil, &visao))
	if err != nil {
		return err
	}
	itens := append([]types.TransactWriteItem{
		{Put: &types.Put{TableName: aws.String(m.tabela), Item: item, ConditionExpression: aws.String("attribute_not_exists(PK)")}},
		m.entrarNaEmpresa(pessoa, ch.empresa),
	}, trilha...)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	switch indiceRecusado(err) {
	case 0:
		return errJaEMembro
	case 1:
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	visao.Versao++
	w.Header().Set("Location", "/usuarios/"+visao.ID)
	return web.JSON(w, http.StatusCreated, m.comEmpresaDeOrigem(ctx, visao))
}

// excluirVinculo tira da empresa do token o acesso de quem veio de outra empresa da conta (quem é de lá se inativa).
func (m *Modulo) excluirVinculo(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	u, ch, err := m.usuarioAlvo(r)
	if err != nil {
		return err
	}
	if !u.DeOutraEmpresa() {
		return errVinculoDeOrigem
	}
	if u.ID == ch.id {
		return errProprioVinculo
	}
	if err := ch.exigirPodeGerenciar(u); err != nil {
		return err
	}
	trilha, err := m.itensDaTrilha(m.registroDoUsuario(ctx, &u, nil))
	if err != nil {
		return err
	}
	itens := append([]types.TransactWriteItem{
		{Delete: &types.Delete{TableName: aws.String(m.tabela), Key: chaveDoVinculo(idDaEmpresa(u.EmpresaID), u.ID),
			ConditionExpression: aws.String("attribute_exists(PK)")}},
		m.sairDaEmpresa(u, u.EmpresaID),
	}, trilha...)
	_, err = m.c.Transacao(ctx, &dynamodb.TransactWriteItemsInput{TransactItems: itens})
	switch indiceRecusado(err) {
	case 0:
		return errUsuarioNaoEncontrado(u.ID)
	case 1:
		return erros.VersaoDesatualizada
	}
	if err != nil {
		return err
	}
	return semConteudo(w)
}

type pedidoDeEmpresasExtras struct {
	EmpresasExtras *int   `json:"empresasExtras" validate:"required,gte=0,lte=99" msg:"required:empresasExtras é obrigatório|gte,lte:empresas extras deve ser de 0 a 99"`
	Versao         *int64 `json:"versao"`
}

// alterarEmpresasExtras: o operador libera empresas além das do plano para a conta (na titular). Sem cobrança por
// enquanto; quando a empresa extra for vendida, a cobrança grava este mesmo campo.
func (m *Modulo) alterarEmpresasExtras(w http.ResponseWriter, r *http.Request) error {
	var pedido pedidoDeEmpresasExtras
	if err := web.LerJSON(r, &pedido); err != nil {
		return err
	}
	quem, _ := auth.UsuarioDoContexto(r.Context())
	if !quem.Operador() {
		return errEmpresaDeOutro(r.PathValue("id"))
	}
	e, err := m.empresaAlvo(r, acessoEmpresasEditar)
	if err != nil {
		return err
	}
	if !e.Titular() {
		return errNaoETitular
	}
	if pedido.Versao != nil && *pedido.Versao != e.Versao {
		return erros.VersaoDesatualizada
	}
	depois := e
	depois.EmpresasExtras = *pedido.EmpresasExtras
	salva, err := m.salvarEmpresa(r.Context(), e, depois)
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, daEmpresa(salva))
}

// comEmpresaDeOrigem é a resposta do usuário com o nome da empresa de origem, quando ele veio de outra empresa.
func (m *Modulo) comEmpresaDeOrigem(ctx context.Context, u Usuario) respostaDoUsuario {
	r := doUsuario(u)
	if r.EmpresaDeOrigemID != nil {
		if e, existe, err := m.empresas.buscar(ctx, *r.EmpresaDeOrigemID); err == nil && existe {
			nome := nomeNoSeletor(e)
			r.EmpresaDeOrigemNome = &nome
		}
	}
	return r
}

// nomesDaConta são os nomes das empresas da conta da empresa, por id (para a lista de usuários).
func (m *Modulo) nomesDaConta(ctx context.Context, empresa string) (map[string]string, error) {
	_, todas, err := m.conta(ctx, empresa)
	nomes := map[string]string{}
	for _, e := range todas {
		nomes[e.ID] = nomeNoSeletor(e)
	}
	return nomes, err
}
