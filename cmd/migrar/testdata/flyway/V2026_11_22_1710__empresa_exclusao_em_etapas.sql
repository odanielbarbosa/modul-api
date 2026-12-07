-- Exclusão de empresa em etapas (fase 8): DELETE /empresas/{id} só marca a empresa como EXCLUINDO (o acesso já estava
-- bloqueado por ela estar INATIVA) e a tarefa da plataforma apaga os dados de cada módulo em lotes, em transações
-- curtas, e por fim o cadastro. Estas colunas guardam o progresso que o Console mostra (sem passar pela auditoria):
-- quando foi pedida, a etapa atual (a limpeza do módulo) e as linhas já apagadas. Aditiva, nulas.
ALTER TABLE empresa.empresa ADD COLUMN exclusao_solicitada_em TIMESTAMPTZ;
ALTER TABLE empresa.empresa ADD COLUMN exclusao_etapa VARCHAR(100);
ALTER TABLE empresa.empresa ADD COLUMN exclusao_linhas_apagadas BIGINT;
