// Comando api sobe o backend do ModuLIA: a API pública (porta MODUL_PORTA) e a de gestão (MANAGEMENT_PORT, saúde e
// métricas), mais o processador da fila. Para com SIGINT/SIGTERM, terminando as requisições em andamento.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/atividade"
	"github.com/odanielbarbosa/modul-api/internal/auditoria"
	"github.com/odanielbarbosa/modul-api/internal/cobranca"
	"github.com/odanielbarbosa/modul-api/internal/comercial"
	"github.com/odanielbarbosa/modul-api/internal/compras"
	"github.com/odanielbarbosa/modul-api/internal/comum/arquivos"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/config"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/email"
	"github.com/odanielbarbosa/modul-api/internal/comum/fila"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/comum/tenant"
	"github.com/odanielbarbosa/modul-api/internal/comunicacao"
	"github.com/odanielbarbosa/modul-api/internal/contratos"
	"github.com/odanielbarbosa/modul-api/internal/estoque"
	"github.com/odanielbarbosa/modul-api/internal/financeiro"
	"github.com/odanielbarbosa/modul-api/internal/lia"
	"github.com/odanielbarbosa/modul-api/internal/licencas"
	licencasapi "github.com/odanielbarbosa/modul-api/internal/licencas/api"
	"github.com/odanielbarbosa/modul-api/internal/operacao"
	"github.com/odanielbarbosa/modul-api/internal/orcamentos"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

func main() {
	// "api saude": o healthcheck do container (ver saude.go).
	if len(os.Args) == 2 && os.Args[1] == "saude" {
		os.Exit(saude())
	}
	// "api logins [aplicar]": usuário para as contas de antes do login por usuário (ver logins.go).
	if len(os.Args) >= 2 && os.Args[1] == "logins" {
		os.Exit(logins(len(os.Args) == 3 && os.Args[2] == "aplicar"))
	}
	// "api resetar-mfa <e-mail>": apaga o MFA do operador (ver resetar_mfa.go).
	if len(os.Args) == 3 && os.Args[1] == "resetar-mfa" {
		os.Exit(resetarMFA(os.Args[2]))
	}
	if err := rodar(); err != nil {
		slog.Error("a API parou com erro", "erro", err.Error())
		os.Exit(1)
	}
}

