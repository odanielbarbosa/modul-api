-- Aceite dos Termos de Uso e da Política de Privacidade no cadastro (POST /cadastro): a versão aceita (a data dos
-- documentos, ex. 2026-11-26) e quando o gestor aceitou — prova do aceite. Nulas: empresa criada pelo operador, pela
-- Demo ou antes desta migration não tem aceite registrado. Aditiva; o RLS da tabela já cobre as colunas novas.
ALTER TABLE empresa.empresa ADD COLUMN termos_versao VARCHAR(20);
ALTER TABLE empresa.empresa ADD COLUMN termos_aceitos_em TIMESTAMPTZ;
