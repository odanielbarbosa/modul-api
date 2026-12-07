-- Saldo da Lia: cada plano dá um saldo de pedidos do assistente por mês (renova todo dia 1º, não acumula). Nulo = o
-- padrão do ambiente (modul.cognitivo.franquia-padrao-por-mes). Aditiva: coluna nova, opcional.
ALTER TABLE contratolicenca.plano ADD COLUMN pedidos_lia_mes INTEGER;
