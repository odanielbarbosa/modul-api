-- RLS do módulo identidadeacesso (docs/adr/0001-multi-tenancy.md §5.3): grants da aplicação (modul_app) no schema
-- e o filtro por tenant no banco. O login por e-mail (antes de saber o tenant) roda em modo plataforma explícito.
SELECT public.conceder_ao_app('identidadeacesso');
SELECT public.aplicar_rls_tenant('identidadeacesso.usuario');

-- E-mail de login é único entre TODAS as empresas, mas o RLS esconde as outras: a checagem olha todas
-- (app.plataforma = 'on' só durante a chamada) e devolve só sim/não, o que o próprio UNIQUE já revelaria.
CREATE OR REPLACE FUNCTION identidadeacesso.email_em_uso(email_procurado text) RETURNS boolean
    LANGUAGE sql STABLE
    SET app.plataforma = 'on'
AS $$ SELECT EXISTS (SELECT 1 FROM identidadeacesso.usuario WHERE email = email_procurado) $$;
