-- name: UpsertSteamMod :exec
INSERT INTO mods (workshop_id, name, source, remote_updated_at, remote_status, last_checked_at)
VALUES (?, ?, 'steam', ?, ?, ?)
ON CONFLICT (workshop_id) DO UPDATE SET
    name = excluded.name,
    remote_updated_at = MAX(mods.remote_updated_at, excluded.remote_updated_at),
    remote_status = excluded.remote_status,
    last_checked_at = excluded.last_checked_at;

-- name: UpsertLocalMod :exec
INSERT INTO mods (workshop_id, name, source, local_source_path)
VALUES (?, ?, 'local', ?)
ON CONFLICT (workshop_id) DO UPDATE SET name = excluded.name, local_source_path = excluded.local_source_path;

-- name: GetMod :one
SELECT workshop_id, name, source, local_source_path, remote_updated_at, remote_status, last_checked_at
FROM mods WHERE workshop_id = ?;

-- name: BumpRemoteUpdated :exec
UPDATE mods SET remote_updated_at = MAX(remote_updated_at, CAST(sqlc.arg(new_updated_at) AS INTEGER)) WHERE workshop_id = sqlc.arg(workshop_id);

-- name: InsertModVersion :exec
INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, bikeys_json, installed_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (workshop_id, version) DO NOTHING;

-- name: UpsertModVersion :exec
INSERT INTO mod_versions (workshop_id, version, path, size_bytes, content_hash, bikeys_json, status, installed_at)
VALUES (?, ?, ?, ?, ?, ?, 'ready', ?)
ON CONFLICT (workshop_id, version) DO UPDATE SET
    path = excluded.path,
    size_bytes = excluded.size_bytes,
    content_hash = excluded.content_hash,
    bikeys_json = excluded.bikeys_json,
    status = 'ready',
    installed_at = excluded.installed_at;

-- name: GetModVersion :one
SELECT workshop_id, version, path, size_bytes, content_hash, bikeys_json, status, installed_at
FROM mod_versions WHERE workshop_id = ? AND version = ?;

-- name: LatestReadyVersion :one
SELECT version FROM mod_versions
WHERE workshop_id = ? AND status = 'ready'
ORDER BY installed_at DESC, version DESC
LIMIT 1;

-- name: ListModVersions :many
SELECT workshop_id, version, path, size_bytes, content_hash, bikeys_json, status, installed_at
FROM mod_versions WHERE workshop_id = ? ORDER BY installed_at DESC, version DESC;

-- name: NextLoadOrder :one
SELECT CAST(COALESCE(MAX(load_order), 0) + 1 AS INTEGER) AS next_order
FROM instance_mods WHERE instance_id = ? AND mod_type = ?;

-- name: InsertInstanceMod :exec
INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, copy_keys, active_version)
VALUES (?, ?, ?, ?, ?, ?);

-- name: InsertInstanceModFull :exec
INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, active_version, pinned_version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: DeleteInstanceMod :execrows
DELETE FROM instance_mods WHERE instance_id = ? AND workshop_id = ?;

-- name: NegateLoadOrders :exec
UPDATE instance_mods SET load_order = -load_order WHERE instance_id = ? AND mod_type = ?;

-- name: NegateAllInstanceLoadOrders :exec
UPDATE instance_mods SET load_order = -load_order WHERE instance_id = ?;

-- name: SetLoadOrder :execrows
UPDATE instance_mods SET load_order = ? WHERE instance_id = ? AND workshop_id = ? AND mod_type = ?;

-- name: UpdateInstanceModState :execrows
UPDATE instance_mods
SET mod_type = ?, load_order = ?, enabled = ?, pinned_version = ?
WHERE instance_id = ? AND workshop_id = ?;

-- name: ModsOfType :many
SELECT workshop_id FROM instance_mods WHERE instance_id = ? AND mod_type = ? ORDER BY load_order;

-- name: SetPinnedVersion :execrows
UPDATE instance_mods SET pinned_version = ? WHERE instance_id = ? AND workshop_id = ?;

-- name: SetActiveVersion :exec
UPDATE instance_mods SET active_version = ? WHERE instance_id = ? AND workshop_id = ?;

-- name: ActivateFirstVersion :exec
UPDATE instance_mods SET active_version = ? WHERE workshop_id = ? AND active_version IS NULL;

-- name: GetInstanceMod :one
SELECT instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, auto_update, active_version, pinned_version
FROM instance_mods WHERE instance_id = ? AND workshop_id = ?;

