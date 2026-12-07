-- Usuário do contexto identidadeacesso. empresa_id referencia o tenant (sem FK física entre schemas
-- de contextos diferentes — o vínculo é validado via EmpresaApi). E-mail é único globalmente (login).
CREATE TABLE identidadeacesso.usuario (
    id          UUID         PRIMARY KEY,
    empresa_id  UUID         NOT NULL,
    nome        VARCHAR(255) NOT NULL,
    email       VARCHAR(255) NOT NULL UNIQUE,
    senha_hash  VARCHAR(255) NOT NULL,
    papeis      VARCHAR(255) NOT NULL,
    situacao    VARCHAR(20)  NOT NULL,
    criado_em   TIMESTAMPTZ  NOT NULL
);

CREATE INDEX idx_usuario_empresa ON identidadeacesso.usuario (empresa_id);
