#!/usr/bin/env bash
# Migra os dados gravados para os nomes do produto (docs/NOMES.md, seções 5 e 6) com o /renomear da imagem NOVA da
# API. Roda com a API parada (docker stop modul-api) e o DynamoDB no ar, antes de subir a versão nova:
#
#   bash /opt/modul-api/deploy/renomear.sh <sha> --seco    só mostra o que muda (nada é gravado)
#   bash /opt/modul-api/deploy/renomear.sh <sha>           grava e mostra o mesmo resumo
#
# <sha> = o SHA completo da versão nova (a mesma que vai no 02-subir.sh depois). O container de passagem entra só na
# rede interna da pilha Go (fala com o dynamodb:8000). O resumo fica também em /var/lib/modul-backup/renomear-<data>.txt.
# Sai com o código do /renomear: 0 = ok; 1 = erro ou conflito (veja as linhas CONFLITO no resumo).
set -euo pipefail
# shellcheck source=SCRIPTDIR/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
exigir_root
exigir_env_go

SHA="${1:-}"
[[ "$SHA" =~ ^[0-9a-f]{40}$ ]] || erro "uso: bash $0 <sha completo da versão nova> [--seco]"
shift
case "${1:-}" in
	"" | --seco) ;;
	*) erro "depois do sha, só --seco (ou nada)" ;;
esac
if [ "$(docker inspect -f '{{.State.Running}}' modul-api 2> /dev/null || true)" = true ]; then
	erro "a API ainda está no ar: pare antes com docker stop modul-api"
fi
docker network inspect "$REDE_INTERNA" > /dev/null 2>&1 || erro "a rede $REDE_INTERNA não existe: a pilha Go está de pé?"

IMAGEM="ghcr.io/odanielbarbosa/modul-api:$SHA"
if ! docker image inspect "$IMAGEM" > /dev/null 2>&1; then
	docker pull -q "$IMAGEM" > /dev/null || erro "não consegui baixar $IMAGEM (docs/VIRADA.md, Pré-requisitos)"
fi
EXTRAS=()
for v in AWS_REGION MODUL_TABELA_PREFIXO; do
	valor=$(config "$v")
	[ -z "$valor" ] || EXTRAS+=(-e "$v=$valor")
done

mkdir -p /var/lib/modul-backup
RELATORIO="/var/lib/modul-backup/renomear-$(date +%F-%H%M%S).txt"
log "renomear ${1:-(gravando)} com $IMAGEM; resumo em $RELATORIO"
set +e
docker run --rm --network "$REDE_INTERNA" -e DYNAMODB_ENDPOINT=http://dynamodb:8000 "${EXTRAS[@]}" \
	--entrypoint /renomear "$IMAGEM" "$@" 2>&1 | tee "$RELATORIO"
codigo=${PIPESTATUS[0]}
set -e
[ "$codigo" = 0 ] || erro "o renomear terminou com erro ($codigo): veja acima e o $RELATORIO"
log "ok"
