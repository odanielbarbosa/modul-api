-- Histórico de interações do lead (linha do tempo: ligação, WhatsApp, e-mail, reunião, visita, nota), no lugar de
-- um campo único de anotações (que continua existindo). Autor = id e nome de quem registrou (o nome é uma foto, a
-- linha do tempo não muda se o usuário mudar de nome ou sair). Excluir o lead apaga as interações (ON DELETE
-- CASCADE); a exclusão da empresa apaga as interações antes dos leads (LimpezaDaEmpresa).
CREATE TABLE leads.interacao (
    id              UUID           PRIMARY KEY,
    empresa_id      UUID           NOT NULL,
    lead_id         UUID           NOT NULL,
    tipo            VARCHAR(20)    NOT NULL,
    data_hora       TIMESTAMPTZ    NOT NULL,
    texto           VARCHAR(2000)  NOT NULL,
    autor_id        UUID           NOT NULL,
    autor_nome      VARCHAR(200)   NOT NULL,
    criado_em       TIMESTAMPTZ    NOT NULL,
    atualizado_em   TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por      UUID,
    atualizado_por  UUID,
    versao          BIGINT         NOT NULL DEFAULT 0,
    CONSTRAINT ck_interacao_tipo CHECK (tipo IN ('LIGACAO', 'WHATSAPP', 'EMAIL', 'REUNIAO', 'VISITA', 'NOTA')),
    CONSTRAINT fk_interacao_lead_tenant FOREIGN KEY (empresa_id, lead_id)
        REFERENCES leads.lead (empresa_id, id) ON DELETE CASCADE
);
-- Começa por empresa_id (RLS), cobre a FK composta e a linha do tempo (mais recente primeiro) e a última interação
-- de cada lead (exportação).
CREATE INDEX idx_interacao_empresa_lead_data ON leads.interacao (empresa_id, lead_id, data_hora);

SELECT public.aplicar_rls_tenant('leads.interacao');
