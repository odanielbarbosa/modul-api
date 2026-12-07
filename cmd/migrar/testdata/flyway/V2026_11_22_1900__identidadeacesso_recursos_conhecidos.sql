-- Fase 9, item 12: acessos de recurso novo por RECONCILIAÇÃO na subida (ReconciliarAcessosUseCase), no lugar da
-- migration "<modulo>_acessos_dos_usuarios_existentes" que cada módulo escrevia em identidadeacesso.usuario.
-- Cada recurso do catálogo (Recurso de um ModuloDefinicao) que ainda não está aqui é "novo": na subida, o
-- identidadeacesso dá <CODIGO>_VISUALIZAR/_EDITAR a quem tem EMPRESAS_EDITAR (operador) e, se o recurso é do admin
-- da empresa, a quem tem USUARIOS_EDITAR, e registra o recurso aqui (uma vez só).
--
-- Semente: os recursos que já existem hoje. Os acessos deles já estão nos usuários (pela criação ou pelas migrations
-- de acessos antigas), e um admin pode ter tirado algum de propósito: reconciliar de novo os devolveria. Banco novo
-- (sem usuários) não perde nada: quem nasce depois recebe pelo catálogo.
-- Tabela da plataforma: sem empresa_id, sem RLS (grant pelo conceder_ao_app do schema).
CREATE TABLE identidadeacesso.recurso_conhecido (
    codigo       VARCHAR(80) PRIMARY KEY,
    conhecido_em TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO identidadeacesso.recurso_conhecido (codigo)
VALUES ('EMPRESAS'), ('MINHA_EMPRESA'), ('USUARIOS'), ('LICENCAS'), ('OPERACAO'), ('GESTAO_FINANCEIRA'),
       ('ATIVIDADE')
ON CONFLICT (codigo) DO NOTHING;

SELECT public.conceder_ao_app('identidadeacesso');
