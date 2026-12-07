-- Console de Operação: eventos de segurança (login falho, 401, 403, 429) agregados por hora. Uma linha por hora + tipo
-- + código + IP + e-mail mascarado + rota (sem ids), com a contagem (upsert); nunca uma linha por evento.
-- Campo ausente = '' (a chave primária não aceita nulo). Dado de plataforma: sem RLS.
CREATE TABLE operacao.evento_seguranca (
    hora       TIMESTAMPTZ  NOT NULL,
    tipo       VARCHAR(30)  NOT NULL,              -- LOGIN_FALHO | NAO_AUTENTICADO | ACESSO_NEGADO | LIMITE_EXCEDIDO
    codigo     VARCHAR(100) NOT NULL DEFAULT '',
    ip         VARCHAR(64)  NOT NULL DEFAULT '',
    email      VARCHAR(200) NOT NULL DEFAULT '',   -- já mascarado (d***@acme.com)
    rota       VARCHAR(200) NOT NULL DEFAULT '',   -- método + caminho, ids trocados por {id}
    quantidade BIGINT       NOT NULL,
    PRIMARY KEY (hora, tipo, codigo, ip, email, rota)
);
