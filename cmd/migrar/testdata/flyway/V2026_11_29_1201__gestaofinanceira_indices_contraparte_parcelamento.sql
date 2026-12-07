-- Índices das colunas novas de lancamento e lancamento_recorrente (skill migration-segura: CONCURRENTLY, numa
-- migration só deles). Começam por empresa_id (RLS, IndicesTest) e cobrem as FKs compostas e o filtro por
-- fornecedor/cliente e por parcelamento.
DROP INDEX CONCURRENTLY IF EXISTS gestaofinanceira.idx_lancamento_empresa_contraparte;
CREATE INDEX CONCURRENTLY idx_lancamento_empresa_contraparte
    ON gestaofinanceira.lancamento (empresa_id, contraparte_id);
DROP INDEX CONCURRENTLY IF EXISTS gestaofinanceira.idx_lancamento_empresa_parcelamento;
CREATE INDEX CONCURRENTLY idx_lancamento_empresa_parcelamento
    ON gestaofinanceira.lancamento (empresa_id, parcelamento_id);
DROP INDEX CONCURRENTLY IF EXISTS gestaofinanceira.idx_recorrente_empresa_contraparte;
CREATE INDEX CONCURRENTLY idx_recorrente_empresa_contraparte
    ON gestaofinanceira.lancamento_recorrente (empresa_id, contraparte_id);
