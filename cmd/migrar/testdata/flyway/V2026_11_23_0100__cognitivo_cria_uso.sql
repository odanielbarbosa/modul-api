-- Módulo ModulAI Cognitivo: só o uso por empresa e dia (cota diária e tokens gastos no provedor do modelo). O texto
-- dos pedidos NÃO é guardado. Tabela com empresa_id e RLS (RlsCoberturaTest confere).
CREATE SCHEMA IF NOT EXISTS cognitivo;
SELECT public.conceder_ao_app('cognitivo');

CREATE TABLE cognitivo.uso (
    empresa_id  UUID     NOT NULL,
    dia         DATE     NOT NULL,
    pedidos     INTEGER  NOT NULL DEFAULT 0,
    tokens      BIGINT   NOT NULL DEFAULT 0,
    CONSTRAINT pk_uso PRIMARY KEY (empresa_id, dia)
);

SELECT public.aplicar_rls_tenant('cognitivo.uso');
