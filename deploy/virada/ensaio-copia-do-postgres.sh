#!/usr/bin/env bash
# Ensaio da virada (docs/VIRADA.md): restaura o backup mais recente do Java (/var/backups/modul/modul-*.dump.age, o
# do cron das 03:15) num banco DESCARTÁVEL do próprio modul-postgres, para o cmd/migrar ler dele em vez da produção
# (docs/VIRADA-DADOS.md). Usa o restaurar-dump.sh do Java, que recusa o banco de produção.
#
#   bash /opt/modul-api/deploy/virada/ensaio-copia-do-postgres.sh            cria/recria o banco modul_ensaio_go
#   bash /opt/modul-api/deploy/virada/ensaio-copia-do-postgres.sh --apagar   apaga o banco do ensaio
#
# A chave que abre o dump é a de restore (AGE_RESTORE_IDENTITY do /opt/modul/.env), a mesma do teste semanal do Java.
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root

BANCO=modul_ensaio_go
USUARIO=$(env_get "$MODUL_ENV_FILE" DB_USERNAME)
[ -n "$USUARIO" ] || erro "DB_USERNAME não está no $MODUL_ENV_FILE"
[ "$BANCO" != "$(env_get "$MODUL_ENV_FILE" DB_NAME)" ] || erro "recusado: $BANCO é o banco de produção"

if [ "${1:-}" = --apagar ]; then
	docker exec "$PG_CONTAINER" dropdb -U "$USUARIO" --if-exists --force "$BANCO"
	log "ok: banco $BANCO apagado"
	exit 0
fi

DUMPS="$(env_get "$MODUL_ENV_FILE" BACKUP_DIR)"
DUMPS="${DUMPS:-/var/backups/modul}"
ARQ=$(find "$DUMPS" -maxdepth 1 -name 'modul-*.dump.age' | sort | tail -n 1)
[ -n "$ARQ" ] || erro "nenhum modul-*.dump.age em $DUMPS (rode o backup do Java: bash $MODUL_DIR/backup/backup.sh)"
IDENTIDADE=$(env_get "$MODUL_ENV_FILE" AGE_RESTORE_IDENTITY)
[ -r "$IDENTIDADE" ] || erro "AGE_RESTORE_IDENTITY (chave de restore) não está legível: veja o deploy/backup/README.md do modul-backend"

log "restaurando $(basename "$ARQ") em $BANCO (do $PG_CONTAINER)"
AGE_IDENTITY="$IDENTIDADE" PG_CONTAINER="$PG_CONTAINER" bash "$MODUL_DIR/backup/restaurar-dump.sh" "$ARQ" "$BANCO" | tail -n 5
log "ok: cópia da produção em $BANCO. Agora o cmd/migrar lendo dele (docs/VIRADA-DADOS.md)."
log "no fim do ensaio: bash $0 --apagar"
