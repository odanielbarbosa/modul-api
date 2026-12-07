-- Numeração sequencial por empresa (porta shared.application.Sequencias, implementada em
-- shared.persistence.SequenciasJdbc): uma linha por (empresa, nome) com o último número dado. O próximo sai de um
-- INSERT ... ON CONFLICT DO UPDATE SET valor = valor + 1 RETURNING valor na MESMA transação do caso de uso: a linha
-- fica travada até o commit (dois registros da mesma empresa e nome se esperam: nenhum número repete) e um rollback
-- desfaz o incremento (nenhum número pula). Nome: "<modulo>.<coisa>" (ex.: gestaofinanceira.lancamento).
-- Dado do kernel (pacote br.com.modul.shared), por isso o schema shared. Excluir a empresa apaga as linhas dela
-- (empresa.application.EmpresaExcluidaListener).
CREATE SCHEMA IF NOT EXISTS shared;
SELECT public.conceder_ao_app('shared');

CREATE TABLE shared.sequencia (
    empresa_id UUID         NOT NULL,
    nome       VARCHAR(100) NOT NULL,
    valor      BIGINT       NOT NULL CHECK (valor > 0),
    CONSTRAINT pk_sequencia PRIMARY KEY (empresa_id, nome)
);

SELECT public.aplicar_rls_tenant('shared.sequencia');
