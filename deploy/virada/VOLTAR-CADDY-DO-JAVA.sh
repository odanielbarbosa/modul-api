#!/usr/bin/env bash
# ============================================================================================================
#  VOLTAR ATRÁS do passo 6 (docs/VIRADA.md, "Caddy no modul-api"). NÃO É PARA RODAR "POR GARANTIA".
#  Só quando, DEPOIS do 06-caddy-para-o-modul-api.sh terminar com "ok", algum site parou de funcionar por
#  causa do Caddy novo. Se o 06 falhou, ele mesmo já devolveu o Caddy do Java: não há nada a voltar.
# ============================================================================================================
#
#   bash /opt/modul-api/deploy/virada/VOLTAR-CADDY-DO-JAVA.sh --confirmar
#
# Tira do ar o Caddy deste repositório e recria o do compose do Java como ele estava depois da virada:
# /opt/modul/docker-compose.prod.yml (não editado) + a sobreposição deploy/caddy/caddy-go.yml (/api para o Go). Poucos segundos
# fora do ar. Não mexe na API, nos fronts, nos dados nem nos certificados (os volumes são os mesmos). Se o Caddy do
# Java não subir, põe de volta o deste repositório. Sem o --confirmar, só explica e sai.
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
exigir_env_go

if [ "${1:-}" != --confirmar ]; then
	log "isto TIRA DO AR o Caddy do modul-api e recria o do compose do Java (com a /api no Go)."
	log "Só faz sentido se um site quebrou por causa do Caddy novo. Para seguir: bash $0 --confirmar"
	exit 1
fi

SOBREPOSICAO="$DIR_DEPLOY/caddy/caddy-go.yml"
compose_java() { docker compose -f "$MODUL_DIR/docker-compose.prod.yml" -f "$SOBREPOSICAO" --project-directory "$MODUL_DIR" "$@"; }

dono=$(dono_do_caddy)
[ "$dono" = modul-api ] || erro "o $CADDY_CONTAINER no ar não é o do modul-api ('$dono'): não há o que voltar, nada foi feito"
[ -f "$MODUL_DIR/docker-compose.prod.yml" ] && [ -f "$MODUL_ENV_FILE" ] \
	|| erro "não achei o compose do Java em $MODUL_DIR (docker-compose.prod.yml e .env): nada foi feito"
compose_java config -q 2> /dev/null || erro "o compose do Java com a sobreposição não é válido: nada foi feito"
compose_java config | grep -q 'reverse_proxy modul-api:8081' \
	|| erro "o Caddyfile do Java com a sobreposição não manda a /api para o Go: nada foi feito"
# Um container velho do Caddy do Java parado (de uma troca interrompida) atrapalharia o recriar.
if docker inspect "$CADDY_DO_JAVA_GUARDADO" > /dev/null 2>&1; then
	docker rm "$CADDY_DO_JAVA_GUARDADO" > /dev/null
fi

log "tirando do ar o Caddy do modul-api"
compose_go --profile caddy rm -sf caddy
log "recriando o Caddy do compose do Java (com a sobreposição: /api no Go)"
if ! compose_java up -d --no-deps --force-recreate caddy; then
	log "o Caddy do Java não subiu; pondo de volta o do modul-api"
	docker rm -f "$CADDY_CONTAINER" > /dev/null 2>&1 || true
	compose_go --profile caddy up -d --no-deps caddy
	erro "o Caddy do Java não subiu (acima); o do modul-api voltou ao ar"
fi
sleep 3
if [ "$(dono_do_caddy)" != java ] || [ "$(destino_do_caddy)" != go ]; then
	erro "o $CADDY_CONTAINER não ficou como esperado: docker logs $CADDY_CONTAINER"
fi
log "ok: o Caddy no ar é de novo o do compose do Java, com a /api no Go."
log "Confira: bash $DIR_DEPLOY/virada/conferir.sh  — e anote o que deu errado antes de rodar o 06 de novo."
