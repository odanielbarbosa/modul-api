-- Instagram e WhatsApp do lead, cadastrados pela pessoa (a base pública do CNPJ não tem): o usuário do Instagram sem
-- o @ e o número do WhatsApp só com dígitos, com o 55. Opcionais (aditiva).
ALTER TABLE leads.lead ADD COLUMN instagram VARCHAR(30);
ALTER TABLE leads.lead ADD COLUMN whatsapp VARCHAR(13);
