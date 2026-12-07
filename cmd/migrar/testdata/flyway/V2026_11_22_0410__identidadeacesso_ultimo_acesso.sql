-- Último acesso do usuário (login com sucesso), para o Console de Operação ("empresas e uso"). Gravado no máximo uma
-- vez por hora por usuário (UPDATE condicional no login, sem tocar a versão nem a auditoria da linha): o banco não
-- vira depósito de log. Nulo = nunca entrou depois desta migration.
ALTER TABLE identidadeacesso.usuario ADD COLUMN ultimo_acesso_em TIMESTAMPTZ;
