-- Gaps de produto da Gestão Financeira (construtora pequena / empreiteira):
--  * categoria: o cadastro das categorias da empresa (o lançamento continua guardando o NOME, em texto, como sempre;
--    o cadastro só evita "Material", "material" e "Materiais" como três categorias e alimenta o relatório);
--  * contraparte: fornecedor ou cliente do lançamento ("quanto devo ao depósito X?");
--  * parcelamento: compra ou medição em N parcelas (cada parcela é um lançamento com parcela/parcelas);
--  * anexo: comprovante, nota ou boleto do lançamento (o conteúdo vai para a porta Arquivos, aqui só metadados);
--  * orcamento_item: orçado por categoria numa obra (orçado × realizado);
--  * aviso_de_vencimento: quem quer receber por e-mail as contas a vencer.
-- Tudo aditivo: colunas novas anuláveis, tabelas novas com RLS; os índices das colunas novas em tabelas que já
-- existem ficam na migration seguinte (CONCURRENTLY).

CREATE TABLE gestaofinanceira.categoria (
    id              UUID          PRIMARY KEY,
    empresa_id      UUID          NOT NULL,
    nome            VARCHAR(100)  NOT NULL,
    tipo            VARCHAR(10),
    ativa           BOOLEAN       NOT NULL DEFAULT TRUE,
    criado_em       TIMESTAMPTZ   NOT NULL,
    atualizado_em   TIMESTAMPTZ   NOT NULL DEFAULT now(),
    criado_por      UUID,
    atualizado_por  UUID,
    versao          BIGINT        NOT NULL DEFAULT 0,
    CONSTRAINT ck_categoria_tipo CHECK (tipo IS NULL OR tipo IN ('RECEITA', 'DESPESA'))
);
CREATE UNIQUE INDEX uq_categoria_empresa_nome ON gestaofinanceira.categoria (empresa_id, lower(nome));
SELECT public.aplicar_rls_tenant('gestaofinanceira.categoria');

-- As categorias que as empresas já usam viram o cadastro inicial (a grafia mais recente de cada nome).
INSERT INTO gestaofinanceira.categoria (id, empresa_id, nome, criado_em)
SELECT gen_random_uuid(), u.empresa_id, u.nome, now()
FROM (
    SELECT DISTINCT ON (empresa_id, lower(btrim(categoria))) empresa_id, btrim(categoria) AS nome
    FROM (
        SELECT empresa_id, categoria, criado_em FROM gestaofinanceira.lancamento
        UNION ALL
        SELECT empresa_id, categoria, criado_em FROM gestaofinanceira.lancamento_recorrente
    ) t
    WHERE btrim(categoria) <> ''
    ORDER BY empresa_id, lower(btrim(categoria)), criado_em DESC
) u;

CREATE TABLE gestaofinanceira.contraparte (
    id              UUID          PRIMARY KEY,
    empresa_id      UUID          NOT NULL,
    nome            VARCHAR(150)  NOT NULL,
    tipo            VARCHAR(12)   NOT NULL DEFAULT 'AMBOS',
    documento       VARCHAR(14),
    telefone        VARCHAR(30),
    email           VARCHAR(254),
    observacoes     VARCHAR(1000),
    ativa           BOOLEAN       NOT NULL DEFAULT TRUE,
    criado_em       TIMESTAMPTZ   NOT NULL,
    atualizado_em   TIMESTAMPTZ   NOT NULL DEFAULT now(),
    criado_por      UUID,
    atualizado_por  UUID,
    versao          BIGINT        NOT NULL DEFAULT 0,
    -- alvo das FKs compostas: lançamento e regra recorrente só apontam para contraparte da MESMA empresa
    CONSTRAINT uq_contraparte_empresa_id UNIQUE (empresa_id, id),
    CONSTRAINT ck_contraparte_tipo CHECK (tipo IN ('CLIENTE', 'FORNECEDOR', 'AMBOS'))
);
CREATE UNIQUE INDEX uq_contraparte_empresa_nome ON gestaofinanceira.contraparte (empresa_id, lower(nome));
SELECT public.aplicar_rls_tenant('gestaofinanceira.contraparte');

ALTER TABLE gestaofinanceira.lancamento
    ADD COLUMN contraparte_id UUID,
    ADD COLUMN parcelamento_id UUID,
    ADD COLUMN parcela INTEGER,
    ADD COLUMN parcelas INTEGER;
ALTER TABLE gestaofinanceira.lancamento
    ADD CONSTRAINT fk_lancamento_contraparte_tenant FOREIGN KEY (empresa_id, contraparte_id)
        REFERENCES gestaofinanceira.contraparte (empresa_id, id)
        DEFERRABLE INITIALLY IMMEDIATE NOT VALID;
