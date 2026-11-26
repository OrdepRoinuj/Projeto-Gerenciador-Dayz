-- F2: protecao contra replay de codigos TOTP (o mesmo passo de 30 s nao vale duas vezes).
-- +goose Up
ALTER TABLE users ADD COLUMN totp_last_step INTEGER NOT NULL DEFAULT 0;
CREATE INDEX idx_refresh_tokens_family ON refresh_tokens (family_id);

-- +goose Down
DROP INDEX idx_refresh_tokens_family;
ALTER TABLE users DROP COLUMN totp_last_step;