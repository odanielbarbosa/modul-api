-- Módulo Leads (prospecção): schema próprio, grants da aplicação (modul_app) e as tabelas com tenant (empresa_id)
-- protegidas por RLS (docs/adr/0001-multi-tenancy.md §5.3; RlsCoberturaTest confere).
--   lead          = empresa da base pública do CNPJ que a empresa guardou para prospectar: foto dos dados da PESSOA
--                   JURÍDICA (sem sócios, LGPD) + acompanhamento do funil (etapa, anotações, próximo contato).
--   uso_da_busca  = buscas na base pública por empresa e dia (cota diária).
CREATE SCHEMA IF NOT EXISTS leads;
SELECT public.conceder_ao_app('leads');

CREATE TABLE leads.lead (
    id               UUID           PRIMARY KEY,
    empresa_id       UUID           NOT NULL,
    cnpj             VARCHAR(14)    NOT NULL,
    razao_social     VARCHAR(200)   NOT NULL,
    nome_fantasia    VARCHAR(200),
    cnae_codigo      VARCHAR(7),
    cnae_descricao   VARCHAR(300),
    municipio        VARCHAR(120),
    municipio_ibge   INTEGER,
    uf               VARCHAR(2),
    telefone         VARCHAR(40),
    email            VARCHAR(200),
    porte            VARCHAR(60),
    data_abertura    DATE,
    ativa            BOOLEAN        NOT NULL,
    etapa            VARCHAR(20)    NOT NULL,
    anotacoes        VARCHAR(2000),
    proximo_contato  DATE,
    criado_em        TIMESTAMPTZ    NOT NULL,
    atualizado_em    TIMESTAMPTZ    NOT NULL DEFAULT now(),
    criado_por       UUID,
    atualizado_por   UUID,
    versao           BIGINT         NOT NULL DEFAULT 0,
    CONSTRAINT ck_lead_etapa CHECK (etapa IN ('NOVO', 'CONTATADO', 'INTERESSADO', 'CLIENTE', 'DESCARTADO')),
    -- A mesma empresa da base entra uma vez só nos leads de cada empresa (segura a corrida de dois cliques).
    CONSTRAINT uq_lead_empresa_cnpj UNIQUE (empresa_id, cnpj)
);
-- Toda consulta filtra pela empresa: os índices começam por empresa_id.
CREATE INDEX idx_lead_empresa_razao_social ON leads.lead (empresa_id, razao_social);
CREATE INDEX idx_lead_empresa_etapa ON leads.lead (empresa_id, etapa);

SELECT public.aplicar_rls_tenant('leads.lead');

CREATE TABLE leads.uso_da_busca (
    empresa_id  UUID     NOT NULL,
    dia         DATE     NOT NULL,
    buscas      INTEGER  NOT NULL DEFAULT 0,
    CONSTRAINT pk_uso_da_busca PRIMARY KEY (empresa_id, dia)
);

SELECT public.aplicar_rls_tenant('leads.uso_da_busca');
