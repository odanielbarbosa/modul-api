-- Trilha de auditoria (fase 6): uma linha por INSERT/UPDATE/DELETE de entidade auditável (captura automática no
-- shared, listener do Hibernate) ou por gravação JDBC que chama a porta TrilhaDeAuditoria — na MESMA transação da
-- mudança. Dado DA EMPRESA: empresa_id + RLS (o admin vê só a sua; o operador abre o escopo da empresa alvo).
-- Não há auditoria de leitura. Valores sensíveis já chegam omitidos/mascarados (shared.application.CamposSensiveis).
-- Exclusão da empresa apaga as linhas dela (auditoria.application.EmpresaExcluidaListener); a retenção diária do
-- operacao apaga as mais velhas que modul.auditoria.retencao-em-dias (padrão 730 dias).
CREATE SCHEMA IF NOT EXISTS auditoria;
SELECT public.conceder_ao_app('auditoria');

CREATE TABLE auditoria.registro (
    id          UUID          PRIMARY KEY,
    empresa_id  UUID          NOT NULL,
    quando      TIMESTAMPTZ   NOT NULL,
    usuario_id  UUID,                                  -- nulo = sem usuário (cadastro público, job, seed)
    operador    BOOLEAN       NOT NULL DEFAULT false,  -- quem mudou é o operador da plataforma
    modulo      VARCHAR(64)   NOT NULL,                -- schema dono da tabela (ex.: gestaofinanceira)
    entidade    VARCHAR(100)  NOT NULL,                -- tabela (ex.: lancamento)
    entidade_id VARCHAR(100)  NOT NULL,
    acao        VARCHAR(10)   NOT NULL,                -- CRIOU | ALTEROU | EXCLUIU
    alteracoes  JSONB         NOT NULL DEFAULT '{}',   -- {"campo": [antes, depois]}
    request_id  VARCHAR(64)
);
CREATE INDEX idx_registro_empresa_quando ON auditoria.registro (empresa_id, quando DESC);
CREATE INDEX idx_registro_empresa_usuario ON auditoria.registro (empresa_id, usuario_id, quando DESC);
CREATE INDEX idx_registro_empresa_entidade ON auditoria.registro (empresa_id, entidade, entidade_id);
CREATE INDEX idx_registro_quando ON auditoria.registro (quando);   -- retenção

SELECT public.aplicar_rls_tenant('auditoria.registro');
