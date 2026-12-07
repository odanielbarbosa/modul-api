-- Lançamentos financeiros (módulo de negócio, tenant-scoped: empresa_id em toda linha — ver §8.1).
CREATE TABLE gestaofinanceira.lancamento (
    id              UUID          PRIMARY KEY,
    empresa_id      UUID          NOT NULL,
    tipo            VARCHAR(10)   NOT NULL,
    valor           NUMERIC(15,2) NOT NULL,
    descricao       VARCHAR(255)  NOT NULL,
    categoria       VARCHAR(100)  NOT NULL,
    situacao        VARCHAR(20)   NOT NULL,
    data_vencimento DATE          NOT NULL,
    data_pagamento  DATE,
    criado_em       TIMESTAMPTZ   NOT NULL
);

CREATE INDEX idx_lancamento_empresa ON gestaofinanceira.lancamento (empresa_id);
CREATE INDEX idx_lancamento_empresa_venc ON gestaofinanceira.lancamento (empresa_id, data_vencimento);