-- name: PendingModDownload :one
SELECT id FROM jobs
WHERE job_type = 'download_mod' AND status IN ('queued', 'running') AND payload_json = ?
LIMIT 1;

-- name: PendingModDownloadByWorkshopID :one
SELECT id FROM jobs
WHERE job_type = 'download_mod'
  AND status IN ('queued', 'running')
  AND json_extract(payload_json, '$.workshop_id') = CAST(sqlc.arg(workshop_id) AS TEXT)
ORDER BY seq ASC
LIMIT 1;

-- name: PendingModDownloadJobByWorkshopID :one
SELECT id, status, payload_json FROM jobs
WHERE job_type = 'download_mod'
  AND status IN ('queued', 'running')
  AND json_extract(payload_json, '$.workshop_id') = CAST(sqlc.arg(workshop_id) AS TEXT)
ORDER BY seq ASC
LIMIT 1;

-- name: PromoteModDownloadToRepair :execrows
UPDATE jobs SET payload_json = ?
WHERE id = ? AND status = 'queued' AND job_type = 'download_mod';

-- name: ListInstancesUsingMod :many
SELECT im.instance_id, i.status, im.active_version, im.pinned_version, im.auto_update, im.enabled
FROM instance_mods im
JOIN instances i ON i.id = im.instance_id
WHERE im.workshop_id = ?
ORDER BY im.instance_id;

-- name: ListAffectedInstancesByMod :many
SELECT i.id, i.name, i.status, i.root_path
FROM instance_mods im
JOIN instances i ON i.id = im.instance_id
WHERE im.workshop_id = ?
ORDER BY i.port_slot, i.id;

-- name: DeleteInstanceModsByWorkshopID :execrows
DELETE FROM instance_mods WHERE workshop_id = ?;

-- name: ListSteamMods :many
SELECT workshop_id, name, source, local_source_path, remote_updated_at, remote_status, last_checked_at
FROM mods
WHERE source = 'steam'
ORDER BY workshop_id;

-- name: MarkConfigPending :exec
UPDATE instances SET config_pending_restart = 1, updated_at = ?
WHERE id = ? AND status NOT IN ('stopped', 'crashed', 'crash_loop');

-- name: ClearConfigPending :exec
UPDATE instances SET config_pending_restart = 0 WHERE id = ?;

-- name: ListLinkedSteamMods :many
SELECT DISTINCT m.workshop_id FROM mods m JOIN instance_mods im ON im.workshop_id = m.workshop_id
WHERE m.source = 'steam' ORDER BY m.workshop_id;

-- name: UpdateRemoteState :exec
UPDATE mods SET remote_updated_at = MAX(remote_updated_at, CAST(sqlc.arg(updated_ms) AS INTEGER)),
                remote_status = sqlc.arg(status), last_checked_at = sqlc.arg(checked_at)
WHERE workshop_id = sqlc.arg(workshop_id);

-- name: ListServerApps :many
SELECT DISTINCT server_app_id FROM instances ORDER BY server_app_id;

-- name: ListAllModVersions :many
SELECT mv.workshop_id, mv.version, mv.path, mv.size_bytes, mv.status, mv.installed_at,
       m.name, m.source, m.remote_updated_at, m.remote_status, m.last_checked_at
FROM mod_versions mv JOIN mods m ON m.workshop_id = mv.workshop_id
ORDER BY mv.workshop_id, mv.installed_at DESC, mv.version DESC;

-- name: ListModReferences :many
SELECT instance_id, workshop_id, active_version, pinned_version FROM instance_mods;

-- name: MarkVersionGCPending :exec
UPDATE mod_versions SET status = 'gc_pending' WHERE workshop_id = ? AND version = ?;

-- name: MarkVersionGCPendingIfUnused :execrows
UPDATE mod_versions
SET status = 'gc_pending'
WHERE mod_versions.workshop_id = ?1
  AND mod_versions.version = ?2
  AND mod_versions.status = 'ready'
  AND NOT EXISTS (
      SELECT 1 FROM instance_mods im
      WHERE im.workshop_id = ?1
        AND (im.active_version = ?2 OR im.pinned_version = ?2)
  );

-- name: RevertVersionGCPending :execrows
UPDATE mod_versions
SET status = 'ready'
WHERE workshop_id = ?1
  AND version = ?2
  AND status = 'gc_pending';

-- name: DeleteModVersion :exec
DELETE FROM mod_versions WHERE workshop_id = ? AND version = ?;

-- name: DeleteModVersionsByWorkshopID :exec
DELETE FROM mod_versions WHERE workshop_id = ?;

-- name: DeleteMod :execrows
DELETE FROM mods WHERE workshop_id = ?;
