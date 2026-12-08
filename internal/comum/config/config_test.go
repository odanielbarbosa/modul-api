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
