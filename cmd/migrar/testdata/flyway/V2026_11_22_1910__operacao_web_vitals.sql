-- Fase 9, item 17: Web Vitals do front agregados por hora (POST /operacao/web-vitals, público e amostrado). Uma linha
-- por hora + rota + versão + métrica com os baldes FIXOS de MetricaWebVital (soma balde a balde no upsert), nunca uma
-- linha por amostra. Dado de plataforma: sem empresa_id, sem RLS. Retenção: política operacao.web-vitals (90 d).
CREATE TABLE operacao.web_vital_hora (
    hora    TIMESTAMPTZ  NOT NULL,
    rota    VARCHAR(120) NOT NULL,
    versao  VARCHAR(40)  NOT NULL,
    metrica VARCHAR(10)  NOT NULL,
    baldes  BIGINT[]     NOT NULL,
    PRIMARY KEY (hora, rota, versao, metrica)
);
