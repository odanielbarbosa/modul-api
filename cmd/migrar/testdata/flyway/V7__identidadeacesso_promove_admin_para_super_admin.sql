-- task 12: promove os administradores existentes a SUPER_ADMIN (bootstrap do operador da plataforma).
-- No momento desta migração só existe o admin criado pelo /setup; ele passa a poder gerenciar TODAS
-- as empresas. Idempotente: só adiciona SUPER_ADMIN a quem tem ADMIN e ainda não é SUPER_ADMIN.
-- Os papéis são um CSV na coluna 'papeis' (ex.: "ADMIN,USUARIO"); o wrap com vírgulas garante match exato.
UPDATE identidadeacesso.usuario
SET papeis = papeis || ',SUPER_ADMIN'
WHERE ',' || papeis || ',' LIKE '%,ADMIN,%'
  AND ',' || papeis || ',' NOT LIKE '%,SUPER_ADMIN,%';
