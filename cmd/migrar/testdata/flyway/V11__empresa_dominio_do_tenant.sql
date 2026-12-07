-- Domínio de e-mail do tenant (ex.: artconstrucoes.com.br). Default derivado do primeiro nome da
-- razão social; o cliente escolhe o definitivo no primeiro acesso do admin. Os logins dos usuários
-- da empresa usam este domínio.
ALTER TABLE empresa.empresa ADD COLUMN dominio VARCHAR(120);

-- Backfill: primeiro nome da razão social (minúsculo, só letras/dígitos) + '.com.br'; sufixo
-- numérico em caso de empate; fallback baseado no id quando o nome fica vazio.
WITH base AS (
    SELECT id,
           NULLIF(lower(regexp_replace(split_part(trim(razao_social), ' ', 1), '[^A-Za-z0-9]', '', 'g')), '') AS nome,
           row_number() OVER (
               PARTITION BY NULLIF(lower(regexp_replace(split_part(trim(razao_social), ' ', 1), '[^A-Za-z0-9]', '', 'g')), '')
               ORDER BY criada_em, id
           ) AS n
    FROM empresa.empresa
)
UPDATE empresa.empresa e
SET dominio = coalesce(b.nome, 'empresa' || substr(replace(e.id::text, '-', ''), 1, 6))
              || CASE WHEN b.n = 1 THEN '' ELSE b.n::text END
              || '.com.br'
FROM base b
WHERE e.id = b.id;

ALTER TABLE empresa.empresa ALTER COLUMN dominio SET NOT NULL;
ALTER TABLE empresa.empresa ADD CONSTRAINT empresa_dominio_unique UNIQUE (dominio);
