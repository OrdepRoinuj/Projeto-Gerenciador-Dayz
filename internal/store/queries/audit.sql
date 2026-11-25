-- name: LastAuditHash :one
SELECT hash FROM audit_logs ORDER BY id DESC LIMIT 1;

-- name: InsertAudit :one
INSERT INTO audit_logs (created_at, actor_type, actor_id, actor_ip, instance_id, action, result, metadata_json, prev_hash, hash)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListAuditChain :many
SELECT * FROM audit_logs ORDER BY id;
