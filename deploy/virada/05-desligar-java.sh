#!/usr/bin/env bash
# Passo 5 da virada, depois da conferência com a /api no Go (docs/VIRADA.md): para o Postgres (o Java já está parado
# desde o passo 3), tira o backup do Java do cron (ele falharia toda noite com o Postgres parado) e põe o da pilha Go,
# rodando já um backup e o teste de restauração. Os containers e volumes do Java ficam INTACTOS por 30 dias.
#
#   bash /opt/modul-api/deploy/virada/05-desligar-java.sh
#
# VOLTAR ATRÁS:   bash /opt/modul-api/deploy/virada/VOLTAR-PARA-O-JAVA.sh  (sobe o Postgres e o Java e devolve o cron)
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
[ "$(destino_do_caddy)" = go ] || erro "o Caddy ainda manda a /api para o Java: este passo é depois do 04"

CRON_JAVA=/etc/cron.d/modul-backup
GUARDADO=/root/modul-backup.cron.antes-da-virada
docker stop "$BACKEND_CONTAINER" "$PG_CONTAINER" > /dev/null 2>&1 || true
log "modul-backend e modul-postgres parados (containers e volumes intactos)"
if [ -f "$CRON_JAVA" ]; then
	mv "$CRON_JAVA" "$GUARDADO"
	log "backup do Java fora do cron (guardado em $GUARDADO; o VOLTAR-PARA-O-JAVA.sh devolve)"
fi
bash "$DIR_DEPLOY/backup/instalar-cron.sh"
log "primeiro backup da pilha Go"
bash "$DIR_DEPLOY/backup/backup.sh"
log "teste de restauração desse backup"
bash "$DIR_DEPLOY/backup/testar-restore.sh"
log "ok. Lembrete: desligar o deploy automático do Java no GitHub (docs/VIRADA.md, passo 5)"
