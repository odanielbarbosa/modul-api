-- Console de Operação: grupos de erro (back e front) por fingerprint. Regra de ouro: o banco não vira depósito de
-- log — uma linha por ERRO DISTINTO (upsert com contagem), nunca uma por ocorrência; o log bruto continua no stdout.
-- Dado de plataforma (só o operador lê): sem RLS (CONTEXT §7.5).
CREATE SCHEMA IF NOT EXISTS operacao;
SELECT public.conceder_ao_app('operacao');

CREATE TABLE operacao.erro (
    id                  UUID          PRIMARY KEY,
    fingerprint         VARCHAR(64)   NOT NULL,
    origem              VARCHAR(10)   NOT NULL,              -- BACKEND | FRONT
    tipo                VARCHAR(200)  NOT NULL,
    mensagem            VARCHAR(1100),                       -- já mascarada (Mascara.texto)
    stack               VARCHAR(4200),                       -- resumida e mascarada, da última ocorrência
    ultimo_request_id   VARCHAR(64),
    rota                VARCHAR(500),
    modulo              VARCHAR(64),
    ocorrencias         BIGINT        NOT NULL,
    primeira_vez        TIMESTAMPTZ   NOT NULL,
    ultima_vez          TIMESTAMPTZ   NOT NULL,
    versoes             TEXT[]        NOT NULL DEFAULT '{}', -- últimas 10 versões em que apareceu
    status              VARCHAR(10)   NOT NULL,              -- ABERTO | RESOLVIDO | IGNORADO
    resolvido_na_versao VARCHAR(64),
    resolvido_em        TIMESTAMPTZ,
    novo_desde          TIMESTAMPTZ   NOT NULL,              -- criação ou reabertura: base do alerta de erro novo
    CONSTRAINT uk_erro_fingerprint UNIQUE (fingerprint)
);
CREATE INDEX idx_erro_status_ultima_vez ON operacao.erro (status, ultima_vez DESC);
CREATE INDEX idx_erro_ultima_vez ON operacao.erro (ultima_vez);

-- Empresas afetadas por erro, para contar as distintas. TEM empresa_id (é o nome certo da coluna), mas é dado de
-- plataforma: sem RLS, exceção registrada no RlsCoberturaTest. A exclusão de empresa apaga as linhas dela
-- (operacao.application.EmpresaExcluidaListener).
CREATE TABLE operacao.erro_empresa (
    erro_id    UUID NOT NULL REFERENCES operacao.erro (id) ON DELETE CASCADE,
    empresa_id UUID NOT NULL,
    PRIMARY KEY (erro_id, empresa_id)
);
CREATE INDEX idx_erro_empresa_empresa ON operacao.erro_empresa (empresa_id);
