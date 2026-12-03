-- name: GetDaemonSetting :one
SELECT key, value, updated_by, updated_at
FROM daemon_settings
WHERE key = ?;

-- name: ListDaemonSettings :many
SELECT key, value, updated_by, updated_at
FROM daemon_settings
ORDER BY key;

-- name: UpsertDaemonSetting :exec
INSERT INTO daemon_settings (key, value, updated_by, updated_at)
VALUES (?, ?, ?, ?)
ON CONFLICT (key) DO UPDATE SET
    value = excluded.value,
    updated_by = excluded.updated_by,
    updated_at = excluded.updated_at;

-- name: DeleteDaemonSetting :exec
DELETE FROM daemon_settings WHERE key = ?;
