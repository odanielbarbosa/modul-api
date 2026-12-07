-- Visão por empresa para os admins (módulo atividade, fase 6): dois agregados novos do Console, gravados em lote pelas
-- mesmas tarefas que já gravam os eventos de segurança e os erros (nada por request no banco).
--
-- Mesma exceção ao RLS da operacao.erro_empresa (CONTEXT §7.5, RlsCoberturaTest.EXCECOES): TÊM empresa_id, mas são
-- gravadas em lote fora de request (sem tenant) e lidas só pela OperacaoApi, que filtra pela empresa de quem chama.
-- A exclusão da empresa apaga as linhas dela (operacao.application.EmpresaExcluidaListener) e a retenção diária apaga
-- as antigas (as mesmas dos eventos de segurança e dos erros).

-- Logins falhos nas contas de uma empresa (e-mail que existe e é de um membro dela), por hora + IP + e-mail mascarado.
-- Tabela à parte em vez de coluna na evento_seguranca: a chave daquela não muda (a imagem anterior segue gravando).
CREATE TABLE operacao.login_falho_empresa (
    hora       TIMESTAMPTZ  NOT NULL,
    empresa_id UUID         NOT NULL,
    ip         VARCHAR(64)  NOT NULL DEFAULT '',
    email      VARCHAR(200) NOT NULL DEFAULT '',   -- já mascarado (d***@acme.com)
    quantidade BIGINT       NOT NULL,
    PRIMARY KEY (empresa_id, hora, ip, email)
);
CREATE INDEX idx_login_falho_empresa_hora ON operacao.login_falho_empresa (hora);   -- retenção

-- Erros (500 do backend e erros do navegador) que afetaram a empresa, por dia (America/Sao_Paulo) e módulo. Só a
-- contagem: o admin vê "instabilidade em <módulo>", nunca mensagem ou stack. Módulo '' = fora de um módulo.
CREATE TABLE operacao.erro_empresa_dia (
    empresa_id UUID        NOT NULL,
    dia        DATE        NOT NULL,
    modulo     VARCHAR(64) NOT NULL DEFAULT '',
    quantidade BIGINT      NOT NULL,
    PRIMARY KEY (empresa_id, dia, modulo)
);
CREATE INDEX idx_erro_empresa_dia_dia ON operacao.erro_empresa_dia (dia);   -- retenção
