-- Centros de custo: a "obra" generalizada. Cada uma ganha um tipo (OBRA, ESCRITORIO, VEICULO, OUTRO; o domínio
-- valida). As que já existem são obras. Aditiva: coluna nova com padrão.
ALTER TABLE gestaofinanceira.obra ADD COLUMN tipo VARCHAR(20) NOT NULL DEFAULT 'OBRA';
