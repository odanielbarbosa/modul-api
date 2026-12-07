-- Idempotency-Key (shared.web.IdempotenciaFilter/IdempotenciaInterceptor, shared.persistence.RequisicoesIdempotentesJdbc):
-- um POST/PATCH autenticado com o header Idempotency-Key reserva (usuario_id, chave) ANTES de rodar e conclui DEPOIS
-- com a resposta (só 2xx); erro libera a reserva. Repetição com o mesmo pedido (hash de método + caminho + corpo)
-- devolve a resposta guardada; pedido diferente com a mesma chave = 422; ainda em andamento = 409. Validade: 24 h
-- (modul.resiliencia.idempotencia.validade); a retenção diária do Console apaga as vencidas.
-- Por usuário (a chave é dele) e com a empresa dele para o RLS; operador da plataforma e usuário do Mercado Solidário
-- (sem empresa) ficam com empresa_id nulo, visíveis só em modo plataforma. Excluir a empresa apaga as linhas dela
-- (empresa.application.EmpresaExcluidaListener).
CREATE TABLE shared.requisicao_idempotente (
    id               UUID         PRIMARY KEY,
    empresa_id       UUID,
    usuario_id       UUID         NOT NULL,
    chave            UUID         NOT NULL,
    hash             VARCHAR(64)  NOT NULL,
    situacao         VARCHAR(20)  NOT NULL CHECK (situacao IN ('EM_ANDAMENTO', 'CONCLUIDA')),
    status_http      SMALLINT,
    tipo_do_conteudo VARCHAR(255),
    localizacao      VARCHAR(2000),
    corpo            BYTEA,
    criada_em        TIMESTAMPTZ  NOT NULL,
    expira_em        TIMESTAMPTZ  NOT NULL,
    CONSTRAINT uk_requisicao_idempotente_usuario_chave UNIQUE (usuario_id, chave)
);
CREATE INDEX idx_requisicao_idempotente_empresa ON shared.requisicao_idempotente (empresa_id);
CREATE INDEX idx_requisicao_idempotente_expira ON shared.requisicao_idempotente (expira_em);

SELECT public.aplicar_rls_tenant('shared.requisicao_idempotente');
