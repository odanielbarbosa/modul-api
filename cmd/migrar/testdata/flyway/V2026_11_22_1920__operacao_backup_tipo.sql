-- Fase 9, item 16: o mesmo POST /operacao/backups recebe também o teste semanal de restore (testar-restore.sh). As
-- execuções antigas são todas backups.
ALTER TABLE operacao.backup ADD COLUMN tipo VARCHAR(10) NOT NULL DEFAULT 'BACKUP';
