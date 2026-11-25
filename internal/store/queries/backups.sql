-- name: InsertBackup :exec
INSERT INTO backups (id, instance_id, kind, consistency, label, path, size_bytes, sha256, manifest_json, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListBackups :many
SELECT id, instance_id, kind, consistency, label, path, size_bytes, sha256, manifest_json, created_by, created_at
FROM backups WHERE instance_id = ? ORDER BY created_at DESC;

-- name: GetBackup :one
SELECT id, instance_id, kind, consistency, label, path, size_bytes, sha256, manifest_json, created_by, created_at
FROM backups WHERE id = ?;

-- name: ListBackupsOfKind :many
SELECT id, path FROM backups WHERE instance_id = ? AND kind = ? ORDER BY created_at DESC, id DESC;

-- name: DeleteBackup :exec
DELETE FROM backups WHERE id = ?;

-- name: InsertWipe :exec
INSERT INTO wipes (id, instance_id, mode, storage_rel_path, path, size_bytes, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: LatestWipe :one
SELECT id, instance_id, mode, storage_rel_path, path, size_bytes, boots_after, undone_at, created_by, created_at
FROM wipes WHERE instance_id = ? ORDER BY created_at DESC, id DESC LIMIT 1;

-- name: ListWipes :many
SELECT id, instance_id, mode, storage_rel_path, path, size_bytes, boots_after, undone_at, created_by, created_at
FROM wipes WHERE instance_id = ? ORDER BY created_at DESC, id DESC;

-- name: MarkWipeUndone :exec
UPDATE wipes SET undone_at = ? WHERE id = ?;

-- name: CountBootAfterWipe :exec
UPDATE wipes SET boots_after = boots_after + 1
WHERE id = (SELECT w.id FROM wipes w WHERE w.instance_id = ? ORDER BY w.created_at DESC, w.id DESC LIMIT 1);

-- name: DeleteWipe :exec
DELETE FROM wipes WHERE id = ?;
