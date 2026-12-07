-- Eventos duráveis entre módulos (shared.eventos, CONTEXT §6): o EventoDuravel publicado num caso de uso vira uma linha
-- em evento_pendente na MESMA transação (rollback = nenhum evento), com uma linha em evento_entrega por ouvinte
-- (@OuvinteDuravel). Depois do commit cada entrega é processada na sua transação, que grava o efeito do ouvinte e a
-- marca PROCESSADO juntos (deduplicação por evento e ouvinte); falha = nova tentativa com espera crescente
-- (modul.eventos.esperas) até FALHOU, que o Console mostra e o operador reprocessa.
-- O evento é da empresa (empresa_id, RLS; nulo = evento de plataforma); a entrega só tem o andamento (sem dado da
-- empresa, sem RLS) e sai junto com o evento (ON DELETE CASCADE): exclusão da empresa e retenção diária.
CREATE TABLE shared.evento_pendente (
    id         UUID          PRIMARY KEY,
    tipo       VARCHAR(300)  NOT NULL,
    empresa_id UUID,
    payload    JSONB         NOT NULL,
    request_id VARCHAR(64),
    criado_em  TIMESTAMPTZ   NOT NULL
);
CREATE INDEX idx_evento_pendente_empresa ON shared.evento_pendente (empresa_id, criado_em);
CREATE INDEX idx_evento_pendente_criado ON shared.evento_pendente (criado_em);
SELECT public.aplicar_rls_tenant('shared.evento_pendente');

CREATE TABLE shared.evento_entrega (
    id                   UUID          PRIMARY KEY,
    evento_id            UUID          NOT NULL REFERENCES shared.evento_pendente (id) ON DELETE CASCADE,
    ouvinte              VARCHAR(300)  NOT NULL,
    situacao             VARCHAR(20)   NOT NULL CHECK (situacao IN ('PENDENTE', 'PROCESSADO', 'FALHOU')),
    tentativas           INTEGER       NOT NULL DEFAULT 0,
    proxima_tentativa_em TIMESTAMPTZ   NOT NULL,
    em_processamento_ate TIMESTAMPTZ,
    ultimo_erro          VARCHAR(500),
    criado_em            TIMESTAMPTZ   NOT NULL,
    finalizado_em        TIMESTAMPTZ,
    CONSTRAINT uk_evento_entrega UNIQUE (evento_id, ouvinte)
);
CREATE INDEX idx_evento_entrega_fila ON shared.evento_entrega (situacao, proxima_tentativa_em);
CREATE INDEX idx_evento_entrega_finalizado ON shared.evento_entrega (finalizado_em);
