package web

import (
	"net"
	"net/http"
	"strings"
)

// IPDoCliente é o IP de quem fez a requisição, para os limites de tentativas. Atrás do Caddy (a conexão vem de um
// endereço privado ou local), vale o último endereço do X-Forwarded-For, que é o que o próprio Caddy acrescentou: os
// anteriores vêm do cliente e podem ser inventados. Conexão direta de fora: o endereço da conexão.
func IPDoCliente(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip == nil || (!ip.IsPrivate() && !ip.IsLoopback()) {
		return host
	}
	encaminhado := r.Header.Values("X-Forwarded-For")
	if len(encaminhado) == 0 {
		return host
	}
	partes := strings.Split(encaminhado[len(encaminhado)-1], ",")
	if ultimo := strings.TrimSpace(partes[len(partes)-1]); net.ParseIP(ultimo) != nil {
		return ultimo
	}
	return host
}
