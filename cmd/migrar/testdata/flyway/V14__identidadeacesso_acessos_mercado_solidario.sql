-- MERCADO_SOLIDARIO é módulo PADRÃO (licenciavel=false): não emite licença, então o acesso é
-- controlado só pelos ACESSOS granulares (coluna CSV 'acessos', ver V10). Não há DDL aqui — só o
-- backfill de quem já existe. Sem isto, os usuários atuais (inclusive o operador de plataforma)
-- tomariam 403 no módulo novo, porque 'acessos' foi gravado antes de o módulo existir.
--
-- Cabe no VARCHAR(1000): pior caso hoje ~209 chars + 55 dos dois novos.
-- Os guards NOT LIKE tornam a migration idempotente por linha.

-- Operador de plataforma (identificado por EMPRESAS_EDITAR).
UPDATE identidadeacesso.usuario
   SET acessos = acessos || ',MERCADO_SOLIDARIO_VISUALIZAR,MERCADO_SOLIDARIO_EDITAR'
 WHERE ',' || acessos || ',' LIKE '%,EMPRESAS_EDITAR,%'
   AND ',' || acessos || ',' NOT LIKE '%,MERCADO_SOLIDARIO_VISUALIZAR,%';

-- Admin de empresa (identificado por USUARIOS_EDITAR).
UPDATE identidadeacesso.usuario
   SET acessos = acessos || ',MERCADO_SOLIDARIO_VISUALIZAR,MERCADO_SOLIDARIO_EDITAR'
 WHERE ',' || acessos || ',' LIKE '%,USUARIOS_EDITAR,%'
   AND ',' || acessos || ',' NOT LIKE '%,MERCADO_SOLIDARIO_VISUALIZAR,%';
