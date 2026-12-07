-- Console de Operação: alertas por e-mail. Regras FIXAS (ERRO_NOVO, TAXA_DE_ERRO, BACKUP_ATRASADO, DISCO, SAUDE_DOWN):
-- o operador liga/desliga e ajusta limite e intervalo anti-spam; regra sem linha aqui vale o padrão do código
-- (operacao.domain.RegraDeAlerta). Dado de plataforma: sem RLS.

-- Configuração geral, linha única (id = 1). "versao" é o lock otimista da edição (PUT /operacao/alertas); o estado
-- do avaliador (ultimo_resumo_em, ultimo_disparo_em das regras) é gravado sem mexer nela.
CREATE TABLE operacao.alerta_configuracao (
    id                   SMALLINT    PRIMARY KEY CHECK (id = 1),
    resumo_diario_ligado BOOLEAN     NOT NULL,
    resumo_diario_hora   SMALLINT    NOT NULL CHECK (resumo_diario_hora BETWEEN 0 AND 23),
    destinatarios        TEXT[]      NOT NULL DEFAULT '{}',  -- vazio = usuários ativos com OPERACAO_EDITAR
    ultimo_resumo_em     DATE,                               -- dia (fuso do sistema) do último resumo diário enviado
    versao               BIGINT      NOT NULL
);
INSERT INTO operacao.alerta_configuracao (id, resumo_diario_ligado, resumo_diario_hora, versao) VALUES (1, false, 8, 0);

CREATE TABLE operacao.alerta_regra (
    regra                 VARCHAR(30) PRIMARY KEY,
    ligada                BOOLEAN     NOT NULL,
    limite                INTEGER,                           -- %, horas ou minutos, conforme a regra (ERRO_NOVO: nulo)
    minimo_de_requisicoes INTEGER,                           -- só TAXA_DE_ERRO
    intervalo_minutos     INTEGER     NOT NULL,              -- anti-spam: no máximo um e-mail por regra neste intervalo
    ultimo_disparo_em     TIMESTAMPTZ
);

-- Histórico dos e-mails de alerta (uma linha por e-mail disparado, não por avaliação).
CREATE TABLE operacao.alerta_disparo (
    id            UUID          PRIMARY KEY,
    tipo          VARCHAR(30)   NOT NULL,                    -- a regra, RESUMO_DIARIO ou TESTE
    disparado_em  TIMESTAMPTZ   NOT NULL,
    assunto       VARCHAR(200)  NOT NULL,
    detalhe       VARCHAR(2000),
    destinatarios INTEGER       NOT NULL                     -- quantos (os endereços não ficam guardados)
);
CREATE INDEX idx_alerta_disparo_disparado_em ON operacao.alerta_disparo (disparado_em DESC);

-- Erro novo é alertado uma vez: alertado_em < novo_desde (ou nulo) = ainda não alertado; reabrir muda o novo_desde e
-- o grupo volta a ser alertável.
ALTER TABLE operacao.erro ADD COLUMN alertado_em TIMESTAMPTZ;
CREATE INDEX idx_erro_aberto_novo_desde ON operacao.erro (novo_desde) WHERE status = 'ABERTO';
