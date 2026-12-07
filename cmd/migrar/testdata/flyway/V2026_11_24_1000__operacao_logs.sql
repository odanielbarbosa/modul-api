-- Logs da aplicação no Console de Operação (aba Logs e busca por trace ID = X-Request-Id). Exceção à regra do
-- V..._0310 ("o banco não vira depósito de log"): aqui vai o log BRUTO, uma linha por linha de log INFO ou acima, mas
-- com prazo curto (modul.operacao.logs.retencao-em-dias, 7 d, política operacao.logs), fila limitada em memória e
-- gravação em lote fora do request. O stdout continua com tudo. Dado de PLATAFORMA (só o operador lê): sem RLS,
-- exceção registrada no RlsCoberturaTest; a exclusão de empresa apaga as linhas dela (LimpezaDeEmpresa do módulo).
CREATE TABLE operacao.log (
    id         BIGINT        GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    instante   TIMESTAMPTZ   NOT NULL,
    nivel      VARCHAR(5)    NOT NULL,                -- INFO | WARN | ERROR
    logger     VARCHAR(200)  NOT NULL,
    mensagem   VARCHAR(2100) NOT NULL,                -- já mascarada (Mascara.texto)
    stack      VARCHAR(4200),                         -- idem, só com exceção
    request_id VARCHAR(64),                           -- trace ID: X-Request-Id do request, e-mail ou evento
    modulo     VARCHAR(64),
    empresa_id UUID,
    usuario_id UUID,
    thread     VARCHAR(100)
);
CREATE INDEX idx_log_instante ON operacao.log (instante DESC, id DESC);
-- text_pattern_ops: a busca pelo "Código" do toast (8 primeiros caracteres) é por prefixo (LIKE 'abc%').
CREATE INDEX idx_log_request_id ON operacao.log (request_id text_pattern_ops) WHERE request_id IS NOT NULL;
CREATE INDEX idx_log_empresa ON operacao.log (empresa_id) WHERE empresa_id IS NOT NULL;
