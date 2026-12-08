#!/usr/bin/env bash
# Passo 4 da virada (docs/VIRADA.md): manda a /api/* dos três domínios para a API Go. Recria o modul-caddy com o
# compose do Java (/opt/modul/docker-compose.prod.yml, que NÃO é editado) mais a sobreposição deploy/caddy/caddy-go.yml.
#
#   bash /opt/modul-api/deploy/virada/04-caddy-para-o-go.sh
#
# Antes de trocar, confere: a API Go saudável e alcançável pelo Caddy; que a única diferença entre o Caddyfile de hoje
# e o novo é modul-backend:8081 → modul-api:8081 (se o compose do Java mudou desde que a sobreposição foi feita, para
# aqui); e o Caddyfile novo passa no "caddy validate". O Caddy fica fora por 1 a 2 segundos ao ser recriado.
#
# VOLTAR ATRÁS:   bash /opt/modul-api/deploy/virada/VOLTAR-PARA-O-JAVA.sh
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
exigir_caddy_do_java
exigir_env_go
SOBREPOSICAO="$DIR_DEPLOY/caddy/caddy-go.yml"
cd "$MODUL_DIR"

esperar_saudavel modul-api 10 || erro "a API Go não está saudável (bash $DIR_DEPLOY/virada/conferir.sh)"
docker exec modul-caddy wget -q -O /dev/null -T 5 http://modul-api:8081/auth/opcoes \
	|| erro "o Caddy não alcança modul-api:8081 (a API está na rede do Caddy?)"

garantir_ferramentas
atual=$(docker compose -f docker-compose.prod.yml config)
novo=$(docker compose -f docker-compose.prod.yml -f "$SOBREPOSICAO" config)
[ "$(grep -c 'reverse_proxy modul-backend:8081' <<< "$atual")" = 3 ] \
	|| erro "esperava 3 'reverse_proxy modul-backend:8081' no Caddyfile de hoje (o compose do Java mudou?)"
esperado="${atual//reverse_proxy modul-backend:8081/reverse_proxy modul-api:8081}"
if ! diff <(printf '%s\n' "$esperado") <(printf '%s\n' "$novo"); then
	erro "o Caddyfile novo difere do atual em mais do que a /api (diff acima): refaça o deploy/caddy/caddy-go.yml"
fi
docker compose -f docker-compose.prod.yml -f "$SOBREPOSICAO" config --format json \
	| docker run --rm -i "$IMAGEM_FERRAMENTAS" jq -r .configs.caddyfile.content \
	| docker exec -i modul-caddy sh -c 'cat > /tmp/Caddyfile.go && caddy validate --adapter caddyfile --config /tmp/Caddyfile.go' \
	|| erro "o Caddyfile novo não passou no caddy validate"

log "recriando o modul-caddy com a /api para o Go"
docker compose -f docker-compose.prod.yml -f "$SOBREPOSICAO" up -d --no-deps --force-recreate caddy
sleep 3
[ "$(destino_do_caddy)" = go ] || erro "o Caddy não ficou apontando para o Go: rode o VOLTAR-PARA-O-JAVA.sh"
log "ok: a /api agora vai para o Go. Confira: bash $DIR_DEPLOY/virada/conferir.sh"
log "VOLTAR ATRÁS: bash $DIR_DEPLOY/virada/VOLTAR-PARA-O-JAVA.sh"
