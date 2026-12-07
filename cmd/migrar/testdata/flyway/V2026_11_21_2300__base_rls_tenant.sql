-- Row Level Security por tenant (docs/adr/0001-multi-tenancy.md §5.3): o banco filtra por empresa mesmo se o
-- código esquecer. É a SEGUNDA barreira — o filtro explícito por EmpresaId nos repositórios continua.
-- Aqui ficam só as funções comuns; cada módulo liga o RLS nas próprias tabelas, na migration "<modulo>_rls":
--
--   SELECT public.conceder_ao_app('<schema>');               -- grants da aplicação (modul_app) no schema
--   SELECT public.aplicar_rls_tenant('<schema>.<tabela>');   -- uma linha por tabela com empresa_id

-- Empresa da transação atual: o TenantAwareJpaTransactionManager faz set_config('app.empresa_id', ..., true)
-- (LOCAL à transação) no início de toda transação. Sem contexto → NULL → nenhuma linha (falha fechada).
CREATE OR REPLACE FUNCTION public.empresa_atual() RETURNS uuid
    LANGUAGE sql STABLE
AS $$ SELECT NULLIF(current_setting('app.empresa_id', true), '')::uuid $$;

-- Modo plataforma (enxerga todas as empresas): só por código explícito (TenantContext.comoPlataforma), nunca a
-- partir de dado do request. O Flyway também entra nele (ALTER ROLE modul_migrator SET app.plataforma, em
-- deploy/db/00-roles.sql), para migrations de dados enxergarem todas as linhas.
CREATE OR REPLACE FUNCTION public.modo_plataforma() RETURNS boolean
    LANGUAGE sql STABLE
AS $$ SELECT coalesce(current_setting('app.plataforma', true), '') = 'on' $$;

-- Liga o RLS numa tabela com tenant: ENABLE + FORCE (vale até para o dono) e as duas policies, que se somam (OR):
--   isolamento_tenant    a linha é da empresa da transação (leitura e escrita);
--   operador_plataforma  a transação está em modo plataforma.
-- Idempotente. Na tabela da própria empresa a coluna do tenant é o id: aplicar_rls_tenant('empresa.empresa', 'id').
CREATE OR REPLACE FUNCTION public.aplicar_rls_tenant(tabela regclass, coluna text DEFAULT 'empresa_id')
    RETURNS void
    LANGUAGE plpgsql
AS $$
BEGIN
    EXECUTE format('ALTER TABLE %s ENABLE ROW LEVEL SECURITY', tabela);
    EXECUTE format('ALTER TABLE %s FORCE ROW LEVEL SECURITY', tabela);
    EXECUTE format('DROP POLICY IF EXISTS isolamento_tenant ON %s', tabela);
    EXECUTE format('CREATE POLICY isolamento_tenant ON %s USING (%I = public.empresa_atual())'
        ' WITH CHECK (%I = public.empresa_atual())', tabela, coluna, coluna);
    EXECUTE format('DROP POLICY IF EXISTS operador_plataforma ON %s', tabela);
    EXECUTE format('CREATE POLICY operador_plataforma ON %s USING (public.modo_plataforma())'
        ' WITH CHECK (public.modo_plataforma())', tabela);
END
$$;

-- Grants da aplicação num schema: USAGE, DML nas tabelas existentes e, por ALTER DEFAULT PRIVILEGES, nas que o
-- dono (modul_owner) criar depois. A migration que cria o schema de um módulo chama esta função.
-- Banco sem as roles (deploy antigo, antes de rodar deploy/db/00-roles.sql): só avisa — o
-- deploy/db/01-transferir-dono.sql chama de novo para cada schema depois de criar as roles.
CREATE OR REPLACE FUNCTION public.conceder_ao_app(esquema text) RETURNS void
    LANGUAGE plpgsql
AS $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'modul_app')
            OR NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'modul_owner') THEN
        RAISE NOTICE 'roles modul_app/modul_owner não existem: grants do schema % pulados (deploy/db/README.md)', esquema;
        RETURN;
    END IF;
    EXECUTE format('GRANT USAGE ON SCHEMA %I TO modul_app', esquema);
    EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO modul_app', esquema);
    EXECUTE format('GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA %I TO modul_app', esquema);
    EXECUTE format('ALTER DEFAULT PRIVILEGES FOR ROLE modul_owner IN SCHEMA %I'
        ' GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO modul_app', esquema);
    EXECUTE format('ALTER DEFAULT PRIVILEGES FOR ROLE modul_owner IN SCHEMA %I'
        ' GRANT USAGE, SELECT ON SEQUENCES TO modul_app', esquema);
END
$$;
