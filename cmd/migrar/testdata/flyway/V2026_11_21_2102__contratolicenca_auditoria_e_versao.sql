-- Auditoria (quem/quando criou e alterou) e lock otimista (versao) das tabelas com tenant do módulo.
-- Mapeadas pela EntidadeAuditada (shared.persistence). Linhas existentes: atualizado_em = data de
-- criação, autores desconhecidos (NULL) e versao 0.

ALTER TABLE contratolicenca.contrato
    ADD COLUMN atualizado_em  TIMESTAMPTZ,
    ADD COLUMN criado_por     UUID,
    ADD COLUMN atualizado_por UUID,
    ADD COLUMN versao         BIGINT NOT NULL DEFAULT 0;
UPDATE contratolicenca.contrato SET atualizado_em = criado_em;
ALTER TABLE contratolicenca.contrato ALTER COLUMN atualizado_em SET DEFAULT now();
ALTER TABLE contratolicenca.contrato ALTER COLUMN atualizado_em SET NOT NULL;

ALTER TABLE contratolicenca.licenca
    ADD COLUMN atualizado_em  TIMESTAMPTZ,
    ADD COLUMN criado_por     UUID,
    ADD COLUMN atualizado_por UUID,
    ADD COLUMN versao         BIGINT NOT NULL DEFAULT 0;
UPDATE contratolicenca.licenca SET atualizado_em = criada_em;
ALTER TABLE contratolicenca.licenca ALTER COLUMN atualizado_em SET DEFAULT now();
ALTER TABLE contratolicenca.licenca ALTER COLUMN atualizado_em SET NOT NULL;
