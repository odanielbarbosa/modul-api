#!/usr/bin/env bash
# Põe o backup da pilha Go no cron da VPS, ao lado do backup do Java (/etc/cron.d/modul-backup, que não é tocado):
#   03:30 UTC todo dia   backup.sh          (depois do backup do Java, das 03:15)
#   05:00 UTC domingo    testar-restore.sh  (depois do teste do Java, das 04:30)
# Logs em /var/log/modul-api-backup.log e /var/log/modul-api-restore.log, com rotação mensal.
#
#   bash /opt/modul-api/deploy/backup/instalar-cron.sh            instala (ou reinstala, igual)
#   bash /opt/modul-api/deploy/backup/instalar-cron.sh --remover  tira do cron
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root

CRON=/etc/cron.d/modul-api-backup
ROTACAO=/etc/logrotate.d/modul-api-backup

if [ "${1:-}" = --remover ]; then
	rm -f "$CRON" "$ROTACAO"
	log "backup da pilha Go fora do cron ($CRON apagado)"
	exit 0
fi

command -v age > /dev/null || erro "falta o age (o backup do Java já usa: apt install age)"
command -v rclone > /dev/null || erro "falta o rclone (apt install rclone)"
[ -n "$(config AGE_PUBKEY)" ] || erro "AGE_PUBKEY não está no $MODUL_ENV_FILE nem no $MODUL_API_ENV"
[ -n "$(config AGE_RESTORE_IDENTITY)" ] || log "aviso: sem AGE_RESTORE_IDENTITY o teste semanal de restauração falha"

cat > "$CRON" << EOF
# Backup da pilha Go do Modul (modul-api, deploy/backup). Instalado por $0.
SHELL=/bin/bash
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
30 3 * * * root bash $DIR_DEPLOY/backup/backup.sh >> /var/log/modul-api-backup.log 2>&1
0 5 * * 0 root bash $DIR_DEPLOY/backup/testar-restore.sh >> /var/log/modul-api-restore.log 2>&1
EOF
chmod 644 "$CRON"
cat > "$ROTACAO" << 'EOF'
/var/log/modul-api-backup.log /var/log/modul-api-restore.log {
    monthly
    rotate 12
    compress
    missingok
    notifempty
}
EOF
log "cron instalado em $CRON:"
grep -v '^#' "$CRON"
