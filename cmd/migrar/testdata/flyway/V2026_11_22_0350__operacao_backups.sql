-- Console de Operação: histórico de backups, recebido do deploy/backup/backup.sh (POST /operacao/backups, com
-- token). Uma linha por execução do backup (uma por dia), não por request. Dado de plataforma: sem RLS.
CREATE TABLE operacao.backup (
    id            UUID         PRIMARY KEY,
    situacao      VARCHAR(10)  NOT NULL,           -- OK | FALHA
    inicio        TIMESTAMPTZ  NOT NULL,
    fim           TIMESTAMPTZ  NOT NULL,
    tamanho_bytes BIGINT       NOT NULL,           -- arquivo cifrado (.age); 0 na falha
    arquivo       VARCHAR(500),
    destino       VARCHAR(300),                    -- destino offsite do rclone
    host          VARCHAR(255),
    recebido_em   TIMESTAMPTZ  NOT NULL
);
CREATE INDEX idx_backup_fim ON operacao.backup (fim DESC);
