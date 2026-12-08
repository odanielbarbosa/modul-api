#!/usr/bin/env bash
# Passo 1 da virada (docs/VIRADA.md): cria o /opt/modul-api/.env da pilha Go, com modo 600, a partir do
# deploy/.env.exemplo. Copia do .env do Java (/opt/modul/.env) o que é igual nos dois (domínios, JWT_SECRET, e-mail, token do backup,
# Google, chaves da Lia) e gera os segredos do Garage. Nunca imprime valor, só nomes.
#
#   bash /opt/modul-api/deploy/virada/01-criar-env.sh
#
# Já existe o .env? Não sobrescreve nada: só preenche as chaves que estão vazias (rodar de novo é seguro).
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
[ -f "$MODUL_ENV_FILE" ] || erro "não achei o .env do Java em $MODUL_ENV_FILE"
command -v openssl > /dev/null || erro "falta o openssl"

umask 077
mkdir -p "$MODUL_API_DIR"
if [ ! -f "$MODUL_API_ENV" ]; then
	cp "$DIR_DEPLOY/.env.exemplo" "$MODUL_API_ENV"
	log "criado $MODUL_API_ENV a partir do modelo"
fi
chmod 600 "$MODUL_API_ENV"

# Grava chave=valor só se a chave estiver vazia ou ausente no .env da pilha Go. O valor vai pelo awk (ENVIRON), não
# pela linha de comando.
preencher() {
	local chave="$1" valor="$2" origem="$3"
	[ -n "$valor" ] || { log "  $chave: sem valor em $origem (mantida como está)"; return 0; }
	if [ -n "$(env_get "$MODUL_API_ENV" "$chave")" ]; then
		log "  $chave: já preenchida (mantida)"
		return 0
	fi
	VALOR="$valor" CHAVE="$chave" awk '
		BEGIN { feito = 0 }
		$0 ~ "^[[:space:]]*" ENVIRON["CHAVE"] "=" { if (!feito) { print ENVIRON["CHAVE"] "=" ENVIRON["VALOR"]; feito = 1 }; next }
		{ print }
		END { if (!feito) print ENVIRON["CHAVE"] "=" ENVIRON["VALOR"] }' "$MODUL_API_ENV" > "$MODUL_API_ENV.novo"
	mv "$MODUL_API_ENV.novo" "$MODUL_API_ENV"
	chmod 600 "$MODUL_API_ENV"
	log "  $chave: preenchida ($origem)"
}

log "copiando do $MODUL_ENV_FILE:"
for par in DOMAIN:DOMAIN OPERACAO_DOMAIN:OPERACAO_DOMAIN CONSOLE_DOMAIN:CONSOLE_DOMAIN RECURSOS_DOMAIN:RECURSOS_DOMAIN \
	CADDY_SITES_DIR:CADDY_SITES_DIR JWT_SECRET:JWT_SECRET \
	MAIL_HOST:SPRING_MAIL_HOST MAIL_PORT:SPRING_MAIL_PORT MAIL_USERNAME:SPRING_MAIL_USERNAME \
	MAIL_PASSWORD:SPRING_MAIL_PASSWORD MODUL_GOOGLE_CLIENT_ID:MODUL_GOOGLE_CLIENT_ID \
	MODUL_COGNITIVO_PROVEDOR:MODUL_COGNITIVO_PROVEDOR GEMINI_API_KEY:GEMINI_API_KEY DEEPSEEK_API_KEY:DEEPSEEK_API_KEY \
	BACKUP_NOTIFICAR_TOKEN:BACKUP_NOTIFICAR_TOKEN BACKUP_NOTIFICAR_URL:BACKUP_NOTIFICAR_URL; do
	java="${par%%:*}"
	go="${par##*:}"
	v=$(env_get "$MODUL_ENV_FILE" "$java")
	# Copia o texto como está no .env do Java (com as aspas, se houver): os dois são lidos pelo compose do mesmo jeito.
	bruto=$(grep -E "^[[:space:]]*$java=" "$MODUL_ENV_FILE" | tail -n 1 | tr -d '\015') || true
	bruto="${bruto#*=}"
	# Domínios e e-mail vêm preenchidos no modelo: o do Java vence se existir.
	if [ -n "$v" ] && [ "$(env_get "$MODUL_API_ENV" "$go")" != "$v" ] && [ "$(env_get "$DIR_DEPLOY/.env.exemplo" "$go")" = "$(env_get "$MODUL_API_ENV" "$go")" ]; then
		sed -i "/^[[:space:]]*$go=/d" "$MODUL_API_ENV"
	fi
	[ -n "$v" ] || bruto=""
	preencher "$go" "$bruto" "$java do Java"
done

log "gerando os segredos do Garage:"
preencher GARAGE_RPC_SECRET "$(openssl rand -hex 32)" "gerado"
preencher MODUL_S3_CHAVE "GK$(openssl rand -hex 12)" "gerado"
preencher MODUL_S3_SEGREDO "$(openssl rand -hex 32)" "gerado"

faltando=""
for k in DOMAIN JWT_SECRET SPRING_MAIL_USERNAME SPRING_MAIL_PASSWORD GARAGE_RPC_SECRET MODUL_S3_CHAVE MODUL_S3_SEGREDO; do
	[ -n "$(env_get "$MODUL_API_ENV" "$k")" ] || faltando="$faltando $k"
done
[ -z "$faltando" ] || erro "ainda vazias no $MODUL_API_ENV:$faltando (preencha com: nano $MODUL_API_ENV)"
log "ok: $MODUL_API_ENV pronto (modo $(stat -c %a "$MODUL_API_ENV")). Próximo: bash $DIR_DEPLOY/virada/02-subir.sh"
