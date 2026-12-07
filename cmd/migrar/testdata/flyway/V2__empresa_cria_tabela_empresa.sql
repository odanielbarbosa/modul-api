-- Tabela do agregado Empresa (tenant). Sem coluna empresa_id: este contexto DEFINE os tenants.
CREATE TABLE empresa.empresa (
    id            UUID         PRIMARY KEY,
    razao_social  VARCHAR(255) NOT NULL,
    nome_fantasia VARCHAR(255),
    cnpj          VARCHAR(14)  NOT NULL UNIQUE,
    situacao      VARCHAR(20)  NOT NULL,
    criada_em     TIMESTAMPTZ  NOT NULL
);
