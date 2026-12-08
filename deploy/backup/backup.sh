#!/usr/bin/env bash
# Backup da pilha Go (DynamoDB Local + Garage), no mesmo padrão do backup do Java (deploy/backup/backup.sh do
# modul-backend): cifrado com age para as mesmas chaves e copiado com rclone para o mesmo destino offsite. Roda na VPS
# como root, pelo cron instalado pelo instalar-cron.sh (03:30 UTC, depois do backup do Java das 03:15):
#
#   bash /opt/modul-api/deploy/backup/backup.sh
#
# O que vai no arquivo modul-api-AAAAMMDD-HHMM.tar.gz.age (um tar.gz cifrado):
#   dynamodb.db   cópia CONSISTENTE do shared-local-instance.db (API de backup do SQLite, ".backup", num container
#                 auxiliar com o volume do DynamoDB montado; o banco continua no ar), conferida com integrity_check;
#   json/         as tabelas em DynamoDB JSON + manifesto.json (o /exportar da própria imagem da API): a cópia
#                 lógica, que serve também para ir para a AWS;
#   arquivos/     os objetos do bucket "modul" do Garage (comprovantes e anexos), copiados pela API do S3 (rclone);
#   backup.json   quando, de que imagem e quantos arquivos (o teste de restauração confere).
#
# Variáveis: do /opt/modul-api/.env (MODUL_S3_CHAVE, MODUL_S3_SEGREDO) e, sem elas lá, do /opt/modul/.env (o do Java):
#   AGE_PUBKEY            chave PÚBLICA do age (a privada fica fora da VPS, em cofre)
#   AGE_RESTORE_PUBKEY    opcional: a chave pública de restore (a privada fica na VPS para o teste semanal)
#   BACKUP_OFFSITE        destino do rclone (padrão offsite:modul-backups)
#   BACKUP_DIR_GO         pasta local das cópias cifradas (padrão /var/backups/modul-api)
#   BACKUP_RETENCAO_DIAS  dias de cópia local (padrão 14)
#   BACKUP_ESTADO_DIR     resumo de cada execução (padrão /var/lib/modul-backup: ultimo-api.json, historico-api.jsonl)
#
#   BACKUP_NOTIFICAR_URL   se definida, recebe o resumo por POST (o Console de Operação: https://<domínio>/api/operacao/backups)
#   BACKUP_NOTIFICAR_TOKEN o token do Console (o mesmo BACKUP_NOTIFICAR_TOKEN da API)
# Falha: código de saída diferente de 0 e a linha "BACKUP GO FALHOU" no log.
set -Eeuo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"

INICIO=$(date -Is)
ESTADO="$(config BACKUP_ESTADO_DIR)"
ESTADO="${ESTADO:-/var/lib/modul-backup}"
DESTINO="$(config BACKUP_OFFSITE)"
DESTINO="${DESTINO:-offsite:modul-backups}"
DIR="$(config BACKUP_DIR_GO)"
DIR="${DIR:-/var/backups/modul-api}"
RETENCAO="$(config BACKUP_RETENCAO_DIAS)"
RETENCAO="${RETENCAO:-14}"
TS=$(date +%Y%m%d-%H%M)
ARQ="$DIR/modul-api-$TS.tar.gz"
TRABALHO="modul-api-backup-$TS-$$"
TAMANHO=0

resumo() {
	local status="$1" json
	json=$(printf '{"tipo":"backup","status":"%s","inicio":"%s","fim":"%s","tamanho_bytes":%s,"arquivo":"%s","destino":"%s","host":"%s"}' \
		"$status" "$INICIO" "$(date -Is)" "$TAMANHO" "$ARQ.age" "$DESTINO" "$(hostname)")
	if ! { mkdir -p "$ESTADO" && printf '%s\n' "$json" > "$ESTADO/ultimo-api.json" \
		&& printf '%s\n' "$json" >> "$ESTADO/historico-api.jsonl"; }; then
		log "aviso: não consegui gravar o resumo em $ESTADO"
	fi
	notificar_console "$json"
}

falhou() {
	local codigo=$? linha=$1
	trap - ERR
	log "BACKUP GO FALHOU (código $codigo, linha $linha) — veja as linhas acima"
	resumo falha
	exit "$codigo"
}
trap 'falhou $LINENO' ERR

