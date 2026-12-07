-- Índices em leads.lead (tabela que já existe): CONCURRENTLY, numa migration só deles (skill migration-segura).
--   uq_lead_empresa_id          = (empresa_id, id) único: alvo da FK composta de leads.interacao (uma interação não
--                                 aponta para lead de OUTRA empresa).
--   idx_lead_empresa_proximo    = "para contatar hoje" (contagem e filtro proximoContatoAte) e ordenação pelo
--                                 próximo contato.
DROP INDEX CONCURRENTLY IF EXISTS leads.uq_lead_empresa_id;
CREATE UNIQUE INDEX CONCURRENTLY uq_lead_empresa_id ON leads.lead (empresa_id, id);
DROP INDEX CONCURRENTLY IF EXISTS leads.idx_lead_empresa_proximo_contato;
CREATE INDEX CONCURRENTLY idx_lead_empresa_proximo_contato ON leads.lead (empresa_id, proximo_contato);
