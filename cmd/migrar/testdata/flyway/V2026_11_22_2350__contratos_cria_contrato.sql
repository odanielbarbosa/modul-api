-- Módulo Gestão de Contratos: schema próprio, grants da aplicação (modul_app), os contratos da empresa com clientes,
-- fornecedores e parceiros e os anexos (metadados; o arquivo fica no disco, porta Arquivos do kernel). Toda tabela
-- tem empresa_id e RLS (docs/adr/0001-multi-tenancy.md §5.3; RlsCoberturaTest confere).
CREATE SCHEMA IF NOT EXISTS contratos;
SELECT public.conceder_ao_app('contratos');

CREATE TABLE contratos.contrato (
    id                      UUID           PRIMARY KEY,
    empresa_id              UUID           NOT NULL,
    numero                  BIGINT         NOT NULL,
    tipo                    VARCHAR(20)    NOT NULL,
    titulo                  VARCHAR(200)   NOT NULL,
    parte_nome              VARCHAR(200)   NOT NULL,
    parte_documento         VARCHAR(14),
    parte_email             VARCHAR(254),
    valor                   NUMERIC(15, 2),
    periodicidade           VARCHAR(20),
    data_inicio             DATE           NOT NULL,
    data_fim                DATE,
    renovacao_automatica    BOOLEAN        NOT NULL DEFAULT false,
    meses_de_renovacao      INTEGER,
    indice_de_reajuste      VARCHAR(20)    NOT NULL DEFAULT 'NENHUM',
    dias_de_aviso           INTEGER        NOT NULL DEFAULT 30,
    -- data_fim - dias_de_aviso (nula sem fim ou sem aviso): o filtro "a vencer" vira comparação simples de data.
    inicio_do_aviso         DATE,
    email_de_aviso          VARCHAR(254),
    observacoes             VARCHAR(2000),
    encerrado_em            DATE,
    motivo_do_encerramento  VARCHAR(500),
    aviso_enviado_para_fim  DATE,
    criado_em               TIMESTAMPTZ    NOT NULL,
    atualizado_em           TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por              UUID,
    atualizado_por          UUID,
    versao                  BIGINT         NOT NULL DEFAULT 0,
    CONSTRAINT uq_contrato_empresa_numero UNIQUE (empresa_id, numero),
    -- alvo da FK composta do anexo: o anexo só aponta para contrato da MESMA empresa
    CONSTRAINT uq_contrato_empresa_id UNIQUE (empresa_id, id),
    CONSTRAINT ck_contrato_vigencia CHECK (data_fim IS NULL OR data_fim >= data_inicio)
);
-- Toda consulta filtra pela empresa: os índices começam por empresa_id. A rotina diária e o filtro de situação
-- leem pela data de fim.
CREATE INDEX idx_contrato_empresa_fim ON contratos.contrato (empresa_id, data_fim);
CREATE INDEX idx_contrato_empresa_titulo ON contratos.contrato (empresa_id, titulo);

SELECT public.aplicar_rls_tenant('contratos.contrato');

CREATE TABLE contratos.anexo (
    id              UUID          PRIMARY KEY,
    empresa_id      UUID          NOT NULL,
    contrato_id     UUID          NOT NULL,
    nome_arquivo    VARCHAR(255)  NOT NULL,
    tamanho         BIGINT        NOT NULL,
    sha256          VARCHAR(64)   NOT NULL,
    criado_em       TIMESTAMPTZ   NOT NULL,
    atualizado_em   TIMESTAMPTZ   NOT NULL DEFAULT now(),
    criado_por      UUID,
    atualizado_por  UUID,
    versao          BIGINT        NOT NULL DEFAULT 0,
    CONSTRAINT fk_anexo_contrato_tenant FOREIGN KEY (empresa_id, contrato_id)
        REFERENCES contratos.contrato (empresa_id, id)
);
-- Começa por empresa_id (RLS) e cobre a FK composta.
CREATE INDEX idx_anexo_empresa_contrato ON contratos.anexo (empresa_id, contrato_id);

SELECT public.aplicar_rls_tenant('contratos.anexo');
