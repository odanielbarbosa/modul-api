#!/usr/bin/env bash
# Teste SEMANAL e automático da restauração do backup da pilha Go (backup que nunca foi restaurado não é backup).
# Roda na VPS como root, pelo cron do instalar-cron.sh (domingo, 05:00 UTC), ou à mão:
#
#   bash /opt/modul-api/deploy/backup/testar-restore.sh                 o backup offsite mais recente
#   bash /opt/modul-api/deploy/backup/testar-restore.sh <arquivo.age>   um arquivo local
#
# 1. baixa o modul-api-*.tar.gz.age mais recente do destino offsite e decifra com a chave de restore;
# 2. sobe uma pilha TEMPORÁRIA, numa rede docker sem saída para a internet: DynamoDB Local com o dynamodb.db do
#    backup, um Garage vazio que recebe os arquivos/ do backup e a API (a imagem no ar), em modo dev e sem SMTP (os
#    e-mails da fila restaurada só vão para o log; nada sai para cliente);
# 3. confere: /saude/pronto da API temporária UP; cada tabela do manifesto do backup existe no banco restaurado e não
#    ficou vazia (contagem pelo /exportar); a quantidade de arquivos no Garage restaurado é a do backup;
# 4. apaga a pilha temporária, sempre. A produção não é tocada.
#
# Variáveis (do /opt/modul-api/.env e, sem elas lá, do /opt/modul/.env, como o backup.sh): BACKUP_OFFSITE,
# BACKUP_ESTADO_DIR e AGE_RESTORE_IDENTITY (arquivo da chave PRIVADA de restore, só root lê).
# Resumo em $BACKUP_ESTADO_DIR/ultimo-restore-api.json e historico-restore-api.jsonl.
# Falha: código de saída diferente de 0 e "TESTE DE RESTORE GO FALHOU" no log.
set -Eeuo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"

INICIO=$(date -Is)
ESTADO="$(config BACKUP_ESTADO_DIR)"
ESTADO="${ESTADO:-/var/lib/modul-backup}"
DESTINO="$(config BACKUP_OFFSITE)"
DESTINO="${DESTINO:-offsite:modul-backups}"
IDENTIDADE="$(config AGE_RESTORE_IDENTITY)"
P="modul-api-restore-$$" # prefixo de tudo o que este teste cria
ARQ="${1:-}"
TAMANHO=0
TMP=""
CRIOU=0

resumo() {
	local status="$1" json
	json=$(printf '{"tipo":"restore","status":"%s","inicio":"%s","fim":"%s","tamanho_bytes":%s,"arquivo":"%s","host":"%s"}' \
		"$status" "$INICIO" "$(date -Is)" "$TAMANHO" "$(basename "${ARQ:-nenhum}")" "$(hostname)")
	if ! { mkdir -p "$ESTADO" && printf '%s\n' "$json" > "$ESTADO/ultimo-restore-api.json" \
		&& printf '%s\n' "$json" >> "$ESTADO/historico-restore-api.jsonl"; }; then
		log "aviso: não consegui gravar o resumo em $ESTADO"
	fi
	notificar_console "$json"
}

# Só apaga o que ESTE teste criou (tudo com o prefixo $P).
limpar() {
	[ -n "$TMP" ] && rm -rf "$TMP"
	[ "$CRIOU" = 1 ] || return 0
	docker rm -f "$P-api" "$P-dynamodb" "$P-s3" > /dev/null 2>&1 || true
	docker network rm "$P" > /dev/null 2>&1 || true
	docker volume rm -f "$P-backup" "$P-dynamodb" "$P-s3" "$P-config" > /dev/null 2>&1 || true
}

falhou() {
	local codigo=$? linha=$1
	trap - ERR
	log "TESTE DE RESTORE GO FALHOU (código $codigo, linha $linha) — veja as linhas acima"
	resumo falha
	exit "$codigo"
}
trap 'falhou $LINENO' ERR

[ -n "$IDENTIDADE" ] || { log "defina AGE_RESTORE_IDENTITY (chave privada de restore; ver docs/VIRADA.md)"; false; }
[ -r "$IDENTIDADE" ] || { log "não consigo ler $IDENTIDADE"; false; }

# Um teste por vez (o cron e alguém rodando à mão).
TRAVA="${RESTORE_TRAVA:-/var/lock/modul-api-testar-restore.lock}"
mkdir -p "$(dirname "$TRAVA")"
exec 9> "$TRAVA"
flock -n 9 || { log "outro teste de restore em andamento; saindo"; exit 0; }
trap limpar EXIT

