-- Outbox de e-mail (shared.email): o EmailSolicitado publicado num caso de uso vira uma linha aqui na MESMA transação
-- (rollback = nenhum e-mail); depois do commit o envio é tentado na hora, fora da thread do request, e a tarefa de
-- reenvio (modul.email.reenvio) tenta de novo com espera crescente (1 min, 5 min, 30 min, 2 h, 6 h) até virar FALHOU.
-- PII mínimo: o endereço e o corpo saem da linha assim que o e-mail é enviado (fica só o endereço mascarado e o
-- assunto, para o Console contar); a falha definitiva guarda os dois até a retenção curta (para o operador reenviar).
-- Dado do kernel e da plataforma (alertas do operador também passam aqui): sem empresa_id, sem RLS.
CREATE TABLE shared.email_pendente (
    id                   UUID          PRIMARY KEY,
    para                 VARCHAR(320),
    para_mascarado       VARCHAR(320)  NOT NULL,
    assunto              VARCHAR(500)  NOT NULL,
    corpo_html           TEXT,
    situacao             VARCHAR(20)   NOT NULL CHECK (situacao IN ('PENDENTE', 'ENVIADO', 'FALHOU')),
    tentativas           INTEGER       NOT NULL DEFAULT 0,
    proxima_tentativa_em TIMESTAMPTZ   NOT NULL,
    em_envio_ate         TIMESTAMPTZ,
    ultimo_erro          VARCHAR(500),
    request_id           VARCHAR(64),
    criado_em            TIMESTAMPTZ   NOT NULL,
    finalizado_em        TIMESTAMPTZ
);
CREATE INDEX idx_email_pendente_fila ON shared.email_pendente (situacao, proxima_tentativa_em);
CREATE INDEX idx_email_pendente_finalizado ON shared.email_pendente (finalizado_em);
