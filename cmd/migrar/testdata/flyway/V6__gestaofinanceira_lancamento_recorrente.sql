-- Lançamentos recorrentes (módulo de negócio, tenant-scoped: empresa_id em toda linha — ver §8.1).
CREATE TABLE gestaofinanceira.lancamento_recorrente (
    id               UUID          PRIMARY KEY,
    empresa_id       UUID          NOT NULL,
    tipo             VARCHAR(10)   NOT NULL,
    valor            NUMERIC(15,2) NOT NULL,
    descricao        VARCHAR(255)  NOT NULL,
    categoria        VARCHAR(100)  NOT NULL,
    periodicidade    VARCHAR(10)   NOT NULL,
    data_base        DATE          NOT NULL,
    vigencia_inicio  DATE          NOT NULL,
    vigencia_fim     DATE,
    ativo            BOOLEAN       NOT NULL,
    criado_em        TIMESTAMPTZ   NOT NULL
);

CREATE INDEX idx_lancamento_recorrente_empresa ON gestaofinanceira.lancamento_recorrente (empresa_id);

-- Adiciona a coluna recorrente_id à tabela lancamento
ALTER TABLE gestaofinanceira.lancamento ADD COLUMN recorrente_id UUID;
