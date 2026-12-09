-- name: UpdateInstanceSettings :exec
UPDATE instances SET
    name = ?, cpu_count = ?, limit_fps = ?, cpu_affinity_mask = ?, extra_cli_flags_json = ?,
    auto_restart = ?, auto_update_server = ?, auto_update_mods = ?, update_mode = ?, restart_cron = ?, shutdown_warn_mins_json = ?,
    kick_before_shutdown = ?, backup_before_upd = ?, backup_retention = ?, backup_cron = ?, ready_timeout_sec = ?,
    restart_when_empty = ?, restart_max_defer_min = ?, mem_restart_mb = ?, updated_at = ?
WHERE id = ?;

-- name: UpdateInstanceMissionFolder :exec
UPDATE instances SET mission_folder = ?, pending_mission_folder = '', updated_at = ? WHERE id = ?;

-- name: SetPendingMissionFolder :exec
UPDATE instances SET pending_mission_folder = ?, config_pending_restart = 1, updated_at = ? WHERE id = ?;

-- name: PromotePendingMissionFolder :exec
UPDATE instances
SET mission_folder = pending_mission_folder, pending_mission_folder = '', updated_at = ?
WHERE id = ? AND pending_mission_folder != '';

-- name: UpdateServerSettings :exec
UPDATE instance_server_cfg SET
    hostname = ?, max_players = ?, instance_id_cfg = ?, verify_signatures = ?, disable_3rd_person = ?,
    disable_crosshair = ?, server_time = ?, server_time_accel = ?, server_night_accel = ?, extra_json = ?
WHERE instance_id = ?;

-- name: SetJoinPassword :exec
UPDATE instance_server_cfg SET password_enc = ?, password_ver = password_ver + 1 WHERE instance_id = ?;

-- name: SetAdminPassword :exec
UPDATE instance_server_cfg SET admin_password_enc = ?, admin_password_ver = admin_password_ver + 1 WHERE instance_id = ?;

-- name: SetRconPassword :exec
UPDATE instances SET rcon_password_enc = ?, rcon_password_ver = rcon_password_ver + 1 WHERE id = ?;

-- name: NextRevision :one
SELECT CAST(COALESCE(MAX(rev), 0) + 1 AS INTEGER) AS next_rev FROM config_revisions WHERE instance_id = ?;

-- name: InsertRevision :exec
INSERT INTO config_revisions (instance_id, rev, snapshot_json, reason, restored_from_rev, created_by, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: ListRevisions :many
SELECT instance_id, rev, snapshot_json, reason, restored_from_rev, created_by, created_at
FROM config_revisions WHERE instance_id = ? ORDER BY rev DESC;

-- name: GetRevision :one
SELECT instance_id, rev, snapshot_json, reason, restored_from_rev, created_by, created_at
FROM config_revisions WHERE instance_id = ? AND rev = ?;

-- name: PruneRevisions :exec
DELETE FROM config_revisions WHERE instance_id = sqlc.arg(instance_id) AND rev <= CAST(sqlc.arg(cutoff) AS INTEGER);

-- name: DeleteInstanceMods :exec
DELETE FROM instance_mods WHERE instance_id = ?;

-- name: RestoreInstanceMod :exec
INSERT INTO instance_mods (instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, auto_update, active_version, pinned_version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);
