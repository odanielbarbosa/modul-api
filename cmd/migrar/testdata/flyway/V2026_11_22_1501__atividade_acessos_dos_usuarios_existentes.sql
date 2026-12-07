-- Acessos do módulo Atividade (ATIVIDADE_VISUALIZAR/_EDITAR) para os usuários que JÁ existem. Não há DDL aqui.
-- Os acessos ficam gravados no usuário (coluna CSV identidadeacesso.usuario.acessos, ver V10) quando ele é criado: o
-- operador recebe catalogo.todosOsAcessos() no setup e o admin de empresa acessosDoAdminDaEmpresa() no cadastro. Num
-- banco que já existe (produção, homologação, o banco local com o dev-seed) ninguém teria os acessos novos, e ninguém
-- concede um acesso que não tem (Chamador.exigirPodeConceder): todo mundo tomaria 403. Mesmo caso da V14.
-- Banco novo: não há usuários e nada muda; quem nasce depois já recebe pelo catálogo.
--
-- Quem recebe: o operador da plataforma (identificado por EMPRESAS_EDITAR) e o admin de empresa (USUARIOS_EDITAR),
-- os mesmos que receberiam no setup/cadastro. Licença (se o módulo for licenciável) continua à parte.
-- Idempotente por linha (guards NOT LIKE). O Flyway roda em modo plataforma (modul_migrator com app.plataforma = 'on',
-- deploy/db/00-roles.sql) e por isso enxerga os usuários de todas as empresas apesar do RLS.
-- Roda no Flyway (e no histórico) deste módulo, depois do identidadeacesso: pasta fora de MigracoesPorModulo.ORDEM roda
-- depois de todas as da lista.
UPDATE identidadeacesso.usuario
   SET acessos = acessos || ',ATIVIDADE_VISUALIZAR'
 WHERE (',' || acessos || ',' LIKE '%,EMPRESAS_EDITAR,%' OR ',' || acessos || ',' LIKE '%,USUARIOS_EDITAR,%')
   AND ',' || acessos || ',' NOT LIKE '%,ATIVIDADE_VISUALIZAR,%';

UPDATE identidadeacesso.usuario
   SET acessos = acessos || ',ATIVIDADE_EDITAR'
 WHERE (',' || acessos || ',' LIKE '%,EMPRESAS_EDITAR,%' OR ',' || acessos || ',' LIKE '%,USUARIOS_EDITAR,%')
   AND ',' || acessos || ',' NOT LIKE '%,ATIVIDADE_EDITAR,%';
