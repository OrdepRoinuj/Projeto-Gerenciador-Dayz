-- Opcao auto_restart por instancia (0 = somente inicio manual no arranque do host/servico; 1 = retoma automaticamente).
-- +goose Up
ALTER TABLE instances
    ADD COLUMN auto_restart INTEGER NOT NULL DEFAULT 0 CHECK (auto_restart IN (0, 1));

-- +goose Down
ALTER TABLE instances
    DROP COLUMN auto_restart;
