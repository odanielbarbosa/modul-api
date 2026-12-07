-- Contratos e licenças. empresa_id referencia o tenant (vínculo validado via EmpresaApi, sem FK
-- física entre schemas de contextos diferentes).
CREATE TABLE contratolicenca.contrato (
    id              UUID         PRIMARY KEY,
    empresa_id      UUID         NOT NULL,
    status          VARCHAR(20)  NOT NULL,
    inicio_vigencia DATE         NOT NULL,
    fim_vigencia    DATE,
    criado_em       TIMESTAMPTZ  NOT NULL
);

CREATE TABLE contratolicenca.licenca (
    id          UUID         PRIMARY KEY,
    empresa_id  UUID         NOT NULL,
    contrato_id UUID         NOT NULL,
    modulo      VARCHAR(40)  NOT NULL,
    status      VARCHAR(20)  NOT NULL,
    validade    DATE,
    criada_em   TIMESTAMPTZ  NOT NULL
);

CREATE INDEX idx_contrato_empresa ON contratolicenca.contrato (empresa_id);
CREATE INDEX idx_licenca_empresa_modulo ON contratolicenca.licenca (empresa_id, modulo);
