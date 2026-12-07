-- Baseline: cria os schemas por módulo (isolamento por MÓDULO — ver §8.1 do CONTEXT.md).
-- O isolamento por TENANT é feito pela coluna empresa_id nas tabelas de cada módulo.
CREATE SCHEMA IF NOT EXISTS empresa;
CREATE SCHEMA IF NOT EXISTS identidadeacesso;
CREATE SCHEMA IF NOT EXISTS contratolicenca;
CREATE SCHEMA IF NOT EXISTS gestaofinanceira;
