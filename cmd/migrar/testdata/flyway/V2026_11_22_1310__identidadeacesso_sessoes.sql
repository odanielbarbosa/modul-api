-- Fase 6, item 4: sessão = refresh token opaco num cookie HttpOnly, rotacionado a cada POST /auth/refresh. Aqui fica
-- só o HASH (SHA-256) do token. familia = o login (todas as sessões que vieram do mesmo POST /auth/login): reuso de
-- uma sessão já usada (usada_em) revoga a família inteira. Linhas expiradas ou revogadas somem no job de retenção.
--
-- Tem empresa_id: RLS como as demais tabelas do módulo. Nula na sessão do operador da plataforma (sem empresa), que
-- por isso só aparece no modo plataforma (o refresh e o logout rodam nele: o cookie não diz a empresa). Sem FK para
-- usuario, como redefinicao_senha (a exclusão da empresa apaga as duas tabelas pelo listener).
CREATE TABLE identidadeacesso.sessao (
    id          UUID        PRIMARY KEY,
    familia     UUID        NOT NULL,
    usuario_id  UUID        NOT NULL,
    empresa_id  UUID,
    token_hash  VARCHAR(64) NOT NULL UNIQUE,
    criada_em   TIMESTAMPTZ NOT NULL,
    expira_em   TIMESTAMPTZ NOT NULL,
    usada_em    TIMESTAMPTZ,
    revogada_em TIMESTAMPTZ
);

CREATE INDEX idx_sessao_familia ON identidadeacesso.sessao (familia);
CREATE INDEX idx_sessao_usuario ON identidadeacesso.sessao (usuario_id);
CREATE INDEX idx_sessao_empresa ON identidadeacesso.sessao (empresa_id);
CREATE INDEX idx_sessao_expira_em ON identidadeacesso.sessao (expira_em);

SELECT public.conceder_ao_app('identidadeacesso');
SELECT public.aplicar_rls_tenant('identidadeacesso.sessao');
