-- Custo do assistente no Console: o provedor cobra os tokens de ENTRADA (instruções + pedido) e de SAÍDA (resposta)
-- com preços diferentes. A coluna tokens (total) continua sendo gravada; as linhas antigas, sem a separação, contam o
-- total como entrada na leitura. Aditiva: colunas novas com padrão.
ALTER TABLE cognitivo.uso ADD COLUMN tokens_entrada BIGINT NOT NULL DEFAULT 0;
ALTER TABLE cognitivo.uso ADD COLUMN tokens_saida BIGINT NOT NULL DEFAULT 0;
