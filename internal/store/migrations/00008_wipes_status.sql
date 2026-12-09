-- C5: diario em duas fases na tabela wipes (in_progress -> completed | failed) para recuperacao apos queda.
-- +goose Up
ALTER TABLE wipes ADD COLUMN status TEXT NOT NULL DEFAULT 'completed'
    CHECK (status IN ('in_progress', 'completed', 'failed'));
CREATE INDEX idx_wipes_status ON wipes (status);

-- +goose Down
DROP INDEX idx_wipes_status;
ALTER TABLE wipes DROP COLUMN status;
