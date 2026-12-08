#!/usr/bin/env bash
# Conferência da pilha Go (docs/VIRADA.md, "Checklist"): pode rodar quantas vezes quiser, não muda nada.
#
#   bash /opt/modul-api/deploy/virada/conferir.sh
#
# Mostra: estado dos containers, /saude/pronto da API (pela rede interna), para onde o Caddy manda a /api, a
# contagem de itens por tabela (pelo /exportar, numa pasta temporária), a quantidade de arquivos no Garage, a
# memória de cada container e, se o Caddy já aponta para o Go, a resposta pública de https://<DOMAIN>/api/auth/opcoes
# e o redirecionamento do console. para https://<OPERACAO_DOMAIN>/console/.
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_env_go
garantir_ferramentas

problemas=0
falha() {
	log "PROBLEMA: $*"
	problemas=$((problemas + 1))
}

log "containers:"
compose_go ps --format 'table {{.Name}}\t{{.Status}}'
for c in modul-dynamodb modul-api; do
	estado=$(docker inspect -f '{{.State.Health.Status}}' "$c" 2> /dev/null || echo ausente)
	[ "$estado" = healthy ] || falha "$c: $estado"
done

saude=$(docker run --rm --network "$REDE_INTERNA" "$IMAGEM_FERRAMENTAS" curl -sS -m 10 http://modul-api:8082/saude/pronto || true)
log "/saude/pronto: ${saude:-sem resposta}"
grep -q '"UP"' <<< "$saude" || falha "a API não está pronta"

destino=$(destino_do_caddy)
log "o Caddy manda a /api para: $destino"

IMAGEM_API=$(imagem_da_api)
if [ -n "$IMAGEM_API" ]; then
	log "itens por tabela ($IMAGEM_API):"
	vol="modul-api-conferir-$$"
	docker volume create "$vol" > /dev/null
	docker run --rm -v "$vol:/r" "$IMAGEM_FERRAMENTAS" install -d -o 65532 -g 65532 /r/x
	docker run --rm --network "$REDE_INTERNA" -v "$vol:/r" -e DYNAMODB_ENDPOINT=http://dynamodb:8000 \
		--entrypoint /exportar "$IMAGEM_API" -saida /r/x | sed 's/^/    /' || falha "não consegui contar as tabelas"
	docker volume rm -f "$vol" > /dev/null
fi

export RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY
RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID="$(config MODUL_S3_CHAVE)"
RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY="$(config MODUL_S3_SEGREDO)"
arquivos=$(docker run --rm --network "$REDE_INTERNA" \
	-e RCLONE_CONFIG_GARAGE_TYPE=s3 -e RCLONE_CONFIG_GARAGE_PROVIDER=Other \
	-e RCLONE_CONFIG_GARAGE_ENDPOINT=http://s3:3900 -e RCLONE_CONFIG_GARAGE_REGION=sa-east-1 \
	-e RCLONE_CONFIG_GARAGE_FORCE_PATH_STYLE=true \
	-e RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID -e RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY \
	"$IMAGEM_FERRAMENTAS" rclone lsf -R --files-only garage:modul) || falha "não consegui listar o Garage"
log "arquivos no Garage: $(grep -c . <<< "$arquivos" || true)"

log "memória:"
docker stats --no-stream --format '    {{.Name}}: {{.MemUsage}}' modul-dynamodb modul-s3 modul-api || true

if [ "$destino" = go ]; then
	dominio=$(env_get "$MODUL_API_ENV" DOMAIN)
	publico=$(curl -sS -m 15 -o /dev/null -w '%{http_code}' "https://$dominio/api/auth/opcoes" || true)
	log "https://$dominio/api/auth/opcoes: HTTP $publico"
	[ "$publico" = 200 ] || falha "a /api pública não respondeu 200"

	# O console. só redireciona (308) para as telas do console no modul-operacao.
	operacao=$(env_get "$MODUL_API_ENV" OPERACAO_DOMAIN)
	operacao="${operacao:-operacao.modulai.com.br}"
	console=$(env_get "$MODUL_API_ENV" CONSOLE_DOMAIN)
	console="${console:-console.modulai.com.br}"
	redir=$(curl -sS -m 15 -o /dev/null -w '%{http_code} %{redirect_url}' "https://$console/" || true)
	log "https://$console/: HTTP $redir"
	[ "$redir" = "308 https://$operacao/console/" ] \
		|| falha "o console. não redireciona (308) para https://$operacao/console/ (Caddyfile antigo? bash $DIR_DEPLOY/virada/06-caddy-para-o-modul-api.sh)"
fi

if [ "$problemas" -gt 0 ]; then
	erro "$problemas problema(s) acima"
fi
log "ok"