func rodar() error {
	cfg, err := config.Carregar()
	if err != nil {
		return err
	}
	slog.SetDefault(logs.Novo(os.Stdout, cfg.Dev(), cfg.Versao))
	for _, aviso := range cfg.Avisos {
		slog.Warn(aviso)
	}

	ctx, parar := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer parar()

	cliente, err := dynamo.Novo(ctx, dynamo.Opcoes{
		Endereco: cfg.EnderecoDoDynamo, Regiao: cfg.Regiao, PrefixoDasTabelas: cfg.PrefixoDasTabelas,
	})
	if err != nil {
		return err
	}
	r := relogio.Sistema{}
	emissor, err := auth.NovoEmissor(cfg.SegredoDoJWT, cfg.ExpiracaoDoJWT, r)
	if err != nil {
		return err
	}
	deps := app.NovasDeps(cliente, r, emissor)
	// A trilha de auditoria: cada módulo grava nela na transação da mudança; a Atividade da empresa lê.
	modAuditoria := auditoria.Novo(cliente, r)
	// Licenças e plataforma dependem uma da outra (setup e empresa nova gravam licenças; licença confere empresa
	// ativa): a plataforma entra no adaptador depois de criada.
	empresasAtivas := &empresasDaPlataforma{}
	modLicencas, err := licencas.Novo(licencas.Deps{Dynamo: cliente, Relogio: r, Empresas: empresasAtivas, Auditoria: modAuditoria},
		licencas.Config{DesligadosPorAmbiente: cfg.ModulosDesligados})
	if err != nil {
		return err
	}
	arqs, err := arquivos.NovoS3(ctx, arquivos.Opcoes{
		Endereco: cfg.EnderecoDoS3, Regiao: cfg.RegiaoDoS3, Bucket: cfg.BucketDoS3,
		ChaveDeAcesso: cfg.ChaveDoS3, Segredo: cfg.SegredoDoS3,
	})
	if err != nil {
		return err
	}
	modPlataforma := plataforma.Novo(plataforma.Deps{
		Dynamo: cliente, Relogio: r, Emissor: emissor, Limites: deps.Limites,
		Fila: deps.Fila, Licencas: modLicencas, Planos: modLicencas, Auditoria: modAuditoria, Arquivos: arqs,
	}, plataforma.Config{
		ValidadeDaSessao: cfg.ValidadeDaSessao, DuracaoMaximaDaSessao: cfg.DuracaoMaximaDaSessao,
		CaminhoDoCookie: cfg.CaminhoDoCookie, CookieSeguro: cfg.CookieSeguro,
		TokenDeSetup: cfg.TokenDeSetup, GoogleClientID: cfg.GoogleClientID, SegredoDoTurnstile: cfg.SegredoDoTurnstile,
		URLDoApp: cfg.URLDoApp, ChaveDoMFA: plataforma.ChaveDoMFA(cfg.SegredoDoJWT),
	})
	empresasAtivas.p = modPlataforma
	modFinanceiro := financeiro.Novo(financeiro.Deps{
		Dynamo: cliente, Relogio: r, Fila: deps.Fila, Travas: deps.Travas, Arquivos: arqs,
		Licencas: licencaDoFinanceiro{modLicencas}, Usuarios: usuariosDaPlataforma{modPlataforma},
		Correio: correioPelaFila{deps.Fila}, Auditoria: modAuditoria, Empresas: empresaDoRecibo{modPlataforma},
	}, financeiro.Config{URLDoApp: cfg.URLDoApp})
	modContratos := contratos.Novo(contratos.Deps{
		Dynamo: cliente, Relogio: r, Fila: deps.Fila, Travas: deps.Travas, Arquivos: arqs,
		Licencas: licencaDoFinanceiro{modLicencas}, Usuarios: usuariosDosContratos{modPlataforma}, Financeiro: modFinanceiro,
		Auditoria: modAuditoria, Empresas: empresasDosContratos{empresasDosOrcamentos{modPlataforma}},
	}, contratos.Config{URLDoApp: cfg.URLDoApp, FonteDosIndices: cfg.FonteDosIndices, URLDosIndices: cfg.URLDosIndices})
	modulos := []app.Modulo{modPlataforma, modLicencas, modFinanceiro}
	modulos = append(modulos, modContratos)
	modPlataforma.RegistrarLimpeza("contratos", modContratos.LimparEmpresa)
	modPlataforma.RegistrarLimpeza("logo", modPlataforma.LimparLogo)
	modPlataforma.RegistrarLimpeza(financeiro.Tabela.Nome, modFinanceiro.LimparEmpresa)
	modPlataforma.RegistrarLimpeza(licencas.Tabela.Nome, modLicencas.LimparEmpresa)
	modComercial := comercial.Novo(comercial.Deps{
		Dynamo: cliente, Relogio: r, Licencas: licencaDoFinanceiro{modLicencas}, Usuarios: usuariosDosContratos{modPlataforma},
		Auditoria: modAuditoria, Limites: deps.Limites,
	}, comercial.Config{
		Fonte: cfg.FonteDoComercial, URLDaFonte: cfg.URLDaFonteDoComercial, ChamadasPorMinuto: cfg.ChamadasPorMinutoDoComercial,
		BuscasPorDia: cfg.CotaDiariaDoComercial, Empresa: empresaDoComercial(cfg.EmpresaDoComercial),
		ChaveDoBrave: cfg.ChaveDoBrave, BuscasNoInstagramPorDia: cfg.CotaDiariaDoInstagram,
	})
	modulos = append(modulos, modComercial)
	modPlataforma.RegistrarLimpeza(comercial.Tabela.Nome, modComercial.LimparEmpresa)
	modOrcamentos := orcamentos.Novo(orcamentos.Deps{
		Dynamo: cliente, Relogio: r, Licencas: licencaDoFinanceiro{modLicencas},
		Usuarios: usuariosDosOrcamentos{modPlataforma}, Empresas: empresasDosOrcamentos{modPlataforma},
		Contratos: modContratos, Financeiro: modFinanceiro,
	})
	modulos = append(modulos, modOrcamentos)
	modPlataforma.RegistrarLimpeza(orcamentos.Tabela.Nome, modOrcamentos.LimparEmpresa)
	modEstoque := estoque.Novo(estoque.Deps{
		Dynamo: cliente, Relogio: r, Licencas: licencaDoFinanceiro{modLicencas}, Financeiro: modFinanceiro,
		Usuarios: usuariosDosContratos{modPlataforma},
	})
	modulos = append(modulos, modEstoque)
	modPlataforma.RegistrarLimpeza(estoque.Tabela.Nome, modEstoque.LimparEmpresa)
	modCompras := compras.Novo(compras.Deps{
		Dynamo: cliente, Relogio: r, Licencas: licencaDoFinanceiro{modLicencas},
		Usuarios: usuariosDasCompras{modPlataforma}, Empresas: empresasDasCompras{empresasDosOrcamentos{modPlataforma}},
		Estoque: modEstoque,
	})
	modulos = append(modulos, modCompras)
	modPlataforma.RegistrarLimpeza(compras.Tabela.Nome, modCompras.LimparEmpresa)
	cc := cfg.Lia
	interpretador, err := lia.NovoInterpretador(lia.ConfigDoProvedor{
		Provedor: cc.Provedor,
		Gemini: lia.ConfigGemini{Chave: cc.GeminiChave, Modelo: cc.GeminiModelo,
			ModeloReserva: cc.GeminiModeloReserva, URL: cc.GeminiURL, Tempo: 12 * time.Second},
		DeepSeek: lia.ConfigDeepSeek{Chave: cc.DeepSeekChave, Modelo: cc.DeepSeekModelo, URL: cc.DeepSeekURL,
			Tempo: 25 * time.Second},
	})
	if err != nil {
		return err
	}
	modLia := lia.Novo(lia.Deps{
		Dynamo: cliente, Relogio: r, Licencas: licencasDaLia{modLicencas}, Empresas: empresasDaLia{modPlataforma},
		Interpretador: interpretador, Categorias: categoriasDaLia{modFinanceiro},
	}, lia.Config{
		PedidosPorDia: cc.PedidosPorDia, PedidosDeAjudaPorDia: cc.PedidosDeAjudaPorDia, TamanhoMaximoDoTexto: 1000,
		FranquiaPadraoPorMes: cc.FranquiaPadraoPorMes, PedidosGlobaisPorDia: cc.PedidosGlobaisPorDia,
		Precos: lia.Precos{EntradaPorMilhaoUSD: cc.PrecoEntradaUSD, SaidaPorMilhaoUSD: cc.PrecoSaidaUSD,
			CotacaoDolar: cc.CotacaoDolar},
	})
	modPlataforma.RegistrarLimpeza(lia.Tabela.Nome, modLia.LimparEmpresa)
	modulos = append(modulos, modLia)
	// Assinatura pelo Asaas: sem a chave, a cobrança fica desligada (a tela mostra os planos e não deixa assinar).
	var asaas cobranca.Gateway
	if cfg.ChaveDoAsaas != "" {
		asaas = cobranca.NovoAsaas(cfg.URLDoAsaas, cfg.ChaveDoAsaas)
	}
	modCobranca := cobranca.Novo(cobranca.Deps{
		Dynamo: cliente, Relogio: r, Licencas: modLicencas, Empresas: pagadorDaPlataforma{modPlataforma}, Asaas: asaas,
	}, cobranca.Config{URLDoApp: cfg.URLDoApp, TokenDoWebhook: cfg.TokenDoWebhookAsaas})
	modPlataforma.RegistrarLimpeza(cobranca.Tabela.Nome, modCobranca.LimparEmpresa)
	modulos = append(modulos, modCobranca)

	modOperacao := operacao.Novo(operacao.Deps{
		Dynamo: cliente, Relogio: r, Fila: deps.Fila, Travas: deps.Travas, Limites: deps.Limites,
		Plataforma: plataformaDoConsole{modPlataforma}, Licencas: licencasDaLia{modLicencas},
		Assistente: assistenteDoConsole{modLia}, Cobranca: modCobranca,
	}, operacao.Config{
		Versao: cfg.Versao, TokenDeBackup: cfg.TokenDeBackup, URLDoConsole: cfg.URLDoConsole,
		EmailConfigurado: cfg.EmailHost != "", LogsLigados: cfg.LogsNoConsole, CookieSeguro: cfg.CookieSeguro,
	})
	modPlataforma.RegistrarLimpeza(operacao.Tabela.Nome, modOperacao.LimparEmpresa)
	modulos = append(modulos, modOperacao)

	// Atividade da empresa: acessos e erros vêm do Console de operação.
	modAtividade := atividade.Novo(atividade.Deps{
		Relogio: r, Licencas: modLicencas, Contratado: modLicencas, Auditoria: modAuditoria,
		Usuarios: usuariosDaAtividade{modPlataforma}, Operacao: operacaoDaAtividade{modOperacao},
	})
	modulos = append(modulos, modAuditoria, modAtividade)
	modPlataforma.RegistrarLimpeza(auditoria.Tabela.Nome, modAuditoria.LimparEmpresa)

	// Novidades do mês e sugestões de melhoria (o operador cadastra e lê no app de gestão).
	modComunicacao := comunicacao.Novo(comunicacao.Deps{Dynamo: cliente, Relogio: r, Pessoas: pessoasDaComunicacao{modPlataforma}})
	modulos = append(modulos, modComunicacao)
	modPlataforma.RegistrarLimpeza(comunicacao.Tabela.Nome, modComunicacao.LimparEmpresa)

	if cfg.CriarTabelas {
		if err := garantirTabelas(ctx, cliente, app.Tabelas(modulos...)); err != nil {
			return err
		}
	}
	// Recurso de módulo novo para o operador e os administradores (ver plataforma/recursos_novos.go). Falhar não
	// impede a subida: tenta de novo no próximo deploy.
	if _, err := modPlataforma.DistribuirRecursosNovos(ctx); err != nil {
		slog.ErrorContext(ctx, "distribuir recursos novos", "erro", err)
	}

	publica := &http.Server{
		Addr: ":" + cfg.Porta,
		Handler: app.Handler(deps, app.Opcoes{
			Conferencia: modPlataforma, RotaComSenhaProvisoria: modPlataforma.RotaComSenhaProvisoria,
			OrigensDoCORS: cfg.OrigensDoCORS, TempoDaRequisicao: cfg.TempoDaRequisicao,
			AoMedir: modOperacao.Medir,
		}, modulos...),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	gestao := &http.Server{
		Addr:              ":" + cfg.PortaDeGestao,
		Handler:           app.HandlerDeGestao(deps),
		ReadHeaderTimeout: 5 * time.Second,
	}

	email.Registrar(deps.Fila, email.Novo(email.Config{
		Host: cfg.EmailHost, Porta: cfg.EmailPorta, Usuario: cfg.EmailUsuario, Senha: cfg.EmailSenha,
		Remetente: cfg.EmailRemetente,
	}, r))
	go deps.Fila.Rodar(ctx, 5*time.Second)
	go modPlataforma.RodarExclusoes(ctx, deps.Travas, 30*time.Second)
	go modPlataforma.RodarAvisosDoTeste(ctx, deps.Travas)
	modFinanceiro.Rodar(ctx)
	modContratos.Rodar(ctx)
	if cfg.LogsNoConsole {
		logs.Copiar(modOperacao.RegistrarLog)
	}
	// o Console grava até depois do fim das requisições em andamento (a última gravação leva as medidas delas)
	ctxDoConsole, pararOConsole := context.WithCancel(context.WithoutCancel(ctx))
	defer pararOConsole()
	operacaoParou := modOperacao.Rodar(ctxDoConsole)

	falhas := make(chan error, 2)
	for _, s := range []*http.Server{publica, gestao} {
		go func() {
			slog.Info("servidor no ar", "endereco", s.Addr)
			if err := s.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				falhas <- err
			}
		}()
	}

	select {
	case err := <-falhas:
		return err
	case <-ctx.Done():
	}
	slog.Info("parando: terminando as requisições em andamento")
	ctxFim, cancelar := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancelar()
	err = errors.Join(publica.Shutdown(ctxFim), gestao.Shutdown(ctxFim))
	pararOConsole()
	select {
	case <-operacaoParou:
	case <-ctxFim.Done():
	}
	logs.Copiar(nil)
	return err
}

