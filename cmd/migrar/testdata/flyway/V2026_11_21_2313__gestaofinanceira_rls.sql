-- RLS do módulo gestaofinanceira (docs/adr/0001-multi-tenancy.md §5.3): grants da aplicação (modul_app) no schema
-- e o filtro por tenant no banco.
SELECT public.conceder_ao_app('gestaofinanceira');
SELECT public.aplicar_rls_tenant('gestaofinanceira.lancamento');
SELECT public.aplicar_rls_tenant('gestaofinanceira.lancamento_recorrente');
