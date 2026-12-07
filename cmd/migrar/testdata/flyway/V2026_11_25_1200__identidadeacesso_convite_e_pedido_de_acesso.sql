-- Entrar numa empresa que já existe só pelo LINK DE CONVITE do gestor (sem busca pública de empresas: protege a lista
-- de clientes). Quem abre o link se identifica (Google ou nome + e-mail) e vira um PEDIDO DE ACESSO pendente, que os
-- gestores da empresa (USUARIOS_EDITAR) aprovam (o usuário é criado) ou recusam.
--
-- convite: no máximo UM ativo por empresa (gerar outro desativa o anterior). Como na redefinicao_senha e na sessao,
-- só o HASH (SHA-256) do token opaco fica aqui: um vazamento do banco não entrega links válidos, e o gestor gera um
-- link novo para copiar de novo.
SELECT public.conceder_ao_app('identidadeacesso');

CREATE TABLE identidadeacesso.convite (
    id          UUID        PRIMARY KEY,
    empresa_id  UUID        NOT NULL,
    token_hash  VARCHAR(64) NOT NULL UNIQUE,
    criado_por  UUID        NOT NULL,
    criado_em   TIMESTAMPTZ NOT NULL,
    ativo       BOOLEAN     NOT NULL
);

-- Um link ativo por empresa (segura dois "gerar" ao mesmo tempo); começa por empresa_id (IndicesTest).
CREATE UNIQUE INDEX uq_convite_empresa_ativo ON identidadeacesso.convite (empresa_id) WHERE ativo;
CREATE INDEX idx_convite_empresa ON identidadeacesso.convite (empresa_id, criado_em);

SELECT public.aplicar_rls_tenant('identidadeacesso.convite');

-- pedido_de_acesso: quem pediu (nome e e-mail informados ou verificados pelo Google), a situação e quem decidiu. Sem FK
-- para usuario, como as outras tabelas do módulo (restore por tabela; a exclusão da empresa apaga em etapas).
CREATE TABLE identidadeacesso.pedido_de_acesso (
    id           UUID         PRIMARY KEY,
    empresa_id   UUID         NOT NULL,
    nome         VARCHAR(150) NOT NULL,
    email        VARCHAR(255) NOT NULL,
    via_google   BOOLEAN      NOT NULL,
    situacao     VARCHAR(20)  NOT NULL,
    criado_em    TIMESTAMPTZ  NOT NULL,
    decidido_por UUID,
    decidido_em  TIMESTAMPTZ,
    versao       BIGINT       NOT NULL DEFAULT 0,
    CONSTRAINT ck_pedido_de_acesso_situacao CHECK (situacao IN ('PENDENTE', 'APROVADO', 'RECUSADO'))
);

-- Um pedido pendente por pessoa em cada empresa (pedir de novo é idempotente; a corrida de dois cliques para aqui).
CREATE UNIQUE INDEX uq_pedido_de_acesso_pendente ON identidadeacesso.pedido_de_acesso (empresa_id, lower(email))
    WHERE situacao = 'PENDENTE';
-- Lista dos pendentes da empresa, os mais novos primeiro.
CREATE INDEX idx_pedido_de_acesso_empresa_situacao ON identidadeacesso.pedido_de_acesso (empresa_id, situacao, criado_em);
-- Login com Google de quem ainda não tem usuário: "seu pedido aguarda o gestor" (busca global, modo plataforma).
CREATE INDEX idx_pedido_de_acesso_email_pendente ON identidadeacesso.pedido_de_acesso (lower(email))
    WHERE situacao = 'PENDENTE';

SELECT public.aplicar_rls_tenant('identidadeacesso.pedido_de_acesso');