ALTER TABLE gestaofinanceira.lancamento
    ADD CONSTRAINT ck_lancamento_parcela CHECK (
        (parcelamento_id IS NULL AND parcela IS NULL AND parcelas IS NULL)
        OR (parcelamento_id IS NOT NULL AND parcela BETWEEN 1 AND parcelas AND parcelas BETWEEN 2 AND 120)) NOT VALID;

ALTER TABLE gestaofinanceira.lancamento_recorrente
    ADD COLUMN contraparte_id UUID;
ALTER TABLE gestaofinanceira.lancamento_recorrente
    ADD CONSTRAINT fk_recorrente_contraparte_tenant FOREIGN KEY (empresa_id, contraparte_id)
        REFERENCES gestaofinanceira.contraparte (empresa_id, id)
        DEFERRABLE INITIALLY IMMEDIATE NOT VALID;

CREATE TABLE gestaofinanceira.anexo (
    id              UUID          PRIMARY KEY,
    empresa_id      UUID          NOT NULL,
    lancamento_id   UUID          NOT NULL,
    nome_arquivo    VARCHAR(255)  NOT NULL,
    tipo_conteudo   VARCHAR(50)   NOT NULL,
    tamanho         BIGINT        NOT NULL,
    sha256          VARCHAR(64)   NOT NULL,
    criado_em       TIMESTAMPTZ   NOT NULL,
    atualizado_em   TIMESTAMPTZ   NOT NULL DEFAULT now(),
    criado_por      UUID,
    atualizado_por  UUID,
    versao          BIGINT        NOT NULL DEFAULT 0,
    -- O lançamento não tem UNIQUE (empresa_id, id) para uma FK composta; o caso de uso confere a empresa e o RLS
    -- isola as linhas. DEFERRABLE como as outras: o restore por tenant recarrega as tabelas em qualquer ordem.
    CONSTRAINT fk_anexo_lancamento FOREIGN KEY (lancamento_id)
        REFERENCES gestaofinanceira.lancamento (id)
        DEFERRABLE INITIALLY IMMEDIATE
);
CREATE INDEX idx_anexo_empresa_lancamento ON gestaofinanceira.anexo (empresa_id, lancamento_id);
CREATE INDEX idx_anexo_lancamento ON gestaofinanceira.anexo (lancamento_id);
SELECT public.aplicar_rls_tenant('gestaofinanceira.anexo');

CREATE TABLE gestaofinanceira.orcamento_item (
    id              UUID           PRIMARY KEY,
    empresa_id      UUID           NOT NULL,
    obra_id         UUID           NOT NULL,
    categoria       VARCHAR(100)   NOT NULL,
    valor           NUMERIC(15, 2) NOT NULL,
    criado_em       TIMESTAMPTZ    NOT NULL,
    atualizado_em   TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por      UUID,
    atualizado_por  UUID,
    versao          BIGINT         NOT NULL DEFAULT 0,
    CONSTRAINT fk_orcamento_obra_tenant FOREIGN KEY (empresa_id, obra_id)
        REFERENCES gestaofinanceira.obra (empresa_id, id)
        DEFERRABLE INITIALLY IMMEDIATE,
    CONSTRAINT ck_orcamento_valor CHECK (valor >= 0)
);
-- Uma linha por categoria na obra; começa por empresa_id e cobre a FK composta (empresa_id, obra_id).
CREATE UNIQUE INDEX uq_orcamento_empresa_obra_categoria
    ON gestaofinanceira.orcamento_item (empresa_id, obra_id, lower(categoria));
SELECT public.aplicar_rls_tenant('gestaofinanceira.orcamento_item');

CREATE TABLE gestaofinanceira.aviso_de_vencimento (
    id                  UUID         PRIMARY KEY,
    empresa_id          UUID         NOT NULL,
    usuario_id          UUID         NOT NULL,
    receber_por_email   BOOLEAN      NOT NULL DEFAULT FALSE,
    dias_de_antecedencia INTEGER     NOT NULL DEFAULT 3,
    ultimo_envio        DATE,
    criado_em           TIMESTAMPTZ  NOT NULL,
    atualizado_em       TIMESTAMPTZ  NOT NULL DEFAULT now(),
    criado_por          UUID,
    atualizado_por      UUID,
    versao              BIGINT       NOT NULL DEFAULT 0,
    CONSTRAINT ck_aviso_dias CHECK (dias_de_antecedencia BETWEEN 0 AND 30)
);
CREATE UNIQUE INDEX uq_aviso_empresa_usuario ON gestaofinanceira.aviso_de_vencimento (empresa_id, usuario_id);
SELECT public.aplicar_rls_tenant('gestaofinanceira.aviso_de_vencimento');
