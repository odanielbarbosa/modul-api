#!/usr/bin/env bash
# Cópia Postgres → DynamoDB e S3 do Go (docs/VIRADA-DADOS.md), com o /migrar que já vem na imagem da API.
#
#   bash /opt/modul-api/deploy/virada/migrar.sh ensaio --seco     lê o banco do ensaio (modul_ensaio_go) sem gravar
#   bash /opt/modul-api/deploy/virada/migrar.sh ensaio            copia o banco do ensaio para a pilha Go
#   bash /opt/modul-api/deploy/virada/migrar.sh producao --seco   lê o banco de produção sem gravar
#   bash /opt/modul-api/deploy/virada/migrar.sh producao          a cópia final (com o Java congelado: 03-congelar-java)
#
# Outros argumentos vão direto para o /migrar (ex.: --modulo financeiro, --empresa <uuid>). O container de passagem
# entra na rede interna do Go (dynamodb, s3) e na do Java (postgres), com a pasta de arquivos do Java só leitura.
# O relatório fica em /var/lib/modul-backup/migrar-<data>.txt. Sai com o código do /migrar: 0 confere, 1 divergência,
# 2 erro.
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
exigir_env_go

case "${1:-}" in
	ensaio) BANCO=modul_ensaio_go ;;
	producao) BANCO=$(env_get "$MODUL_ENV_FILE" DB_NAME) ;;
	*) erro "uso: bash $0 ensaio|producao [--seco] [--modulo ...] [--empresa ...]" ;;
esac
shift
[ -n "$BANCO" ] || erro "DB_NAME não está no $MODUL_ENV_FILE"

USUARIO=$(env_get "$MODUL_ENV_FILE" DB_USERNAME)
SENHA=$(env_get "$MODUL_ENV_FILE" DB_PASSWORD)
[ -n "$USUARIO" ] && [ -n "$SENHA" ] || erro "DB_USERNAME/DB_PASSWORD não estão no $MODUL_ENV_FILE"
REDE_JAVA="$(config CADDY_REDE)"
REDE_JAVA="${REDE_JAVA:-modul_modul-net}"
VOLUME_ARQUIVOS="${VOLUME_ARQUIVOS:-modul_modul-arquivos}"
docker volume inspect "$VOLUME_ARQUIVOS" > /dev/null 2>&1 || erro "volume $VOLUME_ARQUIVOS (arquivos do Java) não existe"
docker network inspect "$REDE_INTERNA" > /dev/null 2>&1 || erro "a pilha Go não está de pé: rode antes o 02-subir.sh"

IMAGEM=$(imagem_da_api)
[ -n "$IMAGEM" ] || IMAGEM="ghcr.io/odanielbarbosa/modul-api:$(config API_TAG)"
IMAGEM="${IMAGEM%:}"

# As variáveis vão num arquivo 600 apagado na saída: a senha nunca aparece na linha de comando nem no log.
ARQ_ENV=$(mktemp)
chmod 600 "$ARQ_ENV"
NOME=modul-migrar
trap 'rm -f "$ARQ_ENV"; docker rm -f "$NOME" > /dev/null 2>&1 || true' EXIT
senha_dsn=${SENHA//\\/\\\\}
senha_dsn=${senha_dsn//\'/\\\'}
{
	printf "DATABASE_URL=host=%s port=5432 dbname=%s user=%s password='%s' sslmode=disable\n" "$PG_CONTAINER" "$BANCO" "$USUARIO" "$senha_dsn"
	printf 'DYNAMODB_ENDPOINT=http://dynamodb:8000\n'
	printf 'MODUL_S3_ENDPOINT=http://s3:3900\n'
	printf 'MODUL_S3_CHAVE=%s\n' "$(config MODUL_S3_CHAVE)"
	printf 'MODUL_S3_SEGREDO=%s\n' "$(config MODUL_S3_SEGREDO)"
	printf 'MODUL_ARQUIVOS_DIR=/dados/arquivos\n'
	for v in AWS_REGION MODUL_TABELA_PREFIXO MODUL_S3_BUCKET MODUL_S3_REGIAO; do
		valor=$(config "$v")
		[ -z "$valor" ] || printf '%s=%s\n' "$v" "$valor"
	done
} > "$ARQ_ENV"

docker rm -f "$NOME" > /dev/null 2>&1 || true
# Como root: os arquivos do Java só o usuário dele lê (o nonroot da imagem leva "permission denied"). A pasta vai só
# leitura e o container é de passagem.
docker create --name "$NOME" --user 0:0 --network "$REDE_INTERNA" --env-file "$ARQ_ENV" \
	-v "$VOLUME_ARQUIVOS":/dados/arquivos:ro --entrypoint /migrar "$IMAGEM" "$@" > /dev/null
docker network connect "$REDE_JAVA" "$NOME"

mkdir -p /var/lib/modul-backup
RELATORIO="/var/lib/modul-backup/migrar-$(date +%F-%H%M%S).txt"
log "migrar no banco $BANCO ($*), imagem $IMAGEM; relatório em $RELATORIO"
set +e
docker start -a "$NOME" 2>&1 | tee "$RELATORIO"
codigo=${PIPESTATUS[0]}
set -e
case "$codigo" in
	0) log "ok: tudo confere" ;;
	1) log "DIVERGÊNCIA: leia o relatório antes de seguir" ;;
	*) log "ERRO ($codigo): leia o relatório" ;;
esac
exit "$codigo"
