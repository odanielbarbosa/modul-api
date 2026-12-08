#!/usr/bin/env bash
# Passo 6, depois da virada (docs/VIRADA.md, "Caddy no modul-api"): troca o Caddy do compose do Java pelo serviço
# caddy do deploy/docker-compose.prod.yml deste repositório. Mesmo nome (modul-caddy), mesmas portas, mesmos sites e
# os MESMOS volumes de certificado (modul_caddy-data e modul_caddy-config): nada é reemitido.
#
#   bash /opt/modul-api/deploy/virada/06-caddy-para-o-modul-api.sh
#
# Antes de trocar, confere (e para sem mexer em nada se algo não bater):
#   - o Caddy no ar é o do compose do Java e já manda a /api para o Go (passo 4 feito);
#   - os volumes de certificado e a pasta /opt/caddy-sites são os que o Caddy no ar usa;
#   - a API Go está saudável;
#   - o Caddyfile novo passa no "caddy validate" e dá EXATAMENTE a mesma configuração do Caddy no ar (compara o
#     "caddy adapt" dos dois: só comentários podem mudar).
# Na troca, o Caddy do Java é parado e guardado como modul-caddy-java e o novo sobe no lugar: poucos segundos fora do ar.
# Depois, cada site (app, /api, operacao. e o http→https) tem de responder igual ao que respondia antes, com o mesmo
# resultado de certificado e o mesmo destino de redirecionamento; se não, o script devolve SOZINHO o Caddy do Java (o
# mesmo container que estava no ar) e para. Deu certo: o container guardado é apagado (só o container; volumes e
# certificados ficam).
#
# A exceção é o console.: ele não precisa responder igual a antes, e sim como o Caddyfile deste repositório manda
# (308 com certificado válido para https://<OPERACAO_DOMAIN>/console/). Na primeira vez depois da mudança ele sai de
# 200 (front modul-console) para o 308; dali em diante é 308 antes e depois. O recursos. (Beszel) saiu do Caddyfile e
# da sondagem.
#
# Já trocado? Rodar de novo recria o Caddy deste repositório com o Caddyfile atual (é assim que se aplica uma mudança
# no Caddyfile daqui), com a mesma conferência dos sites antes e depois. O diff da configuração ("caddy adapt") e os
# sites que entram ou saem aparecem antes de recriar.
#
set -euo pipefail
# shellcheck source=SCRIPTDIR/../lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../lib.sh"
exigir_root
exigir_env_go
garantir_ferramentas

# Onde as sondas batem: as portas publicadas no próprio host (o teste local troca por um container na rede).
SONDA_REDE="${SONDA_REDE:-host}"
SONDA_ALVO="${SONDA_ALVO:-127.0.0.1}"

compose_caddy() { compose_go --profile caddy "$@"; }

TMP=$(mktemp -d)
EM_TROCA=0
trap 'reverter_se_em_troca; rm -rf "$TMP"' EXIT
trap 'exit 130' INT TERM

dominio() {
	local v
	v=$(env_get "$MODUL_API_ENV" "$1")
	printf '%s' "${v:-$2}"
}
DOMINIO=$(dominio DOMAIN "")
[ -n "$DOMINIO" ] || erro "DOMAIN vazio em $MODUL_API_ENV"
OPERACAO=$(dominio OPERACAO_DOMAIN operacao.modulai.com.br)
CONSOLE=$(dominio CONSOLE_DOMAIN console.modulai.com.br)
URLS=(
	"http://$DOMINIO/"
	"https://$DOMINIO/"
	"https://$DOMINIO/api/auth/opcoes"
	"https://$OPERACAO/"
	"https://$CONSOLE/"
)
# O console. só redireciona (308) para as telas do console no modul-operacao: é assim que ele tem de responder depois
# da troca, qualquer que fosse a resposta antes (ver esperado_depois).
CONSOLE_ESPERADO="https://$CONSOLE/ 308 ok -> https://$OPERACAO/console/"

