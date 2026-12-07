-- "Esqueci a senha" por link: cada pedido gera um token aleatório que vai só no e-mail; aqui fica o HASH (SHA-256),
-- com validade de 30 min e uso único (a linha é apagada quando a senha é redefinida ou quando um pedido novo chega).
-- A senha atual NÃO muda no pedido. Tem empresa_id: RLS como as demais tabelas do módulo (CONTEXT §15.11).
-- Sem FK para usuario de propósito: usuário não é apagado sozinho (só inativado, e o token de inativo é recusado) e a
-- exclusão da empresa apaga as duas tabelas pelo listener; uma FK com cascata atrapalharia o restore de uma empresa
-- (deploy/backup/restore-tenant.sh recarrega tabela por tabela).
CREATE TABLE identidadeacesso.redefinicao_senha (
    id          UUID        PRIMARY KEY,
    empresa_id  UUID        NOT NULL,
    usuario_id  UUID        NOT NULL,
    token_hash  VARCHAR(64) NOT NULL UNIQUE,
    expira_em   TIMESTAMPTZ NOT NULL,
    criado_em   TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_redefinicao_senha_empresa_usuario ON identidadeacesso.redefinicao_senha (empresa_id, usuario_id);

SELECT public.conceder_ao_app('identidadeacesso');
SELECT public.aplicar_rls_tenant('identidadeacesso.redefinicao_senha');
