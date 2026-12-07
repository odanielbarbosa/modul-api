package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// saude é o "api saude": confere o /saude/pronto da porta de gestão deste mesmo container e sai com 0 (pronto) ou 1.
// É o healthcheck do compose de produção: a imagem é distroless, sem shell, curl nem wget.
func saude() int {
	porta := strings.TrimSpace(os.Getenv("MANAGEMENT_PORT"))
	if porta == "" {
		porta = "8082"
	}
	ctx, cancelar := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancelar()
	if err := conferirSaude(ctx, "http://127.0.0.1:"+porta+"/saude/pronto"); err != nil {
		fmt.Fprintln(os.Stderr, "não está pronta:", err)
		return 1
	}
	return 0
}

func conferirSaude(ctx context.Context, url string) error {
	// A URL é a do próprio container (127.0.0.1 e a porta de gestão), não vem de fora.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody) //nolint:gosec // G704: endereço local fixo
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req) //nolint:gosec // G704: idem
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s respondeu %d", url, resp.StatusCode)
	}
	return nil
}
