-- Teto da sessão: o login vale no máximo 8 h (modul.auth.duracao-maxima-da-sessao), mesmo para quem usa sem parar.
-- Cada /auth/refresh cria uma linha nova na família, então o início do login vai em todas as linhas dela.
-- Só aditiva: nulo nas linhas de antes (o domínio conta a partir do criada_em delas).
ALTER TABLE identidadeacesso.sessao ADD COLUMN iniciada_em TIMESTAMPTZ;
