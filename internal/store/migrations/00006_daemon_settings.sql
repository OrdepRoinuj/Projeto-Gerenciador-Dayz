-- Configuracoes dinamicas globais do daemon (ex.: frequencia de verificacao de atualizacoes),
-- persistidas em ord.db sem editar ord.toml nem armazenar segredos (ADR-05).
-- +goose Up
CREATE TABLE daemon_settings (
    key         TEXT PRIMARY KEY,
    value       TEXT NOT NULL,
    updated_by  TEXT NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- +goose Down
DROP TABLE daemon_settings;
