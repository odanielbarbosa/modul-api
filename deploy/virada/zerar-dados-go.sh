#!/usr/bin/env bash
# Apaga os dados da pilha Go (o banco do DynamoDB Local e os arquivos do Garage) e sobe tudo vazio. Serve para repetir
# o ensaio e para limpar o ensaio antes da cópia final (docs/VIRADA.md). RECUSA se o Caddy já manda a /api para o Go:
# depois da virada, estes são os dados de produção.
#
#   bash /opt/modul-api/deploy/virada/zerar-dados-go.sh --confirmar
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
exigir_env_go
[ "${1:-}" = --confirmar ] || erro "isto APAGA o banco e os arquivos da pilha Go; para seguir: $0 --confirmar"
destino=$(destino_do_caddy)
[ "$destino" = java ] || erro "o Caddy manda a /api para '$destino', não para o Java: recusado (seriam os dados de produção)"

log "parando a pilha Go e apagando os volumes $VOLUME_DYNAMODB e $VOLUME_S3"
compose_go rm -sf dynamodb s3 api # só estes: o Caddy (se for deste compose) fica
docker volume rm "$VOLUME_DYNAMODB" "$VOLUME_S3" > /dev/null
compose_go up -d --wait --wait-timeout 180 dynamodb s3 api
log "ok: pilha Go no ar, vazia (as tabelas foram criadas na subida da API)"
