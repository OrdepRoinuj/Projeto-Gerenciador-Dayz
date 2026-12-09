-- +goose Up
-- M2: registra o motivo da parada ('host_preshutdown', 'manual', '') para que a reconciliacao
-- de uma instancia em stopping cujo processo ja encerrou (ex.: PRESHUTDOWN sem RCon)
-- preserve desired_state em vez de zera-lo.
ALTER TABLE instances ADD COLUMN stop_reason TEXT NOT NULL DEFAULT '';

-- +goose Down
SELECT 1;
