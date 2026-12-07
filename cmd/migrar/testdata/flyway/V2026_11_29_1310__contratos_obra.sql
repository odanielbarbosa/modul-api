-- O contrato ligado a uma obra (centro de custo) da Gestão Financeira. Sem FK: a obra é de outro módulo/schema; o caso
-- de uso confere pela GestaoFinanceiraApi que ela é da empresa. Nula = sem obra.
ALTER TABLE contratos.contrato
    ADD COLUMN obra_id UUID;