// garantirTabelas cria as tabelas que faltam. Na subida junto com o DynamoDB (compose, reinício da VPS) o banco pode
// ainda não aceitar conexão: falha temporária é tentada de novo por até 2 minutos.
func garantirTabelas(ctx context.Context, c *dynamo.Cliente, tabelas []dynamo.DefinicaoDeTabela) error {
	ctx, cancelar := context.WithTimeout(ctx, 2*time.Minute)
	defer cancelar()
	for espera := time.Second; ; espera = min(espera*2, 10*time.Second) {
		err := c.GarantirTabelas(ctx, tabelas...)
		if err == nil || !dynamo.Temporaria(err) || ctx.Err() != nil {
			return err
		}
		slog.Warn("DynamoDB indisponível, tentando de novo", "em", espera.String(), "erro", err.Error())
		select {
		case <-ctx.Done():
			return err
		case <-time.After(espera):
		}
	}
}

// empresasDaPlataforma diz às licenças se a empresa existe e está ativa (p é ligado depois de a plataforma nascer).
type empresasDaPlataforma struct{ p *plataforma.Modulo }

func (e *empresasDaPlataforma) EmpresaAtiva(ctx context.Context, empresa tenant.EmpresaID) (bool, error) {
	return e.p.EmpresaAtiva(ctx, empresa)
}

