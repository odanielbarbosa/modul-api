-- Índices de tabela com tenant começam por empresa_id (docs/adr/0001-multi-tenancy.md §5.5).
-- Listagem de usuários da empresa ordenada por nome (padrão da tela).
CREATE INDEX idx_usuario_empresa_nome ON identidadeacesso.usuario (empresa_id, nome);
-- Coberto pelo composto acima.
DROP INDEX identidadeacesso.idx_usuario_empresa;
