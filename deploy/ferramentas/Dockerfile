# Ferramentas do backup e da restauração (deploy/backup), construídas na própria VPS a partir da imagem oficial do
# Alpine: sqlite3 (cópia consistente do arquivo do DynamoDB Local), rclone (cópia dos arquivos do Garage pela API do
# S3), curl (saúde da API pela rede interna) e jq (conferência das contagens).
# Nada daqui fica rodando: cada uso é um "docker run --rm". O rclone é configurado só por variáveis de ambiente (o
# arquivo vazio evita o aviso de "config não encontrada" no log).
#   docker compose -f docker-compose.prod.yml --profile ferramentas build ferramentas
FROM alpine:3.23
RUN apk add --no-cache sqlite rclone curl jq ca-certificates \
	&& mkdir -p /root/.config/rclone && touch /root/.config/rclone/rclone.conf
