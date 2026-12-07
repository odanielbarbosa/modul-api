-- Índice da coluna nova (skill migration-segura: CONCURRENTLY, numa migration só dele): as contas de um contrato.
DROP INDEX CONCURRENTLY IF EXISTS gestaofinanceira.idx_lancamento_empresa_contrato;
CREATE INDEX CONCURRENTLY idx_lancamento_empresa_contrato
    ON gestaofinanceira.lancamento (empresa_id, contrato_id);
