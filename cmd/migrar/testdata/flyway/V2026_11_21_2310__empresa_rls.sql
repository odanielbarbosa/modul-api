-- RLS do módulo empresa (docs/adr/0001-multi-tenancy.md §5.3): grants da aplicação (modul_app) no schema e o
-- filtro por tenant no banco. Aqui o tenant é a própria linha: a empresa só enxerga a si mesma (coluna id).
SELECT public.conceder_ao_app('empresa');
SELECT public.aplicar_rls_tenant('empresa.empresa', 'id');

-- Unicidade GLOBAL de CNPJ e domínio: o UNIQUE vale entre empresas, mas o RLS esconde as outras. Estas funções
-- olham todas as empresas (app.plataforma = 'on' só durante a chamada) e devolvem só sim/não, o que o próprio
-- UNIQUE já revelaria (ADR 0001 §5.3). Assim a checagem de "já existe" funciona dentro do tenant.
CREATE OR REPLACE FUNCTION empresa.cnpj_em_uso(cnpj_procurado text) RETURNS boolean
    LANGUAGE sql STABLE
    SET app.plataforma = 'on'
AS $$ SELECT EXISTS (SELECT 1 FROM empresa.empresa WHERE cnpj = cnpj_procurado) $$;

CREATE OR REPLACE FUNCTION empresa.dominio_em_uso(dominio_procurado text) RETURNS boolean
    LANGUAGE sql STABLE
    SET app.plataforma = 'on'
AS $$ SELECT EXISTS (SELECT 1 FROM empresa.empresa WHERE dominio = dominio_procurado) $$;
