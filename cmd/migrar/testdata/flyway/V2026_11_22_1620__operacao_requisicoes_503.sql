-- Fase 7 (resiliência): os 503 de falha temporária (banco fora, pool esgotado, timeout, lock) contados à parte nas
-- métricas de requisição — também continuam em erros_5xx. O Console mostra a taxa de 503 (instabilidade, não bug).
ALTER TABLE operacao.requisicao_minuto ADD COLUMN erros_503 BIGINT NOT NULL DEFAULT 0;
ALTER TABLE operacao.requisicao_hora ADD COLUMN erros_503 BIGINT NOT NULL DEFAULT 0;
ALTER TABLE operacao.endpoint_hora ADD COLUMN erros_503 BIGINT NOT NULL DEFAULT 0;
