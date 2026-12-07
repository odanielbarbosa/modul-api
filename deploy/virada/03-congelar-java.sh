#!/usr/bin/env bash
# Passo 3 da virada, já na janela (docs/VIRADA.md): congela o Java para a cópia final. Roda o backup do Java (dump
# cifrado e offsite, o ponto de volta) e PARA o modul-backend: ninguém grava mais no Postgres. O Postgres continua no
# ar para a cópia final (cmd/migrar, docs/VIRADA-DADOS.md). A partir daqui o app mostra "sem conexão" até o passo 4.
#
#   bash /opt/modul-api/deploy/virada/03-congelar-java.sh
#
# VOLTAR ATRÁS (desistir da virada antes do passo 4):   docker start modul-backend
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
[ "$(destino_do_caddy)" = java ] || erro "o Caddy não está mandando a /api para o Java: este passo é antes do 04"
[ -f "$MODUL_DIR/backup/backup.sh" ] || erro "não achei $MODUL_DIR/backup/backup.sh (o backup do Java)"

log "backup do Java (o mesmo do cron das 03:15)"
bash "$MODUL_DIR/backup/backup.sh"
log "parando o modul-backend (o Postgres continua no ar para a cópia final)"
docker stop "$BACKEND_CONTAINER" > /dev/null
log "ok: Java congelado. Próximo: a cópia final (docs/VIRADA-DADOS.md) e depois o 04-caddy-para-o-go.sh"
log "desistir: docker start $BACKEND_CONTAINER"