# Uma linha por URL: "<url> <código HTTP> <certificado ok|falhou>[ -> <destino do redirecionamento>]". Sem seguir
# redirecionamento.
sondar() {
	docker run --rm --network "$SONDA_REDE" -e ALVO="$SONDA_ALVO" "$IMAGEM_FERRAMENTAS" sh -c '
		for url in "$@"; do
			h=${url#*://}; h=${h%%/*}
			case $url in https:*) p=443 ;; *) p=80 ;; esac
			t=ok
			r=$(curl -s -m 10 -o /dev/null -w "%{http_code} %{redirect_url}" --connect-to "$h:$p:$ALVO:$p" "$url") || {
				t=falhou
				r=$(curl -k -s -m 10 -o /dev/null -w "%{http_code} %{redirect_url}" --connect-to "$h:$p:$ALVO:$p" "$url") || r="000 "
			}
			c=${r%% *}; d=${r#* }
			echo "$url $c $t${d:+ -> $d}"
		done' sh "${URLS[@]}"
}

# Como os sites têm de responder depois da troca: igual a antes ($1), menos o console., que tem de responder como o
# Caddyfile deste repositório manda ($CONSOLE_ESPERADO).
esperado_depois() {
	printf '%s\n' "$1" | awk -v u="https://$CONSOLE/" -v e="$CONSOLE_ESPERADO" '$1 == u { print e; next } { print }'
}

# Espera os sites responderem como em $2 (tenta por 40 s); $1 é como respondiam antes. Mostra os três se não bater.
esperar_igual() {
	local antes="$1" esperado="$2" agora="" fim=$((SECONDS + 40))
	while [ "$SECONDS" -lt "$fim" ]; do
		sleep 2
		agora=$(sondar)
		[ "$agora" = "$esperado" ] && return 0
	done
	log "os sites não responderam como o esperado. Antes:"
	printf '%s\n' "$antes" | sed 's/^/    /'
	log "esperado:"
	printf '%s\n' "$esperado" | sed 's/^/    /'
	log "agora:"
	printf '%s\n' "$agora" | sed 's/^/    /'
	return 1
}

# Os hosts dos sites de uma configuração JSON ("caddy adapt"), um por linha (inclui os de /opt/caddy-sites).
hosts_de() {
	docker run --rm -i "$IMAGEM_FERRAMENTAS" jq -r '[.apps.http.servers[]?.routes[]?.match[]?.host[]?] | unique | .[]' < "$1"
}

# Configuração JSON ("caddy adapt") de um Caddyfile: a do container no ar ou a de um arquivo, com a imagem nova e a
# mesma pasta de sites montada (o import dos *.caddy entra na comparação).
adapt_no_ar() {
	docker exec "$CADDY_CONTAINER" caddy adapt --adapter caddyfile --config /etc/caddy/Caddyfile 2> /dev/null
}
adapt_novo() {
	docker run --rm -i -v "$SITES:/etc/caddy/sites:ro" "$IMAGEM_CADDY" \
		sh -c 'cat > /tmp/Caddyfile && caddy adapt --adapter caddyfile --config /tmp/Caddyfile' < "$TMP/Caddyfile" 2> /dev/null
}

# Devolve o Caddy do Java ao ar se a troca parou no meio (erro, Ctrl+C, sites diferentes). Só age durante a troca.
reverter_se_em_troca() {
	[ "$EM_TROCA" = 1 ] || return 0
	EM_TROCA=0
	log "devolvendo o Caddy do Java ao ar (o mesmo de antes da troca)"
	compose_caddy rm -sf caddy > /dev/null 2>&1 || docker rm -f "$CADDY_CONTAINER" > /dev/null 2>&1 || true
	if docker inspect "$CADDY_DO_JAVA_GUARDADO" > /dev/null 2>&1; then
		docker rename "$CADDY_DO_JAVA_GUARDADO" "$CADDY_CONTAINER" || log "ERRO ao renomear $CADDY_DO_JAVA_GUARDADO de volta"
	fi
	docker update --restart=unless-stopped "$CADDY_CONTAINER" > /dev/null || true
	docker start "$CADDY_CONTAINER" > /dev/null || log "ERRO ao subir o $CADDY_CONTAINER: docker logs $CADDY_CONTAINER"
	sleep 3
	log "Caddy do Java de volta (a /api vai para: $(destino_do_caddy)). Nada mais mudou; veja o erro acima."
}

