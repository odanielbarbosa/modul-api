-- Fase 6, item 3: o operador da plataforma passa a ser um usuário SEM empresa (tipo OPERADOR, empresa_id nulo); os
-- usuários das empresas são MEMBRO. Runbook (o que muda em produção, conferência e rollback): deploy/db/README.md,
-- seção "Operador da plataforma sem empresa".
--
-- RLS: as policies de identidadeacesso.usuario continuam as mesmas. Uma linha com empresa_id nulo nunca passa no
-- isolamento_tenant (NULL = empresa_atual() não é verdadeiro), então a linha do operador só aparece no modo
-- plataforma (login, setup, rotas do operador que abrem esse modo) — e ninguém grava operador de dentro de um tenant.

ALTER TABLE identidadeacesso.usuario ADD COLUMN tipo VARCHAR(20) NOT NULL DEFAULT 'MEMBRO';
ALTER TABLE identidadeacesso.usuario ALTER COLUMN empresa_id DROP NOT NULL;
-- Pedido de "esqueci a senha" do operador também não tem empresa.
ALTER TABLE identidadeacesso.redefinicao_senha ALTER COLUMN empresa_id DROP NOT NULL;

-- Migração de dados: quem tem acesso de operador (EMPRESAS_VISUALIZAR; EMPRESAS_EDITAR sempre vem com ele, ver V10)
-- vira operador sem empresa, com o MESMO e-mail, senha e acessos. A empresa onde ele estava continua; se ficar sem
-- administrador ativo, aparece como "sem administrador" para o operador (que cria um: POST
-- /empresas/{id}/administrador). O Flyway roda em modo plataforma (modul_migrator com app.plataforma = 'on') e
-- enxerga todas as empresas. Idempotente (só toca quem ainda é MEMBRO).
UPDATE identidadeacesso.redefinicao_senha
   SET empresa_id = NULL
 WHERE usuario_id IN (SELECT id FROM identidadeacesso.usuario
                       WHERE tipo = 'MEMBRO' AND ',' || acessos || ',' LIKE '%,EMPRESAS_VISUALIZAR,%');

UPDATE identidadeacesso.usuario
   SET tipo = 'OPERADOR', empresa_id = NULL
 WHERE tipo = 'MEMBRO'
   AND ',' || acessos || ',' LIKE '%,EMPRESAS_VISUALIZAR,%';

-- Operador sem empresa; membro com exatamente uma. O DEFAULT 'MEMBRO' mantém compatível a imagem anterior (rollback),
-- que grava usuários sem informar o tipo.
ALTER TABLE identidadeacesso.usuario ADD CONSTRAINT ck_usuario_tipo
    CHECK ((tipo = 'OPERADOR' AND empresa_id IS NULL) OR (tipo = 'MEMBRO' AND empresa_id IS NOT NULL));
