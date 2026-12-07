-- Índice da coluna nova (skill migration-segura: CONCURRENTLY, numa migration só dele): os contratos de uma obra.
DROP INDEX CONCURRENTLY IF EXISTS contratos.idx_contrato_empresa_obra;
CREATE INDEX CONCURRENTLY idx_contrato_empresa_obra
    ON contratos.contrato (empresa_id, obra_id);
