-- Gestão de Contratos: reajuste anual (data-base = aniversário do início) e histórico de alterações (aditivos,
-- reajustes, renovações). Só aditiva: colunas novas anuláveis e uma tabela nova com empresa_id e RLS.

-- A data-base do último reajuste aplicado (nula = nenhum registrado) e a data-base para a qual o aviso de reajuste
-- já saiu (uma vez por data-base, como aviso_enviado_para_fim).
ALTER TABLE contratos.contrato ADD COLUMN ultimo_reajuste_em DATE;
ALTER TABLE contratos.contrato ADD COLUMN aviso_reajuste_enviado_para DATE;

CREATE TABLE contratos.alteracao (
    id              UUID           PRIMARY KEY,
    empresa_id      UUID           NOT NULL,
    contrato_id     UUID           NOT NULL,
    tipo            VARCHAR(20)    NOT NULL,
    data            DATE           NOT NULL,
    descricao       VARCHAR(1000)  NOT NULL,
    valor_anterior  NUMERIC(15, 2),
    valor_novo      NUMERIC(15, 2),
    fim_anterior    DATE,
    fim_novo        DATE,
    percentual      NUMERIC(9, 4),
    -- quem fez: o usuário (id e nome na hora); os dois nulos = a rotina diária (sistema)
    usuario_id      UUID,
    usuario_nome    VARCHAR(200),
    criado_em       TIMESTAMPTZ    NOT NULL,
    atualizado_em   TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por      UUID,
    atualizado_por  UUID,
    versao          BIGINT         NOT NULL DEFAULT 0,
    -- a alteração só aponta para contrato da MESMA empresa
    CONSTRAINT fk_alteracao_contrato_tenant FOREIGN KEY (empresa_id, contrato_id)
        REFERENCES contratos.contrato (empresa_id, id)
);
-- Começa por empresa_id (RLS), cobre a FK composta e serve a lista do contrato (mais recente primeiro).
CREATE INDEX idx_alteracao_empresa_contrato ON contratos.alteracao (empresa_id, contrato_id, criado_em);

SELECT public.aplicar_rls_tenant('contratos.alteracao');
