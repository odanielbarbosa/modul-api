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

// logins é o "api logins [aplicar]": dá um usuário (login) às contas de antes do login por usuário. Sem argumento, só
// lista o que cada conta vai receber; com "aplicar", grava. Roda no container da API:
//
//	docker exec modul-api /api logins
//	docker exec modul-api /api logins aplicar
func logins(aplicar bool) int {
	cfg, err := config.Carregar()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		return 1
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelar()
	cliente, err := dynamo.Novo(ctx, dynamo.Opcoes{
		Endereco: cfg.EnderecoDoDynamo, Regiao: cfg.Regiao, PrefixoDasTabelas: cfg.PrefixoDasTabelas,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "banco:", err)
		return 1
	}
	lista, err := plataforma.LoginsPendentes(ctx, cliente)
	if err != nil {
		fmt.Fprintln(os.Stderr, "não listou:", err)
		return 1
	}
	if len(lista) == 0 {
		fmt.Println("Todas as contas já têm usuário.")
		return 0
	}
	for _, l := range lista {
		fmt.Printf("%-30s %-40s %s\n", l.Login, l.Email, l.Nome)
	}
	if !aplicar {
		fmt.Printf("\n%d conta(s) sem usuário. Para gravar: /api logins aplicar\n", len(lista))
		return 0
	}
	gravados, err := plataforma.AplicarLogins(ctx, cliente, lista)
	if err != nil {
		fmt.Fprintln(os.Stderr, "parou no meio:", err)
		return 1
	}
	fmt.Printf("\n%d conta(s) com usuário gravado.\n", gravados)
	return 0
}
