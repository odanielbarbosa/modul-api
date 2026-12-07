-- task 13: senha provisória (troca no 1º login). Admins criados no provisionamento de empresa
-- nascem com senha temporária aleatória e senha_provisoria = TRUE.
ALTER TABLE identidadeacesso.usuario
    ADD COLUMN senha_provisoria BOOLEAN NOT NULL DEFAULT FALSE;
