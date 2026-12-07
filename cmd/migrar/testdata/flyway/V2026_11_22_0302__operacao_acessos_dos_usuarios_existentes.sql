-- Acessos do módulo Operação (OPERACAO_VISUALIZAR/_EDITAR) para o operador que JÁ existe. Não há DDL aqui.
-- Os acessos ficam gravados no usuário (coluna CSV identidadeacesso.usuario.acessos, ver V10) quando ele é criado: o
-- operador recebe catalogo.todosOsAcessos() no setup. Num banco que já existe (produção, homologação, o banco local
-- com o dev-seed) ninguém teria os acessos novos, e ninguém concede um acesso que não tem
-- (Chamador.exigirPodeConceder): nem o operador conseguiria se dar o acesso e tomaria 403. Mesmo caso da V14.
-- Banco novo: não há usuários e nada muda; o operador do setup já recebe pelo catálogo.
--
-- Quem recebe: só o operador da plataforma (identificado por EMPRESAS_EDITAR); o recurso não é do admin de empresa
-- (concedidoAoAdminDaEmpresa = false).
-- Idempotente por linha (guards NOT LIKE). O Flyway roda em modo plataforma (modul_migrator com app.plataforma = 'on',
-- deploy/db/00-roles.sql) e por isso enxerga os usuários de todas as empresas apesar do RLS.
UPDATE identidadeacesso.usuario
   SET acessos = acessos || ',OPERACAO_VISUALIZAR'
 WHERE ',' || acessos || ',' LIKE '%,EMPRESAS_EDITAR,%'
   AND ',' || acessos || ',' NOT LIKE '%,OPERACAO_VISUALIZAR,%';

UPDATE identidadeacesso.usuario
   SET acessos = acessos || ',OPERACAO_EDITAR'
 WHERE ',' || acessos || ',' LIKE '%,EMPRESAS_EDITAR,%'
   AND ',' || acessos || ',' NOT LIKE '%,OPERACAO_EDITAR,%';