func (e *empresasDaPlataforma) Titular(ctx context.Context, empresa tenant.EmpresaID) (tenant.EmpresaID, error) {
	return e.p.Titular(ctx, empresa)
}

// empresaDoComercial é o MODUL_COMERCIAL_EMPRESA_ID (já validado pela config; vazio = zero, não configurada).
func empresaDoComercial(id string) uuid.UUID {
	if id == "" {
		return uuid.Nil
	}
	return uuid.MustParse(id)
}

// licencaDoFinanceiro: o financeiro vale com o módulo ligado e licenciado para a empresa.
type licencaDoFinanceiro struct{ l licencasapi.Licencas }

func (a licencaDoFinanceiro) Vigente(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error) {
	if ligado, err := a.l.ModuloLigado(ctx, modulo); err != nil || !ligado {
		return false, err
	}
	return a.l.EmpresaTemAcessoAoModulo(ctx, empresa, modulo)
}

// usuariosDaPlataforma acha os destinatários dos avisos do financeiro.
type usuariosDaPlataforma struct{ p *plataforma.Modulo }

func (a usuariosDaPlataforma) Buscar(ctx context.Context, e tenant.EmpresaID, id string) (financeiro.Destinatario, bool, error) {
	u, ok, err := a.p.UsuarioNaEmpresa(ctx, e, id)
	if err != nil || !ok {
		return financeiro.Destinatario{}, ok, err
	}
	return financeiro.Destinatario{
		Email: u.Email, Ativo: u.Situacao == plataforma.UsuarioAtivo, EmpresaID: u.EmpresaID, Acessos: u.Acessos,
	}, true, nil
}

