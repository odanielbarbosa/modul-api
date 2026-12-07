-- Índices de tabela com tenant começam por empresa_id (docs/adr/0001-multi-tenancy.md §5.5): performance
-- previsível por empresa e base para um particionamento futuro. Tabelas pequenas hoje; em volume, criar com
-- CREATE INDEX CONCURRENTLY numa migration fora de transação.

-- Fluxo de caixa: findBy...EmpresaIdAndTipoAndSituacaoNot...DataVencimentoBetween.
CREATE INDEX idx_lancamento_empresa_tipo_venc
    ON gestaofinanceira.lancamento (empresa_id, tipo, data_vencimento);
-- Projeção de recorrentes: ocorrências já efetivadas no período (e índice da FK composta abaixo).
CREATE INDEX idx_lancamento_empresa_recorrente
    ON gestaofinanceira.lancamento (empresa_id, recorrente_id, data_vencimento) WHERE recorrente_id IS NOT NULL;
-- Regras ativas da empresa.
CREATE INDEX idx_recorrente_empresa_ativo
    ON gestaofinanceira.lancamento_recorrente (empresa_id, ativo);

-- Cobertos pelos compostos: (empresa_id, data_vencimento) e (empresa_id, ativo).
DROP INDEX gestaofinanceira.idx_lancamento_empresa;
DROP INDEX gestaofinanceira.idx_lancamento_recorrente_empresa;

-- FK composta: no banco, um lançamento não aponta para regra recorrente de OUTRA empresa. NOT VALID: vale
-- para linhas novas/alteradas sem travar a migration por algum dado antigo; DEFERRABLE permite ao restore por
-- tenant (deploy/backup) recarregar as duas tabelas na mesma transação em qualquer ordem.
ALTER TABLE gestaofinanceira.lancamento_recorrente
    ADD CONSTRAINT uq_recorrente_empresa_id UNIQUE (empresa_id, id);
ALTER TABLE gestaofinanceira.lancamento
    ADD CONSTRAINT fk_lancamento_recorrente_tenant FOREIGN KEY (empresa_id, recorrente_id)
        REFERENCES gestaofinanceira.lancamento_recorrente (empresa_id, id)
        DEFERRABLE INITIALLY IMMEDIATE NOT VALID;
