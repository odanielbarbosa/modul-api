-- Confirmação do e-mail (achado de segurança: pré-sequestro de conta). Quem se cadastra com senha pode digitar o
-- e-mail de outra pessoa; se o "Entrar com o Google" aceitasse esse usuário, a dona do e-mail cairia na empresa de
-- quem o cadastrou. Agora o Google só entra quem tem o e-mail CONFIRMADO (Google verificado, link de confirmação ou de
-- redefinição de senha usado).
--
-- email_confirmado_em: nulo = não confirmado. DEFAULT now() faz duas coisas sem reescrever a tabela (o valor padrão de
-- uma função estável fica guardado no catálogo): TODO usuário que já existe passa a confirmado (ninguém em produção é
-- afetado) e a imagem anterior (rollback), que não conhece a coluna, continua criando usuários que entram com o
-- Google, como hoje. A aplicação nova sempre grava o valor (nulo ou a hora), então o padrão não vale para ela; ele
-- pode sair numa release seguinte.
ALTER TABLE identidadeacesso.usuario ADD COLUMN email_confirmado_em TIMESTAMPTZ DEFAULT now();

-- Links "confirme o seu e-mail": como a redefinicao_senha, só o HASH (SHA-256) do token, validade (7 dias) e uso único
-- (as linhas do usuário somem ao confirmar ou num reenvio). empresa_id nulo no operador da plataforma (a linha só
-- aparece no modo plataforma: RLS). Sem FK para usuario, como as outras tabelas do módulo (restore por tabela; a
-- exclusão da empresa apaga em etapas).
CREATE TABLE identidadeacesso.confirmacao_email (
    id          UUID        PRIMARY KEY,
    empresa_id  UUID,
    usuario_id  UUID        NOT NULL,
    token_hash  VARCHAR(64) NOT NULL UNIQUE,
    expira_em   TIMESTAMPTZ NOT NULL,
    criado_em   TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_confirmacao_email_empresa_usuario ON identidadeacesso.confirmacao_email (empresa_id, usuario_id);

SELECT public.conceder_ao_app('identidadeacesso');
SELECT public.aplicar_rls_tenant('identidadeacesso.confirmacao_email');
