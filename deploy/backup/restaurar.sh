#!/usr/bin/env bash
# Restaura um backup da pilha Go NA PRODUÇÃO (VPS perdida, banco corrompido). Para o que estiver gravando, troca o
# arquivo do DynamoDB Local pelo do backup e devolve os arquivos ao Garage. Antes de usar, rode o testar-restore.sh
# com o mesmo arquivo: ele prova que o backup sobe, sem tocar na produção.
#
#   bash /opt/modul-api/deploy/backup/restaurar.sh <modul-api-AAAAMMDD-HHMM.tar.gz.age> --confirmar
#
# - AGE_IDENTITY: arquivo da chave privada que abre o backup (padrão: AGE_RESTORE_IDENTITY do .env);
# - o banco atual NÃO é apagado: fica no mesmo volume como shared-local-instance.db.antes-<data> (para voltar, pare
#   a pilha e renomeie de volta);
# - os arquivos do backup são copiados para o bucket sem apagar os que já estão lá;
# - tudo o que foi gravado depois do backup se perde (o RPO é de 24 h).
set -Eeuo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"

ARQ="${1:-}"
[ -f "$ARQ" ] && [ "${2:-}" = --confirmar ] || erro "uso: restaurar.sh <arquivo.tar.gz.age> --confirmar (TROCA o banco de produção)"
exigir_env_go
IDENTIDADE="${AGE_IDENTITY:-$(config AGE_RESTORE_IDENTITY)}"
[ -r "$IDENTIDADE" ] || erro "defina AGE_IDENTITY com o arquivo da chave privada do age"
TS=$(date +%Y%m%d-%H%M%S)
TRABALHO="modul-api-restaurar-$TS"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"; docker volume rm -f "$TRABALHO" > /dev/null 2>&1 || true' EXIT

log "decifrando $(basename "$ARQ")"
age -d -i "$IDENTIDADE" -o "$TMP/backup.tar.gz" "$ARQ"
garantir_ferramentas
docker volume create "$TRABALHO" > /dev/null
docker run --rm -i -v "$TRABALHO:/r" "$IMAGEM_FERRAMENTAS" tar -xzf - -C /r < "$TMP/backup.tar.gz"
docker run --rm -v "$TRABALHO:/r" "$IMAGEM_FERRAMENTAS" sh -euc '
	ok=$(sqlite3 /r/dynamodb.db "PRAGMA integrity_check"); [ "$ok" = ok ] || { echo "backup corrompido: $ok"; exit 1; }'

log "parando a API e o DynamoDB"
compose_go stop api dynamodb
docker run --rm -v "$TRABALHO:/r" -v "$VOLUME_DYNAMODB:/d" -e TS="$TS" "$IMAGEM_FERRAMENTAS" sh -euc '
	if [ -f /d/shared-local-instance.db ]; then mv /d/shared-local-instance.db "/d/shared-local-instance.db.antes-$TS"; fi
	cp /r/dynamodb.db /d/shared-local-instance.db'
log "banco trocado (o anterior ficou como shared-local-instance.db.antes-$TS no volume $VOLUME_DYNAMODB)"

compose_go up -d --wait dynamodb s3
export RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY
RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID="$(config MODUL_S3_CHAVE)"
RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY="$(config MODUL_S3_SEGREDO)"
log "devolvendo os arquivos ao Garage"
docker run --rm --network "$REDE_INTERNA" -v "$TRABALHO:/r" \
	-e RCLONE_CONFIG_GARAGE_TYPE=s3 -e RCLONE_CONFIG_GARAGE_PROVIDER=Other \
	-e RCLONE_CONFIG_GARAGE_ENDPOINT=http://s3:3900 -e RCLONE_CONFIG_GARAGE_REGION=sa-east-1 \
	-e RCLONE_CONFIG_GARAGE_FORCE_PATH_STYLE=true \
	-e RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID -e RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY \
	"$IMAGEM_FERRAMENTAS" rclone copy --retries 10 /r/arquivos garage:modul

log "subindo a API"
compose_go up -d --wait api
log "ok: restaurado de $(basename "$ARQ"). Confira com: bash $DIR_DEPLOY/virada/conferir.sh"
