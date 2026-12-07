-- Módulo Gestão de Estoque: schema próprio, grants da aplicação (modul_app) e as tabelas com tenant (empresa_id)
-- protegidas por RLS (docs/adr/0001-multi-tenancy.md §5.3; RlsCoberturaTest confere). Materiais, locais (depósito,
-- obra...), movimentos (entrada, saída, transferência e ajuste de contagem, imutáveis; cancelar marca e reverte) e o
-- saldo de cada material em cada local, mantido na mesma transação do movimento. As FKs são compostas pela empresa:
-- um movimento ou saldo só aponta para material e local da MESMA empresa.
CREATE SCHEMA IF NOT EXISTS estoque;
SELECT public.conceder_ao_app('estoque');

CREATE TABLE estoque.material (
    id             UUID           PRIMARY KEY,
    empresa_id     UUID           NOT NULL,
    nome           VARCHAR(120)   NOT NULL,
    codigo         VARCHAR(40),
    unidade        VARCHAR(20)    NOT NULL,
    estoque_minimo NUMERIC(14, 3),
    ativo          BOOLEAN        NOT NULL DEFAULT TRUE,
    observacao     VARCHAR(500),
    criado_em      TIMESTAMPTZ    NOT NULL,
    atualizado_em  TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por     UUID,
    atualizado_por UUID,
    versao         BIGINT         NOT NULL DEFAULT 0,
    CONSTRAINT uq_material_empresa_id UNIQUE (empresa_id, id),
    CONSTRAINT ck_material_estoque_minimo CHECK (estoque_minimo IS NULL OR estoque_minimo >= 0)
);
-- Toda consulta filtra pela empresa: os índices começam por empresa_id. Nome único na empresa, sem diferenciar
-- maiúsculas.
CREATE UNIQUE INDEX uq_material_empresa_nome ON estoque.material (empresa_id, lower(nome));
SELECT public.aplicar_rls_tenant('estoque.material');

CREATE TABLE estoque.local (
    id             UUID           PRIMARY KEY,
    empresa_id     UUID           NOT NULL,
    nome           VARCHAR(120)   NOT NULL,
    descricao      VARCHAR(500),
    ativo          BOOLEAN        NOT NULL DEFAULT TRUE,
    criado_em      TIMESTAMPTZ    NOT NULL,
    atualizado_em  TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por     UUID,
    atualizado_por UUID,
    versao         BIGINT         NOT NULL DEFAULT 0,
    CONSTRAINT uq_local_empresa_id UNIQUE (empresa_id, id)
);
CREATE UNIQUE INDEX uq_local_empresa_nome ON estoque.local (empresa_id, lower(nome));
SELECT public.aplicar_rls_tenant('estoque.local');

CREATE TABLE estoque.movimento (
    id               UUID           PRIMARY KEY,
    empresa_id       UUID           NOT NULL,
    tipo             VARCHAR(20)    NOT NULL,
    material_id      UUID           NOT NULL,
    local_origem_id  UUID,
    local_destino_id UUID,
    quantidade       NUMERIC(14, 3) NOT NULL,
    custo_unitario   NUMERIC(15, 2),
    saldo_contado    NUMERIC(14, 3),
    data             DATE           NOT NULL,
    observacao       VARCHAR(500),
    cancelado_em     TIMESTAMPTZ,
    criado_em        TIMESTAMPTZ    NOT NULL,
    atualizado_em    TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por       UUID,
    atualizado_por   UUID,
    versao           BIGINT         NOT NULL DEFAULT 0,
    CONSTRAINT fk_movimento_material FOREIGN KEY (empresa_id, material_id)
        REFERENCES estoque.material (empresa_id, id),
    CONSTRAINT fk_movimento_local_origem FOREIGN KEY (empresa_id, local_origem_id)
        REFERENCES estoque.local (empresa_id, id),
    CONSTRAINT fk_movimento_local_destino FOREIGN KEY (empresa_id, local_destino_id)
        REFERENCES estoque.local (empresa_id, id),
    CONSTRAINT ck_movimento_tipo CHECK (tipo IN ('ENTRADA', 'SAIDA', 'TRANSFERENCIA', 'AJUSTE')),
    CONSTRAINT ck_movimento_quantidade CHECK (quantidade > 0),
    CONSTRAINT ck_movimento_custo CHECK (custo_unitario IS NULL OR custo_unitario >= 0),
    -- entrada: só destino; saída: só origem; transferência: os dois, diferentes; ajuste: um dos dois (o sentido da
    -- diferença da contagem)
    CONSTRAINT ck_movimento_locais CHECK (
        (tipo = 'ENTRADA' AND local_origem_id IS NULL AND local_destino_id IS NOT NULL)
        OR (tipo = 'SAIDA' AND local_origem_id IS NOT NULL AND local_destino_id IS NULL)
        OR (tipo = 'TRANSFERENCIA' AND local_origem_id IS NOT NULL AND local_destino_id IS NOT NULL
            AND local_origem_id <> local_destino_id)
        OR (tipo = 'AJUSTE' AND (local_origem_id IS NULL) <> (local_destino_id IS NULL)))
);
CREATE INDEX idx_movimento_empresa_data ON estoque.movimento (empresa_id, data DESC, criado_em DESC);
CREATE INDEX idx_movimento_empresa_material ON estoque.movimento (empresa_id, material_id);
CREATE INDEX idx_movimento_empresa_local_origem ON estoque.movimento (empresa_id, local_origem_id);
CREATE INDEX idx_movimento_empresa_local_destino ON estoque.movimento (empresa_id, local_destino_id);
SELECT public.aplicar_rls_tenant('estoque.movimento');

CREATE TABLE estoque.saldo (
    empresa_id  UUID           NOT NULL,
    material_id UUID           NOT NULL,
    local_id    UUID           NOT NULL,
    quantidade  NUMERIC(14, 3) NOT NULL DEFAULT 0,
    PRIMARY KEY (empresa_id, material_id, local_id),
    CONSTRAINT fk_saldo_material FOREIGN KEY (empresa_id, material_id)
        REFERENCES estoque.material (empresa_id, id),
    CONSTRAINT fk_saldo_local FOREIGN KEY (empresa_id, local_id)
        REFERENCES estoque.local (empresa_id, id),
    CONSTRAINT ck_saldo_nao_negativo CHECK (quantidade >= 0)
);
CREATE INDEX idx_saldo_empresa_local ON estoque.saldo (empresa_id, local_id);
SELECT public.aplicar_rls_tenant('estoque.saldo');