# --- conferências (nada muda até a troca) ---
DONO=$(dono_do_caddy)
case "$DONO" in
	java | modul-api) ;;
	*) erro "o container $CADDY_CONTAINER está '$DONO' (esperava o do compose do Java ou o deste): nada foi feito" ;;
esac
[ "$(destino_do_caddy)" = go ] || erro "o Caddy no ar não manda a /api para o Go: este passo é depois do 04"
if [ "$DONO" = java ] && docker inspect "$CADDY_DO_JAVA_GUARDADO" > /dev/null 2>&1; then
	erro "já existe um $CADDY_DO_JAVA_GUARDADO de outra troca; veja docs/VIRADA.md, \"Caddy no modul-api\", antes de seguir"
fi

REDE=$(env_get "$MODUL_API_ENV" CADDY_REDE)
REDE="${REDE:-modul_modul-net}"
docker network inspect "$REDE" > /dev/null 2>&1 || erro "a rede $REDE não existe"
SITES=$(env_get "$MODUL_API_ENV" CADDY_SITES_DIR)
SITES="${SITES:-/opt/caddy-sites}"

montagem() {
	docker inspect -f "{{range .Mounts}}{{if eq .Destination \"$1\"}}{{if .Name}}{{.Name}}{{else}}{{.Source}}{{end}}{{end}}{{end}}" "$CADDY_CONTAINER"
}
[ "$(montagem /data)" = modul_caddy-data ] || erro "o Caddy no ar guarda os certificados em '$(montagem /data)', não em modul_caddy-data: nada foi feito"
[ "$(montagem /config)" = modul_caddy-config ] || erro "o Caddy no ar usa '$(montagem /config)' em /config, não modul_caddy-config: nada foi feito"
[ "$(montagem /etc/caddy/sites)" = "$SITES" ] \
	|| erro "o Caddy no ar lê os sites extras de '$(montagem /etc/caddy/sites)', não de $SITES (CADDY_SITES_DIR no $MODUL_API_ENV)"

esperar_saudavel modul-api 10 || erro "a API Go não está saudável (bash $DIR_DEPLOY/virada/conferir.sh)"
# A API fica na rede da borda; até o primeiro 02 depois desta mudança, ainda na do Caddy ($REDE). O Caddy novo entra
# nas duas, então serve nos dois casos.
na_rede modul-api "$REDE_DA_BORDA" || na_rede modul-api "$REDE" \
	|| erro "a API Go não está na rede $REDE_DA_BORDA nem na $REDE"

compose_caddy config -q
compose_caddy config --format json | docker run --rm -i "$IMAGEM_FERRAMENTAS" jq -r .configs.caddyfile.content > "$TMP/Caddyfile"
IMAGEM_CADDY=$(compose_caddy config --format json | docker run --rm -i "$IMAGEM_FERRAMENTAS" jq -r .services.caddy.image)
log "baixando $IMAGEM_CADDY"
compose_caddy pull -q caddy

docker run --rm -i -v "$SITES:/etc/caddy/sites:ro" "$IMAGEM_CADDY" \
	sh -c 'cat > /tmp/Caddyfile && caddy validate --adapter caddyfile --config /tmp/Caddyfile' < "$TMP/Caddyfile" > "$TMP/validate.log" 2>&1 \
	|| { tail -n 20 "$TMP/validate.log" >&2; erro "o Caddyfile novo não passou no caddy validate: nada foi feito"; }

