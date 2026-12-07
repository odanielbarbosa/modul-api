-- Número sequencial do lançamento por empresa (1, 2, 3...), tirado da porta Sequencias (shared.sequencia, nome
-- 'gestaofinanceira.lancamento') na transação do registro. Os que já existem são numerados pela ordem de criação
-- (criado_em, id como desempate), empresa por empresa, e a sequência de cada empresa continua do maior número.
-- Expand/contract (CONTEXT §5): a coluna nasce SEM NOT NULL porque a imagem anterior (rollback) ainda grava lançamento
-- sem número; o NOT NULL vem numa migration futura, quando não houver mais volta. Único por empresa desde já.
ALTER TABLE gestaofinanceira.lancamento ADD COLUMN numero BIGINT;

UPDATE gestaofinanceira.lancamento l
   SET numero = n.numero
  FROM (SELECT id, row_number() OVER (PARTITION BY empresa_id ORDER BY criado_em, id) AS numero
          FROM gestaofinanceira.lancamento) n
 WHERE l.id = n.id;

CREATE UNIQUE INDEX uq_lancamento_empresa_numero ON gestaofinanceira.lancamento (empresa_id, numero);

INSERT INTO shared.sequencia (empresa_id, nome, valor)
SELECT empresa_id, 'gestaofinanceira.lancamento', max(numero)
  FROM gestaofinanceira.lancamento
 GROUP BY empresa_id
ON CONFLICT (empresa_id, nome) DO UPDATE SET valor = GREATEST(shared.sequencia.valor, EXCLUDED.valor);
