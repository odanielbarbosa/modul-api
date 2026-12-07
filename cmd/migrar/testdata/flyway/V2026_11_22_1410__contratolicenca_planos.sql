-- Planos e pacotes de módulos (fase 6): sem preço — módulos + limite de usuários opcional. O que a empresa pode usar
-- passa a ser o plano dela ∪ as licenças vigentes (avulsas ou de contrato), no mesmo gate por rota.
--
-- contratolicenca.plano: catálogo da PLATAFORMA (só o operador mexe, LICENCAS_*): sem empresa_id e sem RLS.
-- modulos = códigos do catálogo em CSV (como os acessos do usuário). No máximo um plano padrão (o das empresas novas).
--
-- contratolicenca.plano_empresa: o plano de cada empresa (no máximo um: a chave é a empresa). Dado da empresa: RLS.
--
-- Migração dos dados: nenhuma empresa ganha plano e nenhum plano é criado — as empresas existentes continuam com as
-- licenças que têm (não há mapeamento óbvio de licenças para um plano). Enquanto não houver plano padrão, empresa
-- nova continua recebendo o contrato padrão do catálogo, como antes.
SELECT public.conceder_ao_app('contratolicenca');

CREATE TABLE contratolicenca.plano (
    id                 UUID          PRIMARY KEY,
    codigo             VARCHAR(40)   NOT NULL,
    nome               VARCHAR(120)  NOT NULL,
    descricao          VARCHAR(500),
    modulos            VARCHAR(1000) NOT NULL DEFAULT '',
    limite_usuarios    INTEGER       CHECK (limite_usuarios IS NULL OR limite_usuarios >= 1),
    ativo              BOOLEAN       NOT NULL DEFAULT true,
    padrao             BOOLEAN       NOT NULL DEFAULT false,
    criado_em          TIMESTAMPTZ   NOT NULL,
    atualizado_em      TIMESTAMPTZ   NOT NULL DEFAULT now(),
    criado_por         UUID,
    atualizado_por     UUID,
    versao             BIGINT        NOT NULL DEFAULT 0,
    CONSTRAINT uk_plano_codigo UNIQUE (codigo),
    CONSTRAINT ck_plano_padrao_ativo CHECK (NOT padrao OR ativo)
);
CREATE UNIQUE INDEX uk_plano_um_padrao ON contratolicenca.plano (padrao) WHERE padrao;

CREATE TABLE contratolicenca.plano_empresa (
    empresa_id     UUID        PRIMARY KEY,
    plano_id       UUID        NOT NULL REFERENCES contratolicenca.plano (id),
    atribuido_em   TIMESTAMPTZ NOT NULL,
    atualizado_em  TIMESTAMPTZ NOT NULL DEFAULT now(),
    criado_por     UUID,
    atualizado_por UUID,
    versao         BIGINT      NOT NULL DEFAULT 0
);
CREATE INDEX idx_plano_empresa_plano ON contratolicenca.plano_empresa (plano_id);
SELECT public.aplicar_rls_tenant('contratolicenca.plano_empresa');