// empresaDoRecibo dá ao financeiro os dados da empresa para o recibo.
type empresaDoRecibo struct{ p *plataforma.Modulo }

func (a empresaDoRecibo) Dados(ctx context.Context, e tenant.EmpresaID) (financeiro.DadosDaEmpresa, bool, error) {
	emp, ok, err := a.p.Empresa(ctx, e)
	if err != nil || !ok {
		return financeiro.DadosDaEmpresa{}, ok, err
	}
	d := financeiro.DadosDaEmpresa{RazaoSocial: emp.RazaoSocial, NomeFantasia: emp.NomeFantasia, Cnpj: emp.Cnpj,
		Telefone: emp.Telefone}
	if end := emp.Endereco; end != nil {
		linha := end.Logradouro + ", " + end.Numero
		if end.Complemento != "" {
			linha += ", " + end.Complemento
		}
		d.Endereco = linha + " - " + end.Bairro + " - " + end.Cidade + "/" + end.Uf
		d.Cidade = end.Cidade
	}
	return d, true, nil
}

// correioPelaFila manda os e-mails do financeiro pela fila (com as novas tentativas do envio).
type correioPelaFila struct{ f *fila.Fila }

func (c correioPelaFila) Enviar(ctx context.Context, para, assunto, html string) error {
	return c.f.Publicar(ctx, email.Tipo, email.Mensagem{Para: para, Assunto: assunto, CorpoHTML: html})
}

// EnviarComAnexos manda o e-mail com anexos (os CSV dos relatórios por e-mail do Financeiro).
func (c correioPelaFila) EnviarComAnexos(ctx context.Context, para, assunto, html string, anexos []financeiro.AnexoDoEmail) error {
	m := email.Mensagem{Para: para, Assunto: assunto, CorpoHTML: html}
	for _, a := range anexos {
		m.Anexos = append(m.Anexos, email.Anexo{Nome: a.Nome, Tipo: a.Tipo, Conteudo: a.Conteudo})
	}
	return c.f.Publicar(ctx, email.Tipo, m)
}

// usuariosDosContratos dá aos Contratos o nome do autor de uma alteração e os destinatários dos avisos.
type usuariosDosContratos struct{ p *plataforma.Modulo }

func (a usuariosDosContratos) Nome(ctx context.Context, id string) (string, bool, error) {
	u, ok, err := a.p.BuscarUsuario(ctx, id)
	return u.Nome, ok, err
}

func (a usuariosDosContratos) EmailsAtivosComAcesso(ctx context.Context, empresa tenant.EmpresaID, acesso string) ([]string, error) {
	usuarios, err := a.p.UsuariosDaEmpresa(ctx, empresa)
	if err != nil {
		return nil, err
	}
	var emails []string
	for _, u := range usuarios {
		if u.Situacao == plataforma.UsuarioAtivo && slices.Contains(u.Acessos, acesso) {
			emails = append(emails, u.Email)
		}
	}
	slices.Sort(emails)
	return emails, nil
}

// licencasDaLia: o que a Lia pergunta às licenças (módulo ligado, licença da empresa e os pedidos da Lia por mês
// do plano).
type licencasDaLia struct{ l *licencas.Modulo }

