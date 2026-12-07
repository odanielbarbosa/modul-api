-- task 14: licenças podem ser concedidas direto pela plataforma (SUPER_ADMIN), sem contrato formal.
-- contrato_id passa a ser opcional.
ALTER TABLE contratolicenca.licenca ALTER COLUMN contrato_id DROP NOT NULL;
