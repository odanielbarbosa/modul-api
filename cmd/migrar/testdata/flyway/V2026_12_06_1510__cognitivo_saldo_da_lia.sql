-- Saldo da Lia: em vez de cota por dia, cada empresa tem um saldo de pedidos por mês (o do plano, renova todo dia 1º e
-- não acumula) e pacotes extras comprados (somam no saldo e valem até a data deles). Gasta primeiro o saldo do mês,
-- depois o pacote que vence antes. As duas tabelas têm empresa_id e RLS (RlsCoberturaTest confere).

-- Quanto da franquia do mês a empresa já gastou. A franquia em si vem do plano (contratolicenca) na hora de gastar.
CREATE TABLE cognitivo.franquia_mes (
    empresa_id  UUID     NOT NULL,
    mes         DATE     NOT NULL,
    usados      INTEGER  NOT NULL DEFAULT 0,
    CONSTRAINT pk_franquia_mes PRIMARY KEY (empresa_id, mes),
    CONSTRAINT ck_franquia_mes_usados CHECK (usados >= 0)
);

SELECT public.aplicar_rls_tenant('cognitivo.franquia_mes');

-- Pacote extra de pedidos lançado pelo operador (venda ou cortesia).
CREATE TABLE cognitivo.pacote (
    id           UUID          NOT NULL,
    empresa_id   UUID          NOT NULL,
    quantidade   INTEGER       NOT NULL,
    restante     INTEGER       NOT NULL,
    valido_ate   DATE          NOT NULL,
    valor        NUMERIC(15,2),
    cortesia     BOOLEAN       NOT NULL DEFAULT FALSE,
    observacao   VARCHAR(300),
    lancado_por  VARCHAR(200),
    criado_em    TIMESTAMPTZ   NOT NULL,
    CONSTRAINT pk_pacote PRIMARY KEY (id),
    CONSTRAINT ck_pacote_quantidade CHECK (quantidade > 0),
    CONSTRAINT ck_pacote_restante CHECK (restante >= 0 AND restante <= quantidade)
);

CREATE INDEX idx_pacote_empresa_validade ON cognitivo.pacote (empresa_id, valido_ate, criado_em);

SELECT public.aplicar_rls_tenant('cognitivo.pacote');
