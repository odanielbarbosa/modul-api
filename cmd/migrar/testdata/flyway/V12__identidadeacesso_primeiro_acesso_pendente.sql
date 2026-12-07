-- Distingue o ONBOARDING (primeiro acesso do admin: troca senha + escolhe domínio) do simples
-- reset de senha (só troca a senha). O flag nasce true para usuários criados com senha provisória
-- (adm padrão do cadastro/provisionamento) e é concluído no primeiro acesso.
ALTER TABLE identidadeacesso.usuario ADD COLUMN primeiro_acesso_pendente BOOLEAN NOT NULL DEFAULT FALSE;

-- Backfill: quem está com senha provisória hoje são os adm recém-criados que ainda não fizeram
-- o primeiro acesso (melhor aproximação para a base atual).
UPDATE identidadeacesso.usuario SET primeiro_acesso_pendente = senha_provisoria;
