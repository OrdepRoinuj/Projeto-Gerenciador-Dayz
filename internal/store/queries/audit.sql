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
