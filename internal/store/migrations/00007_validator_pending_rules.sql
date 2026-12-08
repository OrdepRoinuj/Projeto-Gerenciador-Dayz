-- Regras de validacao marcadas como pendentes por instancia para permitir publicacao controlada.
-- Erros de sintaxe XML/JSON (rule = 'syntax') nunca podem ser marcados como pendentes (validado no servico).
-- +goose Up
CREATE TABLE validator_pending_rules (
    instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    rule        TEXT NOT NULL,
    file_path   TEXT NOT NULL,
    item_key    TEXT NOT NULL DEFAULT '',
    reason      TEXT NOT NULL DEFAULT '',
    marked_by   TEXT NOT NULL,
    marked_at   INTEGER NOT NULL,
    PRIMARY KEY (instance_id, fingerprint)
);

CREATE INDEX idx_validator_pending_instance ON validator_pending_rules (instance_id, marked_at DESC);

-- +goose Down
DROP INDEX IF EXISTS idx_validator_pending_instance;
DROP TABLE validator_pending_rules;
