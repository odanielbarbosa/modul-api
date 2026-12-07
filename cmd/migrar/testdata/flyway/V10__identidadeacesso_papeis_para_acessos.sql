-- task 15: autorização por ACESSO granular (substitui papeis). Nova coluna 'acessos' (CSV) + backfill.
ALTER TABLE identidadeacesso.usuario ADD COLUMN acessos VARCHAR(1000);

-- SUPER_ADMIN -> todos os acessos (operador da plataforma)
UPDATE identidadeacesso.usuario SET acessos =
  'EMPRESAS_VISUALIZAR,EMPRESAS_EDITAR,LICENCAS_VISUALIZAR,LICENCAS_EDITAR,USUARIOS_VISUALIZAR,USUARIOS_EDITAR,MINHA_EMPRESA_VISUALIZAR,MINHA_EMPRESA_EDITAR,GESTAO_FINANCEIRA_VISUALIZAR,GESTAO_FINANCEIRA_EDITAR'
WHERE ',' || papeis || ',' LIKE '%,SUPER_ADMIN,%';

-- ADMIN (sem super) -> gestão da própria empresa
UPDATE identidadeacesso.usuario SET acessos =
  'MINHA_EMPRESA_VISUALIZAR,MINHA_EMPRESA_EDITAR,USUARIOS_VISUALIZAR,USUARIOS_EDITAR,GESTAO_FINANCEIRA_VISUALIZAR,GESTAO_FINANCEIRA_EDITAR'
WHERE acessos IS NULL AND ',' || papeis || ',' LIKE '%,ADMIN,%';

-- USUARIO comum -> visualização
UPDATE identidadeacesso.usuario SET acessos =
  'MINHA_EMPRESA_VISUALIZAR,GESTAO_FINANCEIRA_VISUALIZAR'
WHERE acessos IS NULL;

ALTER TABLE identidadeacesso.usuario ALTER COLUMN acessos SET NOT NULL;

-- 'papeis' fica por 1 versão (rollback), mas não é mais preenchida pela app -> torna opcional.
ALTER TABLE identidadeacesso.usuario ALTER COLUMN papeis DROP NOT NULL;
