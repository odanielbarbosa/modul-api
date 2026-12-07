-- Console de Operação: métricas de requisição agregadas em memória e gravadas em lote (nunca uma linha por request).
-- Histograma de baldes FIXOS (ms) para o p95 aproximado: ate_25ms ... ate_5000ms e acima_5000ms (soma entre linhas).
-- requisicao_minuto: por minuto e módulo (retenção curta); requisicao_hora: o rollup por hora e módulo;
-- endpoint_hora: por hora e endpoint (método + PADRÃO da rota, nunca o caminho com valores). Dado de plataforma.
CREATE TABLE operacao.requisicao_minuto (
    minuto       TIMESTAMPTZ NOT NULL,
    modulo       VARCHAR(64) NOT NULL,             -- código do módulo da rota, PLATAFORMA sem módulo
    total        BIGINT      NOT NULL,
    erros_4xx    BIGINT      NOT NULL,
    erros_5xx    BIGINT      NOT NULL,
    soma_ms      BIGINT      NOT NULL,
    maximo_ms    BIGINT      NOT NULL,
    ate_25ms     BIGINT      NOT NULL,
    ate_50ms     BIGINT      NOT NULL,
    ate_100ms    BIGINT      NOT NULL,
    ate_250ms    BIGINT      NOT NULL,
    ate_500ms    BIGINT      NOT NULL,
    ate_1000ms   BIGINT      NOT NULL,
    ate_2500ms   BIGINT      NOT NULL,
    ate_5000ms   BIGINT      NOT NULL,
    acima_5000ms BIGINT      NOT NULL,
    PRIMARY KEY (minuto, modulo)
);

CREATE TABLE operacao.requisicao_hora (
    hora         TIMESTAMPTZ NOT NULL,
    modulo       VARCHAR(64) NOT NULL,
    total        BIGINT      NOT NULL,
    erros_4xx    BIGINT      NOT NULL,
    erros_5xx    BIGINT      NOT NULL,
    soma_ms      BIGINT      NOT NULL,
    maximo_ms    BIGINT      NOT NULL,
    ate_25ms     BIGINT      NOT NULL,
    ate_50ms     BIGINT      NOT NULL,
    ate_100ms    BIGINT      NOT NULL,
    ate_250ms    BIGINT      NOT NULL,
    ate_500ms    BIGINT      NOT NULL,
    ate_1000ms   BIGINT      NOT NULL,
    ate_2500ms   BIGINT      NOT NULL,
    ate_5000ms   BIGINT      NOT NULL,
    acima_5000ms BIGINT      NOT NULL,
    PRIMARY KEY (hora, modulo)
);

CREATE TABLE operacao.endpoint_hora (
    hora         TIMESTAMPTZ  NOT NULL,
    metodo       VARCHAR(10)  NOT NULL,            -- GET, POST... (OUTRO para método fora do padrão)
    rota         VARCHAR(300) NOT NULL,            -- padrão da rota: /usuarios/{id}; "(sem rota)" sem handler
    modulo       VARCHAR(64)  NOT NULL,
    total        BIGINT       NOT NULL,
    erros_4xx    BIGINT       NOT NULL,
    erros_5xx    BIGINT       NOT NULL,
    soma_ms      BIGINT       NOT NULL,
    maximo_ms    BIGINT       NOT NULL,
    ate_25ms     BIGINT       NOT NULL,
    ate_50ms     BIGINT       NOT NULL,
    ate_100ms    BIGINT       NOT NULL,
    ate_250ms    BIGINT       NOT NULL,
    ate_500ms    BIGINT       NOT NULL,
    ate_1000ms   BIGINT       NOT NULL,
    ate_2500ms   BIGINT       NOT NULL,
    ate_5000ms   BIGINT       NOT NULL,
    acima_5000ms BIGINT       NOT NULL,
    PRIMARY KEY (hora, metodo, rota)
);
