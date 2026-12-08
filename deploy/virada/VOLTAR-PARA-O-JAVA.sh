#!/usr/bin/env bash
# VOLTAR ATRÁS da virada (docs/VIRADA.md, "Como voltar atrás"): sobe de novo o Postgres e o Java (parados, mas
# intactos) e recria o modul-caddy SEM a sobreposição: a /api volta para modul-backend:8081. Devolve o backup do Java
# ao cron, se o passo 5 o tirou. A pilha Go continua no ar, sem tráfego, com o que foi gravado nela.
#
#   bash /opt/modul-api/deploy/virada/VOLTAR-PARA-O-JAVA.sh
#
# ATENÇÃO: o que os usuários gravaram no Go depois da virada NÃO volta para o Postgres (não há cópia de volta). Anote
# o horário da virada e avise quem lançou algo nesse intervalo.
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
exigir_caddy_do_java
cd "$MODUL_DIR"

log "subindo o Postgres e o Java"
docker start "$PG_CONTAINER" > /dev/null
esperar_saudavel "$PG_CONTAINER" 120 || erro "o modul-postgres não ficou saudável (docker logs modul-postgres)"
docker start "$BACKEND_CONTAINER" > /dev/null
esperar_saudavel "$BACKEND_CONTAINER" 240 || erro "o modul-backend não ficou saudável (docker logs modul-backend); o Caddy NÃO foi trocado"

log "recriando o modul-caddy com o compose do Java, sem a sobreposição"
docker compose -f docker-compose.prod.yml up -d --no-deps --force-recreate caddy
sleep 3
[ "$(destino_do_caddy)" = java ] || erro "o Caddy não voltou para o Java: veja docker logs modul-caddy"

GUARDADO=/root/modul-backup.cron.antes-da-virada
if [ -f "$GUARDADO" ] && [ ! -f /etc/cron.d/modul-backup ]; then
	mv "$GUARDADO" /etc/cron.d/modul-backup
	log "backup do Java de volta ao cron"
fi
log "ok: a /api voltou para o Java. A pilha Go segue no ar sem tráfego (pare com: docker stop modul-api)"
