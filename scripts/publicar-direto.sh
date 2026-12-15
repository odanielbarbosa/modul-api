#!/usr/bin/env bash
# Publica a API na VPS direto deste computador, sem o GitHub Actions (README.md, "Publicar"):
#   bash scripts/publicar-direto.sh                confere, compila e publica a main
#   bash scripts/publicar-direto.sh --so-testar    o mesmo com o commit atual, mas só monta a imagem na VPS, vê se o
#                                                  binário roda e a apaga: o que está no ar não muda
#   --sem-testes                                   pula vet e testes (só quando eles já passaram neste commit)
#
# Os testes sobem o DynamoDB Local pelo Testcontainers: o Docker Desktop tem de estar ligado. Na VPS roda o
# deploy/virada/02-subir.sh de sempre; se a versão nova não ficar saudável, a anterior volta sozinha.
# VPS_DESTINO troca o destino do ssh (padrão root@72.60.139.248); URL_API, o endereço do smoke.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

VPS="${VPS_DESTINO:-root@72.60.139.248}"
URL_API="${URL_API:-https://modulai.com.br/api}"
IMAGEM=ghcr.io/odanielbarbosa/modul-api
SUBIR=/opt/modul-api/deploy/virada/02-subir.sh
SO_TESTAR="" SEM_TESTES=""
for opcao in "$@"; do
	case "$opcao" in
		--so-testar) SO_TESTAR=1 ;;
		--sem-testes) SEM_TESTES=1 ;;
		*) echo "opção desconhecida: $opcao" >&2 && exit 1 ;;
	esac
done

log() { printf '[publicar %s] %s\n' "$(date +%H:%M:%S)" "$*"; }
erro() { printf '[publicar] ERRO: %s\n' "$*" >&2 && exit 1; }
vps() { ssh -o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=30 "$VPS" "$@"; }

[ -z "$(git status --porcelain)" ] || erro "há mudanças sem commit: a versão publicada tem de ser a de um commit"
SHA=$(git rev-parse HEAD)
if [ -z "$SO_TESTAR" ]; then
	git fetch -q origin main
	[ "$SHA" = "$(git rev-parse origin/main)" ] || erro "o commit atual não é o último da main (git switch --detach origin/main)"
fi
vps true || erro "sem acesso por ssh a $VPS"

if [ -z "$SEM_TESTES" ]; then
	docker info > /dev/null 2>&1 || erro "ligue o Docker Desktop: os testes usam o DynamoDB Local"
	log "formatação, vet e testes"
	fora=$(gofmt -l .)
	[ -z "$fora" ] || erro "arquivos fora do gofmt: $fora"
	go vet ./...
	MODUL_TESTE_EXIGE_DOCKER=1 go test -count=1 ./...
fi

log "compilando para linux/amd64 (${SHA:0:7})"
CONTEXTO=$(mktemp -d)
trap 'rm -rf "$CONTEXTO"' EXIT
for binario in api exportar renomear; do
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o "$CONTEXTO/$binario" "./cmd/$binario"
done
cp Dockerfile.binarios "$CONTEXTO/Dockerfile"

TAG="$SHA"
[ -z "$SO_TESTAR" ] || TAG="teste-$SHA"
log "mandando para a VPS e montando a imagem"
tar -czf - -C "$CONTEXTO" . | vps "set -e
	pasta=\$(mktemp -d); trap 'rm -rf \"\$pasta\"' EXIT
	tar -xzf - -C \"\$pasta\" --no-same-owner
	docker build -q --pull --build-arg VERSAO=$SHA -t $IMAGEM:$TAG \"\$pasta\""

# "saude" sem servidor responde erro (1): o que importa é o binário rodar (125 a 127 = a imagem não executa).
log "o binário roda na VPS?"
vps "codigo=0; docker run --rm --network none $IMAGEM:$TAG saude > /dev/null 2>&1 || codigo=\$?
	${SO_TESTAR:+docker rmi $IMAGEM:$TAG > /dev/null}
	[ \$codigo -lt 125 ]" || erro "a imagem não executa na VPS. Nada mudou no ar."
if [ -n "$SO_TESTAR" ]; then
	log "teste ok: a imagem monta e executa. Nada mudou no ar."
	exit 0
fi

# A pasta deploy/ da VPS é uma cópia da do repositório (compose e scripts): vai junto, como no scp de antes.
git archive HEAD deploy | vps 'umask 022; tar -xf - -C /opt/modul-api --no-same-owner --no-same-permissions'
ANTERIOR=$(vps "docker inspect -f '{{.Config.Image}}' modul-api" | sed 's/.*://')
log "trocando a versão no ar (${ANTERIOR:0:7} → ${SHA:0:7})"
if ! vps "bash $SUBIR $SHA" < /dev/null; then
	log "a versão nova não subiu: voltando para a ${ANTERIOR:0:7}"
	[[ "$ANTERIOR" =~ ^[0-9a-f]{40}$ ]] || erro "não sei a versão anterior ('$ANTERIOR'): suba à mão com $SUBIR <sha>"
	vps "docker logs --tail 40 modul-api 2>&1 || true; bash $SUBIR $ANTERIOR" < /dev/null \
		|| erro "a volta para $ANTERIOR também falhou: confira a VPS"
	erro "publicação falhou; a ${ANTERIOR:0:7} está no ar de novo"
fi

curl -fsS --max-time 15 --retry 10 --retry-delay 2 --retry-all-errors "$URL_API/auth/opcoes" > /dev/null \
	|| erro "$URL_API não responde: confira. Para voltar, na VPS: bash $SUBIR $ANTERIOR"
log "no ar: ${SHA:0:7}. Para voltar, na VPS: bash $SUBIR $ANTERIOR"
