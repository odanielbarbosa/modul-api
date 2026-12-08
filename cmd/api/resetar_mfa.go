package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/odanielbarbosa/modul-api/internal/comum/config"
	"github.com/odanielbarbosa/modul-api/internal/comum/dynamo"
	"github.com/odanielbarbosa/modul-api/internal/plataforma"
)

// resetarMFA é o "api resetar-mfa <e-mail>": o operador perdeu o celular e os códigos de recuperação. Apaga o MFA
// dele; no próximo login (com a senha) ele cadastra um autenticador novo. Roda no container da API:
//
//	docker exec modul-api /api resetar-mfa operador@exemplo.com
func resetarMFA(email string) int {
	cfg, err := config.Carregar()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		return 1
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelar()
	cliente, err := dynamo.Novo(ctx, dynamo.Opcoes{
		Endereco: cfg.EnderecoDoDynamo, Regiao: cfg.Regiao, PrefixoDasTabelas: cfg.PrefixoDasTabelas,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "banco:", err)
		return 1
	}
	if err := plataforma.ResetarMFA(ctx, cliente, email); err != nil {
		fmt.Fprintln(os.Stderr, "não resetou:", err)
		return 1
	}
	fmt.Println("MFA apagado: no próximo login o operador cadastra um autenticador novo.")
	return 0
}
