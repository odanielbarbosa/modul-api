-- Obras (custo por obra): cada obra da empreiteira é como um pequeno negócio, e os lançamentos (e as regras
-- recorrentes, cujas ocorrências herdam a obra) podem apontar para uma. Tabela nova com empresa_id e RLS
-- (docs/adr/0001-multi-tenancy.md §5.3; RlsCoberturaTest confere). Só aditiva: obra_id nasce anulável (sem obra =
-- despesa ou receita geral da empresa); os índices de obra_id nas tabelas que já existem ficam na migration seguinte
-- (CREATE INDEX CONCURRENTLY, fora de transação).
CREATE TABLE gestaofinanceira.obra (
    id                UUID           PRIMARY KEY,
    empresa_id        UUID           NOT NULL,
    nome              VARCHAR(150)   NOT NULL,
    cliente           VARCHAR(150),
    endereco          VARCHAR(300),
    data_inicio       DATE,
    data_fim          DATE,
    situacao          VARCHAR(20)    NOT NULL DEFAULT 'EM_ANDAMENTO',
    valor_contratado  NUMERIC(15, 2),
    criado_em         TIMESTAMPTZ    NOT NULL,
    atualizado_em     TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por        UUID,
    atualizado_por    UUID,
    versao            BIGINT         NOT NULL DEFAULT 0,
    -- alvo das FKs compostas: lançamento e regra recorrente só apontam para obra da MESMA empresa
    CONSTRAINT uq_obra_empresa_id UNIQUE (empresa_id, id),
    CONSTRAINT ck_obra_periodo CHECK (data_fim IS NULL OR data_inicio IS NULL OR data_fim >= data_inicio),
    CONSTRAINT ck_obra_valor_contratado CHECK (valor_contratado IS NULL OR valor_contratado >= 0)
);
-- Nome único na empresa sem diferenciar maiúsculas (o caso de uso confere antes: 409 OBRA_JA_EXISTE); começa por
-- empresa_id e serve à listagem ordenada por nome.
CREATE UNIQUE INDEX uq_obra_empresa_nome ON gestaofinanceira.obra (empresa_id, lower(nome));

SELECT public.conceder_ao_app('gestaofinanceira');
SELECT public.aplicar_rls_tenant('gestaofinanceira.obra');

-- FK composta NOT VALID (as linhas antigas têm obra_id nulo) e DEFERRABLE, como a do recorrente: o restore por
-- tenant recarrega as tabelas na mesma transação em qualquer ordem.
ALTER TABLE gestaofinanceira.lancamento
    ADD COLUMN obra_id UUID;
ALTER TABLE gestaofinanceira.lancamento
    ADD CONSTRAINT fk_lancamento_obra_tenant FOREIGN KEY (empresa_id, obra_id)
        REFERENCES gestaofinanceira.obra (empresa_id, id)
        DEFERRABLE INITIALLY IMMEDIATE NOT VALID;

ALTER TABLE gestaofinanceira.lancamento_recorrente
    ADD COLUMN obra_id UUID;
ALTER TABLE gestaofinanceira.lancamento_recorrente
    ADD CONSTRAINT fk_recorrente_obra_tenant FOREIGN KEY (empresa_id, obra_id)
        REFERENCES gestaofinanceira.obra (empresa_id, id)
        DEFERRABLE INITIALLY IMMEDIATE NOT VALID;
