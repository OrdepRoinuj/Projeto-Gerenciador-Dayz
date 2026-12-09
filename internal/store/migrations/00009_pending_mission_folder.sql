-- +goose Up
-- C4: separa a missao pendente de uma instancia em execucao da missao ativa em uso,
-- evitando que serverDZ.cfg, Editor de Conteudo, Validador e Backup divirjam antes do restart.
ALTER TABLE instances ADD COLUMN pending_mission_folder TEXT NOT NULL DEFAULT '';

-- +goose Down
SELECT 1;
