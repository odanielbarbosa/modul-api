// Comando api sobe o backend do ModulAI: a API pública (porta MODUL_PORTA) e a de gestão (MANAGEMENT_PORT, saúde e
// métricas), mais o processador da fila. Para com SIGINT/SIGTERM, terminando as requisições em andamento.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/app"
	"github.com/odanielbarbosa/modul-api/internal/comum/auth"
	"github.com/odanielbarbosa/modul-api/internal/comum/config"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/comum/email"
	"github.com/odanielbarbosa/modul-api/internal/comum/logs"
	"github.com/odanielbarbosa/modul-api/internal/comum/relogio"
	"github.com/odanielbarbosa/modul-api/internal/licencas"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

func main() {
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
	modPlataforma := plataforma.Novo(plataforma.Deps{
		Dynamo: cliente, Relogio: r, Emissor: emissor, Limites: deps.Limites,
		Fila: deps.Fila,
	}, plataforma.Config{
		ValidadeDaSessao: cfg.ValidadeDaSessao, DuracaoMaximaDaSessao: cfg.DuracaoMaximaDaSessao,
		CaminhoDoCookie: cfg.CaminhoDoCookie, CookieSeguro: cfg.CookieSeguro,
		TokenDeSetup: cfg.TokenDeSetup, GoogleClientID: cfg.GoogleClientID,
		URLDoApp: cfg.URLDoApp,
	})
	modulos := []app.Modulo{modPlataforma}
	// Licenças, planos e módulos ligados. Sem Empresas até a plataforma ter a api (ver o roteiro, fase 2).
	modLicencas, err := licencas.Novo(licencas.Deps{Dynamo: cliente, Relogio: r},
		licencas.Config{DesligadosPorAmbiente: cfg.ModulosDesligados})
	if err != nil {
		return err
	}
	modulos = append(modulos, modLicencas)

	if cfg.CriarTabelas {
		if err := garantirTabelas(ctx, cliente, app.Tabelas(modulos...)); err != nil {
			return err
		}
	}

	publica := &http.Server{
		Addr: ":" + cfg.Porta,
		Handler: app.Handler(deps, app.Opcoes{
			Conferencia: modPlataforma, RotaComSenhaProvisoria: modPlataforma.RotaComSenhaProvisoria,
			OrigensDoCORS: cfg.OrigensDoCORS, TempoDaRequisicao: cfg.TempoDaRequisicao,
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
	return errors.Join(publica.Shutdown(ctxFim), gestao.Shutdown(ctxFim))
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
