-- Auditoria (quem/quando criou e alterou) e lock otimista (versao) das tabelas com tenant do módulo.
-- Mapeadas pela EntidadeAuditada (shared.persistence). Linhas existentes: atualizado_em = data de
-- criação, autores desconhecidos (NULL) e versao 0.

ALTER TABLE gestaofinanceira.lancamento
    ADD COLUMN atualizado_em  TIMESTAMPTZ,
    ADD COLUMN criado_por     UUID,
    ADD COLUMN atualizado_por UUID,
    ADD COLUMN versao         BIGINT NOT NULL DEFAULT 0;
UPDATE gestaofinanceira.lancamento SET atualizado_em = criado_em;
ALTER TABLE gestaofinanceira.lancamento ALTER COLUMN atualizado_em SET DEFAULT now();
ALTER TABLE gestaofinanceira.lancamento ALTER COLUMN atualizado_em SET NOT NULL;

ALTER TABLE gestaofinanceira.lancamento_recorrente
    ADD COLUMN atualizado_em  TIMESTAMPTZ,
    ADD COLUMN criado_por     UUID,
    ADD COLUMN atualizado_por UUID,
    ADD COLUMN versao         BIGINT NOT NULL DEFAULT 0;
UPDATE gestaofinanceira.lancamento_recorrente SET atualizado_em = criado_em;
ALTER TABLE gestaofinanceira.lancamento_recorrente ALTER COLUMN atualizado_em SET DEFAULT now();
ALTER TABLE gestaofinanceira.lancamento_recorrente ALTER COLUMN atualizado_em SET NOT NULL;
