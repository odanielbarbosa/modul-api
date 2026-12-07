-- Índices de obra_id nas tabelas que já existem (skill migration-segura: CONCURRENTLY, numa migration só deles).
-- Começam por empresa_id (RLS, IndicesTest) e cobrem as FKs compostas (empresa_id, obra_id): a listagem e o resumo
-- por obra, a regra "obra em uso" da exclusão e a exclusão da empresa em lotes.
DROP INDEX CONCURRENTLY IF EXISTS gestaofinanceira.idx_lancamento_empresa_obra;
CREATE INDEX CONCURRENTLY idx_lancamento_empresa_obra
    ON gestaofinanceira.lancamento (empresa_id, obra_id);
DROP INDEX CONCURRENTLY IF EXISTS gestaofinanceira.idx_recorrente_empresa_obra;
CREATE INDEX CONCURRENTLY idx_recorrente_empresa_obra
    ON gestaofinanceira.lancamento_recorrente (empresa_id, obra_id);