func (a licencasDaLia) ModuloLigado(ctx context.Context, modulo string) (bool, error) {
	return a.l.ModuloLigado(ctx, modulo)
}

func (a licencasDaLia) EmpresaTemAcessoAoModulo(ctx context.Context, empresa tenant.EmpresaID, modulo string) (bool, error) {
	return a.l.EmpresaTemAcessoAoModulo(ctx, empresa, modulo)
}

func (a licencasDaLia) PedidosDaLiaPorMes(ctx context.Context, empresa tenant.EmpresaID) (*int, error) {
	return a.l.PedidosDaLiaPorMes(ctx, empresa)
}

// empresasDaLia dá à gestão da Lia a razão social da empresa (e se ela existe).
type empresasDaLia struct{ p *plataforma.Modulo }

func (a empresasDaLia) RazaoSocial(ctx context.Context, empresa tenant.EmpresaID) (string, bool, error) {
	return a.p.RazaoSocial(ctx, empresa)
}

// categoriasDaLia dá à Lia as categorias ativas do Financeiro.
type categoriasDaLia struct{ f *financeiro.Modulo }

func (a categoriasDaLia) CategoriasAtivas(ctx context.Context, empresa tenant.EmpresaID) ([]lia.Categoria, error) {
	ativas, err := a.f.CategoriasAtivas(ctx, empresa)
	if err != nil {
		return nil, err
	}
	lista := make([]lia.Categoria, len(ativas))
	for i, c := range ativas {
		lista[i] = lia.Categoria{Nome: c.Nome, Tipo: c.Tipo}
	}
	return lista, nil
}

// pagadorDaPlataforma dá à cobrança a razão social, o CNPJ, o telefone e o endereço da empresa e o e-mail de quem
// assina.
type pagadorDaPlataforma struct{ p *plataforma.Modulo }

func (a pagadorDaPlataforma) Titular(ctx context.Context, empresa tenant.EmpresaID) (tenant.EmpresaID, error) {
	return a.p.Titular(ctx, empresa)
}

func (a pagadorDaPlataforma) Pagador(ctx context.Context, empresa tenant.EmpresaID, usuario string) (cobranca.Pagador, bool, error) {
	e, ok, err := a.p.Empresa(ctx, empresa)
	if err != nil || !ok {
		return cobranca.Pagador{}, ok, err
	}
	pagador := cobranca.Pagador{RazaoSocial: e.RazaoSocial, Cnpj: e.Cnpj, Telefone: e.Telefone}
	if d := e.Endereco; d != nil {
		pagador.Endereco = &cobranca.EnderecoDoPagador{Cep: d.Cep, Logradouro: d.Logradouro, Numero: d.Numero,
			Complemento: d.Complemento, Bairro: d.Bairro, Cidade: d.Cidade, Uf: d.Uf}
	}
	if u, ok, err := a.p.UsuarioNaEmpresa(ctx, empresa, usuario); err != nil {
		return cobranca.Pagador{}, false, err
	} else if ok && u.EmpresaID == empresa.String() {
		pagador.Email = u.Email
	}
	return pagador, true, nil
}

// plataformaDoConsole dá ao Console de Operação as empresas, os usuários de cada uma e os operadores.
// pessoasDaComunicacao: o nome da pessoa e da empresa que a sugestão copia.
type pessoasDaComunicacao struct{ p *plataforma.Modulo }

func (a pessoasDaComunicacao) Autor(ctx context.Context, e tenant.EmpresaID, usuario string) (comunicacao.Autor, error) {
	var autor comunicacao.Autor
	u, ok, err := a.p.BuscarUsuario(ctx, usuario)
	if err != nil {
		return autor, err
	}
	if ok {
		autor.Nome, autor.Login, autor.Email = u.Nome, u.Login, u.Email
	}
	emp, ok, err := a.p.Empresa(ctx, e)
	if err != nil {
		return autor, err
	}
	if ok {
		autor.EmpresaNome = emp.NomeFantasia
		if autor.EmpresaNome == "" {
			autor.EmpresaNome = emp.RazaoSocial
		}
	}
	return autor, nil
}

type plataformaDoConsole struct{ p *plataforma.Modulo }

func (a plataformaDoConsole) Empresas(ctx context.Context) ([]operacao.Empresa, error) {
	lista, err := a.p.Empresas(ctx)
	if err != nil {
		return nil, err
	}
	empresas := make([]operacao.Empresa, 0, len(lista))
	for _, e := range lista {
		empresa := operacao.Empresa{ID: e.ID, RazaoSocial: e.RazaoSocial, NomeFantasia: e.NomeFantasia,
			Cnpj: e.Cnpj, Situacao: e.Situacao, Telefone: e.Telefone, CriadaEm: deMs(e.CriadaEm), ExclusaoPedidaEm: deMs(e.ExclusaoPedidaEm),
			Secundaria: e.TitularID != ""}
		if o := e.Origem; o != nil {
			empresa.Origem = origemDoConsole(*o)
		}
		if o := e.PrimeiraOrigem; o != nil {
			empresa.Primeira = origemDoConsole(*o)
		}
		empresas = append(empresas, empresa)
	}
	return empresas, nil
}