TMP=$(mktemp -d)
if [ -z "$ARQ" ]; then
	NOME=$(rclone lsf "$DESTINO" --files-only --include 'modul-api-*.tar.gz.age' | sort | tail -n 1)
	[ -n "$NOME" ] || { log "nenhum modul-api-*.tar.gz.age em $DESTINO"; false; }
	log "baixando $DESTINO/$NOME"
	rclone copy "$DESTINO/$NOME" "$TMP/"
	ARQ="$TMP/$NOME"
fi
[ -f "$ARQ" ] || { log "arquivo não encontrado: $ARQ"; false; }
TAMANHO=$(stat -c %s "$ARQ")
age -d -i "$IDENTIDADE" -o "$TMP/backup.tar.gz" "$ARQ"

garantir_ferramentas
IMAGEM_API=$(imagem_da_api)
CRIOU=1
docker volume create "$P-backup" > /dev/null
docker run --rm -i -v "$P-backup:/r" "$IMAGEM_FERRAMENTAS" tar -xzf - -C /r < "$TMP/backup.tar.gz"
rm -f "$TMP/backup.tar.gz"
if [ -z "$IMAGEM_API" ]; then
	# Sem a API no ar (VPS nova): a imagem que fez o backup.
	IMAGEM_API=$(docker run --rm -v "$P-backup:/r" "$IMAGEM_FERRAMENTAS" jq -r .imagemDaApi /r/backup.json)
fi
ARQUIVOS_NO_BACKUP=$(docker run --rm -v "$P-backup:/r" "$IMAGEM_FERRAMENTAS" jq -r .arquivos /r/backup.json)
log "backup $(basename "$ARQ"): $ARQUIVOS_NO_BACKUP arquivos; API $IMAGEM_API"

# Segredos só deste teste (o Garage temporário nasce com eles).
export GARAGE_RPC_SECRET GARAGE_DEFAULT_ACCESS_KEY GARAGE_DEFAULT_SECRET_KEY JWT_SECRET
export RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY MODUL_S3_CHAVE MODUL_S3_SEGREDO
GARAGE_RPC_SECRET=$(openssl rand -hex 32)
GARAGE_DEFAULT_ACCESS_KEY="GK$(openssl rand -hex 12)"
GARAGE_DEFAULT_SECRET_KEY=$(openssl rand -hex 32)
JWT_SECRET=$(openssl rand -hex 32)
RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID="$GARAGE_DEFAULT_ACCESS_KEY"
RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY="$GARAGE_DEFAULT_SECRET_KEY"
MODUL_S3_CHAVE="$GARAGE_DEFAULT_ACCESS_KEY"
MODUL_S3_SEGREDO="$GARAGE_DEFAULT_SECRET_KEY"

log "subindo a pilha temporária $P (rede sem internet)"
docker network create --internal "$P" > /dev/null
docker run --rm -v "$P-backup:/r" -v "$P-dynamodb:/d" "$IMAGEM_FERRAMENTAS" cp /r/dynamodb.db /d/shared-local-instance.db
docker run -d --name "$P-dynamodb" --network "$P" --network-alias dynamodb --memory 640m --user root \
	-v "$P-dynamodb:/home/dynamodblocal/data" amazon/dynamodb-local:2.6.1 \
	-Xmx384m -jar DynamoDBLocal.jar -sharedDb -disableTelemetry -dbPath /home/dynamodblocal/data > /dev/null
docker run --rm -i -v "$P-config:/c" "$IMAGEM_FERRAMENTAS" sh -c 'cat > /c/garage.toml' < "$DIR_DEPLOY/garage.toml"
docker run -d --name "$P-s3" --network "$P" --network-alias s3 --memory 256m \
	-e GARAGE_RPC_SECRET -e GARAGE_DEFAULT_ACCESS_KEY -e GARAGE_DEFAULT_SECRET_KEY -e GARAGE_DEFAULT_BUCKET=modul \
	-v "$P-config:/c:ro" -v "$P-s3:/var/lib/garage" dxflrs/garage:v2.6.0 \
	/garage -c /c/garage.toml server --single-node --default-bucket > /dev/null

