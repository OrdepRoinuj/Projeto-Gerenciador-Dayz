-- name: GetInstance :one
SELECT * FROM instances WHERE id = ?;

-- name: ListInstances :many
SELECT * FROM instances ORDER BY port_slot;

-- name: ListInstancesByStatus :many
SELECT * FROM instances WHERE status = ? ORDER BY port_slot;

-- name: UsedPortSlots :many
SELECT port_slot FROM instances ORDER BY port_slot;

-- name: SetInstanceStatus :exec
UPDATE instances SET status = ?, updated_at = ? WHERE id = ?;

-- name: SetInstanceProcess :exec
UPDATE instances
SET pid = ?, pid_started_at = ?, pid_executable_path = ?, updated_at = ?
WHERE id = ?;

-- name: SetInstanceReady :exec
UPDATE instances SET status = 'running', last_ready_ms = ?, crash_count = 0, updated_at = ? WHERE id = ?;

-- name: GetServerCfg :one
SELECT * FROM instance_server_cfg WHERE instance_id = ?;