func origemDoConsole(o plataforma.OrigemDoCadastro) operacao.Origem {
	return operacao.Origem{Fonte: o.Fonte, Midia: o.Midia, Campanha: o.Campanha, Anuncio: o.Conteudo,
		DaMeta: o.Fbclid != "", DoGoogle: o.Gclid != ""}
}

func (a plataformaDoConsole) Usuarios(ctx context.Context, empresa tenant.EmpresaID) ([]operacao.Usuario, error) {
	lista, err := a.p.UsuariosDaEmpresa(ctx, empresa)
	return usuariosDoConsole(lista), err
}

func (a plataformaDoConsole) Operadores(ctx context.Context) ([]operacao.Usuario, error) {
	lista, err := a.p.Operadores(ctx)
	return usuariosDoConsole(lista), err
}

func usuariosDoConsole(lista []plataforma.Usuario) []operacao.Usuario {
	usuarios := make([]operacao.Usuario, 0, len(lista))
	for _, u := range lista {
		usuarios = append(usuarios, operacao.Usuario{Email: u.Email, Ativo: u.Ativo(), Acessos: u.Acessos,
			UltimoAcessoEm: deMs(u.UltimoAcessoEm)})
	}
	return usuarios
}

// deMs converte milissegundos (0 = nunca) em hora.
func deMs(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v).UTC()
}

// assistenteDoConsole dá ao Console o uso e os preços da Lia.
type assistenteDoConsole struct{ c *lia.Modulo }

func (a assistenteDoConsole) UsoEntre(ctx context.Context, de, ate string) ([]operacao.UsoDoAssistente, error) {
	lista, err := a.c.UsoEntre(ctx, de, ate)
	uso := make([]operacao.UsoDoAssistente, 0, len(lista))
	for _, u := range lista {
		uso = append(uso, operacao.UsoDoAssistente(u))
	}
	return uso, err
}

func (a assistenteDoConsole) Precos() operacao.PrecosDoAssistente {
	return operacao.PrecosDoAssistente(a.c.Precos())
}

// usuariosDaAtividade dá à Atividade da empresa os usuários com o último acesso.
type usuariosDaAtividade struct{ p *plataforma.Modulo }

func (a usuariosDaAtividade) UsuariosNoLimite(ctx context.Context, empresa tenant.EmpresaID) (int, error) {
	return a.p.UsuariosNoLimite(ctx, empresa)
}

func (a usuariosDaAtividade) UsuariosComUltimoAcesso(ctx context.Context, empresa tenant.EmpresaID) ([]atividade.Usuario, error) {
	usuarios, err := a.p.UsuariosDaEmpresa(ctx, empresa)
	if err != nil {
		return nil, err
	}
	lista := make([]atividade.Usuario, 0, len(usuarios))
	for _, u := range usuarios {
		id, err := uuid.Parse(u.ID)
		if err != nil {
			continue
		}
		item := atividade.Usuario{ID: id, Nome: u.Nome, Email: u.Email, Ativo: u.Situacao == plataforma.UsuarioAtivo}
		if u.UltimoAcessoEm > 0 {
			t := time.UnixMilli(u.UltimoAcessoEm).UTC()
			item.UltimoAcessoEm = &t
		}
		lista = append(lista, item)
	}
	return lista, nil
}

// operacaoDaAtividade dá à Atividade da empresa os logins falhos e os erros por dia do Console de operação.
type operacaoDaAtividade struct{ o *operacao.Modulo }

func (a operacaoDaAtividade) LoginsFalhos(ctx context.Context, e tenant.EmpresaID, inicio, fim time.Time, limite int) (
	atividade.LoginsFalhos, error) {
	l, err := a.o.LoginsFalhos(ctx, e, inicio, fim, limite)
	r := atividade.LoginsFalhos{Total: l.Total, Linhas: make([]atividade.LoginFalho, 0, len(l.Linhas))}
	for _, x := range l.Linhas {
		r.Linhas = append(r.Linhas, atividade.LoginFalho(x))
	}
	return r, err
}

