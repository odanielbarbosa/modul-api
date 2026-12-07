-- RLS do módulo contratolicenca (docs/adr/0001-multi-tenancy.md §5.3): grants da aplicação (modul_app) no schema
-- e o filtro por tenant no banco.
SELECT public.conceder_ao_app('contratolicenca');
SELECT public.aplicar_rls_tenant('contratolicenca.contrato');
SELECT public.aplicar_rls_tenant('contratolicenca.licenca');