limpar() {
	rm -f "$ARQ"
	docker volume rm -f "$TRABALHO" > /dev/null 2>&1 || true
}
trap limpar EXIT

AGE_PUBKEY="$(config AGE_PUBKEY)"
AGE_RESTORE_PUBKEY="$(config AGE_RESTORE_PUBKEY)"
[ -n "$AGE_PUBKEY" ] || { log "defina AGE_PUBKEY (no $MODUL_ENV_FILE, como no backup do Java)"; false; }
export RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY
RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID="$(config MODUL_S3_CHAVE)"
RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY="$(config MODUL_S3_SEGREDO)"
[ -n "$RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID" ] || { log "defina MODUL_S3_CHAVE no $MODUL_API_ENV"; false; }
IMAGEM_API=$(imagem_da_api)
[ -n "$IMAGEM_API" ] || { log "o container modul-api não existe: a pilha Go está no ar?"; false; }
garantir_ferramentas

umask 077
mkdir -p "$DIR"
docker volume create "$TRABALHO" > /dev/null
# Um container auxiliar por passo, todos com o volume de trabalho em /trabalho. Nada passa por pasta do host: o tar
# sai pela saída padrão.
aux() {
	docker run --rm -v "$TRABALHO:/trabalho" "$@"
}

log "1/4 cópia consistente do SQLite do DynamoDB Local"
# shellcheck disable=SC2016 # o $ é do sh do container
aux -v "$VOLUME_DYNAMODB:/dados" "$IMAGEM_FERRAMENTAS" sh -euc '
	sqlite3 -cmd ".timeout 30000" /dados/shared-local-instance.db ".backup /trabalho/dynamodb.db"
	ok=$(sqlite3 /trabalho/dynamodb.db "PRAGMA integrity_check")
	[ "$ok" = ok ] || { echo "integrity_check: $ok"; exit 1; }
	install -d -o 65532 -g 65532 /trabalho/json
	install -d /trabalho/arquivos'

log "2/4 exportação das tabelas em JSON ($IMAGEM_API)"
aux --network "$REDE_INTERNA" -e DYNAMODB_ENDPOINT=http://dynamodb:8000 --entrypoint /exportar "$IMAGEM_API" \
	-saida /trabalho/json

log "3/4 arquivos do Garage (bucket modul)"
aux --network "$REDE_INTERNA" \
	-e RCLONE_CONFIG_GARAGE_TYPE=s3 -e RCLONE_CONFIG_GARAGE_PROVIDER=Other \
	-e RCLONE_CONFIG_GARAGE_ENDPOINT=http://s3:3900 -e RCLONE_CONFIG_GARAGE_REGION=sa-east-1 \
	-e RCLONE_CONFIG_GARAGE_FORCE_PATH_STYLE=true \
	-e RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID -e RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY \
	"$IMAGEM_FERRAMENTAS" rclone copy --quiet garage:modul /trabalho/arquivos

log "4/4 empacotando, cifrando e enviando para $DESTINO"
# shellcheck disable=SC2016 # o $ é do sh do container
aux -e IMAGEM_API="$IMAGEM_API" -e QUANDO="$INICIO" "$IMAGEM_FERRAMENTAS" sh -euc '
	n=$(find /trabalho/arquivos -type f | wc -l)
	printf "{\"feitoEm\":\"%s\",\"imagemDaApi\":\"%s\",\"arquivos\":%s}\n" "$QUANDO" "$IMAGEM_API" "$n" > /trabalho/backup.json
	tar -C /trabalho -czf - .' > "$ARQ"
tar -tzf "$ARQ" ./dynamodb.db ./json/manifesto.json ./backup.json > /dev/null
age -r "$AGE_PUBKEY" ${AGE_RESTORE_PUBKEY:+-r "$AGE_RESTORE_PUBKEY"} -o "$ARQ.age" "$ARQ"
rclone copy "$ARQ.age" "$DESTINO/"
find "$DIR" -name 'modul-api-*.tar.gz.age' -mtime +"$RETENCAO" -delete
TAMANHO=$(stat -c %s "$ARQ.age")
log "ok: $(du -h "$ARQ.age" | cut -f1) enviado para $DESTINO ($(basename "$ARQ.age"))"
resumo ok
