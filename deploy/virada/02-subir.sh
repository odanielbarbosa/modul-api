#!/usr/bin/env bash
# Passo 2 da virada (docs/VIRADA.md): sobe a pilha Go (DynamoDB Local, Garage e API) AO LADO do Java, sem tráfego: o
# Caddy continua mandando a /api para o Java até o passo 4. Também serve para atualizar a API depois.
#
#   bash /opt/modul-api/deploy/virada/02-subir.sh            a versão do API_TAG do .env
#   bash /opt/modul-api/deploy/virada/02-subir.sh <sha>      grava API_TAG=<sha> no .env e sobe essa versão
#
# A imagem vem do GHCR (ghcr.io/odanielbarbosa/modul-api). Se o pull pedir login (pacote privado), veja
# docs/VIRADA.md, "Pré-requisitos".
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
exigir_env_go

if [ -n "${1:-}" ]; then
	[[ "$1" =~ ^[0-9a-f]{40}$ ]] || erro "use o SHA completo do commit (40 caracteres)"
	sed -i '/^[[:space:]]*API_TAG=/d' "$MODUL_API_ENV"
	echo "API_TAG=$1" >> "$MODUL_API_ENV"
fi
log "versão: ghcr.io/odanielbarbosa/modul-api:$(env_get "$MODUL_API_ENV" API_TAG)"

REDE=$(env_get "$MODUL_API_ENV" CADDY_REDE)
REDE="${REDE:-modul_modul-net}"
docker network inspect "$REDE" > /dev/null 2>&1 || erro "a rede $REDE (do Caddy do Java) não existe"
compose_go config -q

garantir_ferramentas
compose_go pull dynamodb s3
IMAGEM="ghcr.io/odanielbarbosa/modul-api:$(env_get "$MODUL_API_ENV" API_TAG)"
if ! docker pull -q "$IMAGEM" > /dev/null; then
	# Tag de SHA é imutável: se ela já está na VPS, serve. "latest" velho, não.
	if [[ "$IMAGEM" != *:latest ]] && docker image inspect "$IMAGEM" > /dev/null 2>&1; then
		log "aviso: o pull falhou; uso a $IMAGEM que já está na VPS"
	else
		erro "não consegui baixar $IMAGEM (pacote privado? docs/VIRADA.md, Pré-requisitos)"
	fi
fi
# A API agora fica só na rede da borda: com o Caddy que já manda a /api para o Go e ainda fora dela, subir a API
# deixaria a /api sem destino. O 06 recria o Caddy nas duas redes (e cria a da borda) sem tirar a API do ar.
if [ "$(destino_do_caddy)" = go ] && ! na_rede "$CADDY_CONTAINER" "$REDE_DA_BORDA"; then
	erro "o Caddy ainda não está na rede $REDE_DA_BORDA: rode antes o bash $DIR_DEPLOY/virada/06-caddy-para-o-modul-api.sh e depois este de novo"
fi
compose_go up -d --wait --wait-timeout 180 dynamodb s3 api
compose_go ps
log "pilha Go no ar. O Caddy manda a /api para: $(destino_do_caddy)"
log "confira com: bash $DIR_DEPLOY/virada/conferir.sh"
