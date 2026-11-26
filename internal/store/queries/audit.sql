-- name: LastAuditHash :one
SELECT hash FROM audit_logs ORDER BY id DESC LIMIT 1;

-- name: InsertAudit :one
INSERT INTO audit_logs (created_at, actor_type, actor_id, actor_ip, instance_id, action, result, metadata_json, prev_hash, hash)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListAuditChain :many
SELECT * FROM audit_logs ORDER BY id;

-- name: ListDeletedInstanceIDs :many
SELECT DISTINCT instance_id FROM audit_logs
WHERE action = 'instance.delete' AND result = 'success' AND instance_id IS NOT NULL;

-- name: ListRecentAudit :many
SELECT id, created_at, actor_type, actor_id, actor_ip, instance_id, action, result, metadata_json FROM audit_logs
ORDER BY id DESC LIMIT ?;

-- name: ListAuditFiltered :many
-- Filtros opcionais (texto vazio = sem filtro); before_id = 0 comeca do fim.
SELECT id, created_at, actor_type, actor_id, actor_ip, instance_id, action, result, metadata_json FROM audit_logs
WHERE (CAST(sqlc.arg(action) AS TEXT) = '' OR action LIKE CAST(sqlc.arg(action) AS TEXT) || '%')
  AND (CAST(sqlc.arg(instance) AS TEXT) = '' OR instance_id = CAST(sqlc.arg(instance) AS TEXT))
  AND (CAST(sqlc.arg(actor) AS TEXT) = '' OR actor_id = CAST(sqlc.arg(actor) AS TEXT))
  AND (CAST(sqlc.arg(result) AS TEXT) = '' OR result = CAST(sqlc.arg(result) AS TEXT))
  AND (CAST(sqlc.arg(before_id) AS INTEGER) = 0 OR id < CAST(sqlc.arg(before_id) AS INTEGER))
ORDER BY id DESC LIMIT CAST(sqlc.arg(lim) AS INTEGER);