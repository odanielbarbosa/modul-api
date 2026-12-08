#!/usr/bin/env bash
# Funções comuns dos scripts da VPS (deploy/virada, deploy/backup). Incluído com ". lib.sh"; não roda sozinho.
#
# Variáveis (todas com padrão para a VPS; os testes locais trocam):
#   MODUL_API_DIR   pasta da pilha Go (padrão /opt/modul-api; o .env fica nela e esta pasta deploy/ em deploy/)
#   MODUL_API_ENV   o .env da pilha Go (padrão $MODUL_API_DIR/.env)
#   MODUL_DIR       pasta do compose antigo (padrão /opt/modul): ainda sobe os fronts; o Java foi apagado em 08/12/2026
#   MODUL_ENV_FILE  o .env dessa pasta (padrão $MODUL_DIR/.env): chaves do age e destino offsite do backup
# shellcheck shell=bash

DIR_DEPLOY="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MODUL_API_DIR="${MODUL_API_DIR:-/opt/modul-api}"
MODUL_API_ENV="${MODUL_API_ENV:-$MODUL_API_DIR/.env}"
MODUL_DIR="${MODUL_DIR:-/opt/modul}"
MODUL_ENV_FILE="${MODUL_ENV_FILE:-$MODUL_DIR/.env}"
COMPOSE_GO="$DIR_DEPLOY/docker-compose.prod.yml"
IMAGEM_FERRAMENTAS=modul-api-ferramentas:local
# Usados pelos scripts que incluem este arquivo.
# shellcheck disable=SC2034
REDE_INTERNA=modul-api-interna
# shellcheck disable=SC2034
VOLUME_DYNAMODB=modul-api-dynamodb
# shellcheck disable=SC2034
VOLUME_S3=modul-api-s3

log() { printf '[%s %s] %s\n' "$(basename "$0" .sh)" "$(date +%H:%M:%S)" "$*"; }
erro() {
	printf '[%s %s] ERRO: %s\n' "$(basename "$0" .sh)" "$(date +%H:%M:%S)" "$*" >&2
	exit 1
}

# Valor de uma chave num .env, sem executar o arquivo (aspas externas removidas; a última linha vence, como no
# compose). Vazio se não existir. Nunca imprima o resultado: pode ser segredo.
env_get() {
	local arquivo="$1" chave="$2" linha
	[ -f "$arquivo" ] || return 0
	linha=$(grep -E "^[[:space:]]*$chave=" "$arquivo" | tail -n 1 | tr -d '\r') || true
	linha="${linha#*=}"
	case "$linha" in
		\"*\") linha="${linha:1:${#linha}-2}" ;;
		\'*\') linha="${linha:1:${#linha}-2}" ;;
		*) linha="${linha%% #*}" ;;
	esac
	printf '%s' "$linha"
}

# Chave do .env da pilha Go; sem ela, a do .env do Java (as do backup moram lá).
config() {
	local v
	v=$(env_get "$MODUL_API_ENV" "$1")
	[ -n "$v" ] || v=$(env_get "$MODUL_ENV_FILE" "$1")
	printf '%s' "$v"
}

compose_go() {
	docker compose -f "$COMPOSE_GO" --env-file "$MODUL_API_ENV" "$@"
}

exigir_root() {
	[ "$(id -u)" = 0 ] || erro "rode como root (sudo bash $0)"
}

exigir_env_go() {
	[ -f "$MODUL_API_ENV" ] || erro "$MODUL_API_ENV não existe: rode antes o deploy/virada/01-criar-env.sh"
	local modo
	modo=$(stat -c %a "$MODUL_API_ENV")
	[ "$modo" = 600 ] || erro "$MODUL_API_ENV com modo $modo; deixe 600: chmod 600 $MODUL_API_ENV"
}

# Constrói a imagem das ferramentas (sqlite3, rclone, curl) se ainda não existir.
garantir_ferramentas() {
	if ! docker image inspect "$IMAGEM_FERRAMENTAS" > /dev/null 2>&1; then
		log "construindo a imagem $IMAGEM_FERRAMENTAS (uma vez)"
		docker build -q -t "$IMAGEM_FERRAMENTAS" "$DIR_DEPLOY/ferramentas" > /dev/null
	fi
}

# Imagem da API que está rodando (a mesma tag para o exportar e para o teste de restauração).
imagem_da_api() {
	docker inspect -f '{{.Config.Image}}' modul-api 2> /dev/null || true
}

# Espera a saúde do container ($1) virar healthy, até $2 segundos.
esperar_saudavel() {
	local c="$1" limite="$2" estado=""
	for _ in $(seq 1 "$limite"); do
		estado=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$c" 2> /dev/null || true)
		[ "$estado" = healthy ] && return 0
		sleep 1
	done
	log "$c não ficou saudável em ${limite}s (estado: ${estado:-não existe})"
	return 1
}

# Rede só do Caddy e da API (deploy/docker-compose.prod.yml, rede "borda"). A API saiu da modul_modul-net, onde
# ficam também os containers dos outros projetos da VPS.
# shellcheck disable=SC2034
REDE_DA_BORDA=modul-api-borda

# O container ($1) está na rede ($2)?
na_rede() {
	docker inspect -f '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' "$1" 2> /dev/null | grep -qw -- "$2"
}

# Para onde o Caddy manda a /api hoje: "go", "java" ou "?".
destino_do_caddy() {
	local cfg
	cfg=$(docker exec modul-caddy cat /etc/caddy/Caddyfile 2> /dev/null || true)
	if grep -q 'reverse_proxy modul-api:8081' <<< "$cfg"; then
		echo go
	elif grep -q 'reverse_proxy modul-backend:8081' <<< "$cfg"; then
		echo java
	else
		echo '?'
	fi
}

# Caddy (deploy/virada/06-caddy-para-o-modul-api.sh). O do ar se chama sempre modul-caddy; durante a troca o anterior
# fica parado com outro nome, para o script o devolver sozinho se o novo não servir os sites.
# shellcheck disable=SC2034
CADDY_CONTAINER=modul-caddy
# shellcheck disable=SC2034
CADDY_DO_JAVA_GUARDADO=modul-caddy-java

# De quem é o container ($1, padrão modul-caddy): "modul-api" (este compose), "java" (o compose do Java, projeto
# "modul"), "ausente" ou "?" (outro projeto).
dono_do_caddy() {
	local projeto
	projeto=$(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}}' "${1:-$CADDY_CONTAINER}" 2> /dev/null) \
		|| { echo ausente; return 0; }
	case "$projeto" in
		modul-api-prod) echo modul-api ;;
		modul) echo java ;;
		*) echo '?' ;;
	esac
}

# notificar_console JSON: manda o resumo do backup ou do teste de restauração ao Console de Operação
# (POST /operacao/backups), como o backup do Java. Sem BACKUP_NOTIFICAR_URL (no .env), não faz nada. O token vai pela
# entrada padrão (-H @-), fora da linha de comando (que aparece no ps). Falha só avisa: o backup não para por isso.
notificar_console() {
	local url token
	url="$(config BACKUP_NOTIFICAR_URL)"
	token="$(config BACKUP_NOTIFICAR_TOKEN)"
	[ -n "$url" ] || return 0
	printf '%s\n' "${token:+Authorization: Bearer $token}" \
		| curl -fsS -m 15 -H 'Content-Type: application/json' -H @- --data "$1" "$url" > /dev/null \
		|| log "aviso: falha ao notificar o Console em $url"
}
