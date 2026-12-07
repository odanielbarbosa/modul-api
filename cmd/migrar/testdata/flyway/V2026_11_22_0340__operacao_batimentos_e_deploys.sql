-- Console de Operação: batimento por minuto (saúde da app, do banco e do disco; o uptime sai dos minutos com
-- batimento UP — minuto sem batimento = fora do ar) e deploys (versão + SHA registrados na subida, se mudaram).
-- Dado de plataforma: sem RLS.
CREATE TABLE operacao.batimento (
    minuto            TIMESTAMPTZ PRIMARY KEY,
    app               VARCHAR(20) NOT NULL,        -- UP | DOWN | OUT_OF_SERVICE | UNKNOWN (status do actuator)
    banco             VARCHAR(20) NOT NULL,
    disco             VARCHAR(20) NOT NULL,
    disco_livre_bytes BIGINT,
    disco_total_bytes BIGINT
);

CREATE TABLE operacao.deploy (
    id            UUID        PRIMARY KEY,
    versao        VARCHAR(64) NOT NULL,            -- versão do build (build-info)
    sha           VARCHAR(64) NOT NULL,            -- SHA do commit (MODUL_VERSAO da imagem)
    construido_em TIMESTAMPTZ,                     -- hora do build, se houver build-info
    iniciado_em   TIMESTAMPTZ NOT NULL             -- hora em que a aplicação ficou pronta
);
CREATE INDEX idx_deploy_iniciado_em ON operacao.deploy (iniciado_em DESC);