rclone_temp() {
	docker run --rm --network "$P" -v "$P-backup:/r" \
		-e RCLONE_CONFIG_GARAGE_TYPE=s3 -e RCLONE_CONFIG_GARAGE_PROVIDER=Other \
		-e RCLONE_CONFIG_GARAGE_ENDPOINT=http://s3:3900 -e RCLONE_CONFIG_GARAGE_REGION=sa-east-1 \
		-e RCLONE_CONFIG_GARAGE_FORCE_PATH_STYLE=true \
		-e RCLONE_CONFIG_GARAGE_ACCESS_KEY_ID -e RCLONE_CONFIG_GARAGE_SECRET_ACCESS_KEY \
		"$IMAGEM_FERRAMENTAS" rclone "$@"
}
pronto=0
for _ in $(seq 1 30); do
	if rclone_temp lsf --quiet --low-level-retries 1 --retries 1 garage:modul > /dev/null 2>&1; then
		pronto=1
		break
	fi
	sleep 2
done
[ "$pronto" = 1 ] || { log "o Garage temporário não ficou pronto"; docker logs --tail 30 "$P-s3"; false; }
rclone_temp copy --quiet /r/arquivos garage:modul

docker run -d --name "$P-api" --network "$P" --read-only --tmpfs /tmp --memory 384m \
	-e MODUL_AMBIENTE=dev -e JWT_SECRET -e DYNAMODB_ENDPOINT=http://dynamodb:8000 -e MODUL_CRIAR_TABELAS=false \
	-e MODUL_S3_ENDPOINT=http://s3:3900 -e MODUL_S3_CHAVE -e MODUL_S3_SEGREDO \
	-e MODUL_CONTRATOS_INDICES_FONTE=exemplo "$IMAGEM_API" > /dev/null

# /saude/pronto da API temporária (confere o DynamoDB restaurado), por até 2 minutos. Um só container de curl, que
# tenta de novo sozinho.
log "conferindo"
if ! SAUDE=$(docker run --rm --network "$P" "$IMAGEM_FERRAMENTAS" curl -fsS -m 5 --retry 40 --retry-delay 3 \
	--retry-all-errors "http://$P-api:8082/saude/pronto"); then
	docker logs --tail 40 "$P-api"
	false
fi
log "/saude/pronto: $SAUDE"
grep -q '"UP"' <<< "$SAUDE"

docker run --rm -v "$P-backup:/r" "$IMAGEM_FERRAMENTAS" install -d -o 65532 -g 65532 /r/conferencia
docker run --rm --network "$P" -v "$P-backup:/r" -e DYNAMODB_ENDPOINT=http://dynamodb:8000 \
	--entrypoint /exportar "$IMAGEM_API" -saida /r/conferencia > /dev/null
# Tabela a tabela: itens no backup (manifesto da exportação feita junto com a cópia do SQLite) × itens no banco
# restaurado. Falha: tabela que sumiu, ou vazia no restaurado com itens no backup. Diferença pequena é normal (a
# exportação roda segundos depois da cópia do SQLite).
COMPARACAO=$(docker run --rm -v "$P-backup:/r" "$IMAGEM_FERRAMENTAS" jq -r -n \
	--slurpfile b /r/json/manifesto.json --slurpfile r /r/conferencia/manifesto.json '
	($r[0].tabelas | map({(.nome): .itens}) | add // {}) as $rest
	| $b[0].tabelas[]
	| .nome as $n
	| if ($rest | has($n) | not) then "FALHA \($n): falta no restaurado"
	  elif (.itens > 0 and $rest[$n] == 0) then "FALHA \($n): vazia no restaurado (backup tem \(.itens))"
	  else "ok \($n): backup \(.itens), restaurado \($rest[$n])" end')
printf '%s\n' "$COMPARACAO"
TABELAS=$(grep -c '' <<< "$COMPARACAO" || true)
[ "$TABELAS" -gt 0 ] || { log "o manifesto do backup não tem tabelas"; false; }
if grep -q '^FALHA' <<< "$COMPARACAO"; then false; fi

ARQUIVOS_RESTAURADOS=$(rclone_temp lsf -R --files-only garage:modul | grep -c '' || true)
log "arquivos: backup $ARQUIVOS_NO_BACKUP, Garage restaurado $ARQUIVOS_RESTAURADOS"
[ "$ARQUIVOS_RESTAURADOS" = "$ARQUIVOS_NO_BACKUP" ]

log "ok: $(basename "$ARQ") restaurado e conferido ($TABELAS tabelas)"
resumo ok