adapt_no_ar > "$TMP/no-ar.json" || erro "não consegui ler a configuração do Caddy no ar (caddy adapt)"
adapt_novo > "$TMP/novo.json" || erro "caddy adapt do Caddyfile novo falhou"
if ! cmp -s "$TMP/no-ar.json" "$TMP/novo.json"; then
	docker run --rm -v "$TMP:/t:ro" "$IMAGEM_FERRAMENTAS" \
		sh -c 'jq -S . /t/no-ar.json > /tmp/a && jq -S . /t/novo.json > /tmp/b && diff /tmp/a /tmp/b' || true
	if [ "$DONO" = java ]; then
		erro "a configuração nova difere da do Caddy no ar (diff acima: < no ar, > nova). Domínios no $MODUL_API_ENV iguais aos do /opt/modul/.env? (bash $DIR_DEPLOY/virada/01-criar-env.sh copia os que faltam). Nada foi feito"
	fi
	log "o Caddyfile muda (diff acima: < no ar, > novo); seguindo, porque o Caddy já é o deste repositório"
	hosts_de "$TMP/no-ar.json" > "$TMP/hosts-no-ar" || erro "não consegui listar os sites da configuração no ar (jq)"
	hosts_de "$TMP/novo.json" > "$TMP/hosts-novo" || erro "não consegui listar os sites da configuração nova (jq)"
	saem=$(LC_ALL=C comm -23 "$TMP/hosts-no-ar" "$TMP/hosts-novo" | paste -sd ' ' -)
	entram=$(LC_ALL=C comm -13 "$TMP/hosts-no-ar" "$TMP/hosts-novo" | paste -sd ' ' -)
	[ -z "$saem" ] || log "sites que SAEM do Caddy (deixam de ter certificado e resposta): $saem"
	[ -z "$entram" ] || log "sites que ENTRAM no Caddy: $entram"
fi

log "sondando os sites com o Caddy de agora"
ANTES=$(sondar)
printf '%s\n' "$ANTES" | sed 's/^/    /'
grep -q "^https://$DOMINIO/api/auth/opcoes 200 ok$" <<< "$ANTES" \
	|| erro "https://$DOMINIO/api/auth/opcoes não responde 200 com certificado válido nem com o Caddy de agora: nada foi feito"
ESPERADO=$(esperado_depois "$ANTES")
if [ "$ESPERADO" != "$ANTES" ]; then
	log "depois da troca o console. tem de responder assim (o resto, igual a antes):"
	printf '    %s\n' "$CONSOLE_ESPERADO"
fi

# --- troca ---
if [ "$DONO" = modul-api ]; then
	log "recriando o Caddy deste repositório com o Caddyfile atual"
	compose_caddy up -d --no-deps --force-recreate caddy
	esperar_igual "$ANTES" "$ESPERADO" || erro "o Caddy recriado não responde como o esperado (acima). Para voltar ao Caddyfile anterior, volte a pasta deploy/ anterior e rode este script de novo"
	log "ok: Caddy recriado, sites respondendo como o esperado:"
	sondar | sed 's/^/    /'
	exit 0
fi

log "trocando: o Caddy do Java sai do ar (fica parado como $CADDY_DO_JAVA_GUARDADO) e o deste repositório entra"
EM_TROCA=1
docker update --restart=no "$CADDY_CONTAINER" > /dev/null
docker stop -t 10 "$CADDY_CONTAINER" > /dev/null
docker rename "$CADDY_CONTAINER" "$CADDY_DO_JAVA_GUARDADO"
compose_caddy up -d --no-deps caddy
esperar_igual "$ANTES" "$ESPERADO" || erro "o Caddy novo não serviu os sites como o do Java"
if [ "$(dono_do_caddy)" != modul-api ] || [ "$(destino_do_caddy)" != go ]; then
	erro "o $CADDY_CONTAINER no ar não é o deste repositório mandando a /api para o Go"
fi
EM_TROCA=0
# O container antigo sai (só ele; volumes e certificados ficam).
docker rm "$CADDY_DO_JAVA_GUARDADO" > /dev/null

log "ok: o Caddy agora é o do modul-api (docker compose do /opt/modul-api). Sites respondendo como o esperado:"
sondar | sed 's/^/    /'
