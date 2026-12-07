-- A conta lançada a partir de um contrato da Gestão de Contratos guarda o id dele (sem FK: o contrato é de outro
-- módulo/schema; quem lança é a GestaoFinanceiraApi, chamada pela Gestão de Contratos). Nula = conta lançada à mão.
ALTER TABLE gestaofinanceira.lancamento
    ADD COLUMN contrato_id UUID;
