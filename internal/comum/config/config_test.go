package config

import (
	"strings"
	"testing"
)

// ambienteMinimo: o que o Carregar exige, sem depender do ambiente da máquina.
func ambienteMinimo(t *testing.T, ambiente string) {
	t.Helper()
	t.Setenv("MODUL_AMBIENTE", ambiente)
	t.Setenv("JWT_SECRET", strings.Repeat("x", 32))
	t.Setenv("MODUL_APP_URL", "https://modulai.com.br")
	t.Setenv("SPRING_MAIL_HOST", "smtp.exemplo.com")
	t.Setenv("MODUL_CONSOLE_URL", "")
}

func TestURLDoConsole(t *testing.T) {
	t.Run("a do ambiente, sem a barra do fim", func(t *testing.T) {
		ambienteMinimo(t, "prod")
		t.Setenv("MODUL_CONSOLE_URL", "https://operacao.modulai.com.br/console/")
		c, err := Carregar()
		if err != nil {
			t.Fatal(err)
		}
		if c.URLDoConsole != "https://operacao.modulai.com.br/console" {
			t.Fatalf("URLDoConsole = %q", c.URLDoConsole)
		}
	})
	t.Run("vazia em dev: o modul-operacao no ng serve", func(t *testing.T) {
		ambienteMinimo(t, "dev")
		c, err := Carregar()
		if err != nil {
			t.Fatal(err)
		}
		if c.URLDoConsole != "http://localhost:4300/console" {
			t.Fatalf("URLDoConsole = %q", c.URLDoConsole)
		}
	})
	t.Run("vazia em prod: erro", func(t *testing.T) {
		ambienteMinimo(t, "prod")
		_, err := Carregar()
		if err == nil || !strings.Contains(err.Error(), "MODUL_CONSOLE_URL") {
			t.Fatalf("esperava erro de MODUL_CONSOLE_URL, veio %v", err)
		}
	})
}

// Variáveis renomeadas em 09/12/2026: sem a nova, vale a de nome antigo, com um aviso; a nova vence quando existe.
func TestNomesAntigos(t *testing.T) {
	t.Run("só a antiga: vale, com aviso", func(t *testing.T) {
		ambienteMinimo(t, "dev")
		t.Setenv("MODUL_LEADS_COTA_DIARIA", "50")
		t.Setenv("MODUL_COGNITIVO_PROVEDOR", "deepseek")
		t.Setenv("MODUL_LIA_PROVEDOR", "")
		c, err := Carregar()
		if err != nil {
			t.Fatal(err)
		}
		if c.CotaDiariaDoComercial != 50 || c.Lia.Provedor != "deepseek" {
			t.Fatalf("cota %d, provedor %q", c.CotaDiariaDoComercial, c.Lia.Provedor)
		}
		if strings.Join(c.Avisos, "|") != "variável de ambiente MODUL_COGNITIVO_PROVEDOR com o nome antigo: renomeie para MODUL_LIA_PROVEDOR|"+
			"variável de ambiente MODUL_LEADS_COTA_DIARIA com o nome antigo: renomeie para MODUL_COMERCIAL_COTA_DIARIA" {
			t.Fatalf("avisos: %v", c.Avisos)
		}
	})
	t.Run("as duas: vale a nova, sem aviso", func(t *testing.T) {
		ambienteMinimo(t, "dev")
		t.Setenv("MODUL_LEADS_COTA_DIARIA", "50")
		t.Setenv("MODUL_COMERCIAL_COTA_DIARIA", "70")
		c, err := Carregar()
		if err != nil {
			t.Fatal(err)
		}
		if c.CotaDiariaDoComercial != 70 || len(c.Avisos) != 0 {
			t.Fatalf("cota %d, avisos %v", c.CotaDiariaDoComercial, c.Avisos)
		}
	})
	t.Run("reserva vazia na nova vale; a antiga com valor vence o vazio", func(t *testing.T) {
		ambienteMinimo(t, "dev")
		t.Setenv("MODUL_LIA_MODELO_RESERVA", "")
		c, err := Carregar()
		if err != nil {
			t.Fatal(err)
		}
		if c.Lia.GeminiModeloReserva != "" {
			t.Fatalf("reserva: %q", c.Lia.GeminiModeloReserva)
		}
		t.Setenv("MODUL_COGNITIVO_MODELO_RESERVA", "gemini-x")
		if c, _ = Carregar(); c.Lia.GeminiModeloReserva != "gemini-x" {
			t.Fatalf("reserva: %q", c.Lia.GeminiModeloReserva)
		}
	})
}