func (a operacaoDaAtividade) ErrosPorDia(ctx context.Context, e tenant.EmpresaID, de, ate string) ([]atividade.ErrosDoDia, error) {
	l, err := a.o.ErrosPorDia(ctx, e, de, ate)
	r := make([]atividade.ErrosDoDia, 0, len(l))
	for _, x := range l {
		r = append(r, atividade.ErrosDoDia(x))
	}
	return r, err
}

// usuariosDosOrcamentos dá aos Orçamentos o responsável (usuário ativo da empresa) e quem pode ser responsável.
type usuariosDosOrcamentos struct{ p *plataforma.Modulo }

func (a usuariosDosOrcamentos) Ativo(ctx context.Context, empresa tenant.EmpresaID, id string) (orcamentos.Pessoa, bool, error) {
	u, ok, err := a.p.UsuarioNaEmpresa(ctx, empresa, id)
	if err != nil || !ok || u.EmpresaID != empresa.String() || u.Situacao != plataforma.UsuarioAtivo {
		return orcamentos.Pessoa{}, false, err
	}
	return orcamentos.Pessoa{ID: u.ID, Nome: u.Nome}, true, nil
}

func (a usuariosDosOrcamentos) AtivosComAcesso(ctx context.Context, empresa tenant.EmpresaID, acesso string) ([]orcamentos.Pessoa, error) {
	usuarios, err := a.p.UsuariosDaEmpresa(ctx, empresa)
	if err != nil {
		return nil, err
	}
	var pessoas []orcamentos.Pessoa
	for _, u := range usuarios {
		if u.Situacao == plataforma.UsuarioAtivo && slices.Contains(u.Acessos, acesso) {
			pessoas = append(pessoas, orcamentos.Pessoa{ID: u.ID, Nome: u.Nome})
		}
	}
	slices.SortFunc(pessoas, func(x, y orcamentos.Pessoa) int {
		return strings.Compare(strings.ToLower(x.Nome), strings.ToLower(y.Nome))
	})
	return pessoas, nil
}

// usuariosDasCompras dá às Compras quem aprovou e quem recebeu (usuário ativo da empresa).
type usuariosDasCompras struct{ p *plataforma.Modulo }

func (a usuariosDasCompras) Ativo(ctx context.Context, empresa tenant.EmpresaID, id string) (compras.Pessoa, bool, error) {
	p, ok, err := usuariosDosOrcamentos(a).Ativo(ctx, empresa, id)
	return compras.Pessoa(p), ok, err
}

// empresasDasCompras dá às Compras os dados da empresa, para o pedido impresso.
type empresasDasCompras struct{ o empresasDosOrcamentos }

func (a empresasDasCompras) Dados(ctx context.Context, empresa tenant.EmpresaID) (compras.DadosDaEmpresa, bool, error) {
	d, ok, err := a.o.Dados(ctx, empresa)
	return compras.DadosDaEmpresa(d), ok, err
}

// empresasDosContratos dá aos Contratos os mesmos dados da empresa, para o boletim de medição.
type empresasDosContratos struct{ o empresasDosOrcamentos }

func (a empresasDosContratos) Dados(ctx context.Context, empresa tenant.EmpresaID) (contratos.DadosDaEmpresa, bool, error) {
	d, ok, err := a.o.Dados(ctx, empresa)
	return contratos.DadosDaEmpresa(d), ok, err
}

// empresasDosOrcamentos dá aos Orçamentos os dados da empresa que vão na proposta.
type empresasDosOrcamentos struct{ p *plataforma.Modulo }

func (a empresasDosOrcamentos) Dados(ctx context.Context, empresa tenant.EmpresaID) (orcamentos.DadosDaEmpresa, bool, error) {
	e, ok, err := a.p.Empresa(ctx, empresa)
	if err != nil || !ok {
		return orcamentos.DadosDaEmpresa{}, ok, err
	}
	dados := orcamentos.DadosDaEmpresa{RazaoSocial: e.RazaoSocial, NomeFantasia: e.NomeFantasia, Cnpj: e.Cnpj,
		Telefone: e.Telefone}
	if e.LogoTipo != "" {
		t := time.UnixMilli(e.LogoAtualizadoEm).UTC()
		dados.LogoAtualizadoEm = &t
	}
	if d := e.Endereco; d != nil {
		partes := []string{strings.TrimSpace(d.Logradouro + ", " + d.Numero)}
		for _, p := range []string{d.Complemento, d.Bairro, strings.TrimSpace(d.Cidade + "/" + d.Uf), d.Cep} {
			if strings.Trim(p, " /") != "" {
				partes = append(partes, p)
			}
		}
		dados.Endereco = strings.Join(partes, " · ")
	}
	return dados, true, nil
}
