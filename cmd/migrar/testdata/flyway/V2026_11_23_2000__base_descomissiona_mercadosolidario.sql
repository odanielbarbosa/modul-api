-- Remoção do Mercado Solidário (decisão do dono, 2026-11-23; ninguém usava): o app saiu do código e os dados dele
-- saem do banco (roteiro "Desligar e remover um módulo", docs/COMO-CRIAR-UM-MODULO.md §13). Irreversível: o que
-- existia fica só nos backups anteriores a este deploy. Não há licença nem acesso a limpar (o app não era do
-- catálogo; a V15 dele já tirou os acessos dos usuários do Modul). Banco novo nunca teve o schema: IF EXISTS.
-- O histórico public.flyway_historico_mercadosolidario fica como legado (nada o lê).
-- contract: Mercado Solidário removido do código nesta mesma versão, sem usuários
DROP SCHEMA IF EXISTS mercadosolidario CASCADE;
