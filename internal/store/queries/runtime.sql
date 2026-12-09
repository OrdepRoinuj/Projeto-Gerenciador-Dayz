-- name: CreateInstance :exec
INSERT INTO instances (id, name, root_path, mission_template, mission_folder, port_slot, game_port, query_port, rcon_port,
                       rcon_password_enc, cpu_count, limit_fps, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CreateServerCfg :exec
INSERT INTO instance_server_cfg (instance_id, hostname, password_enc, admin_password_enc, password_ver, max_players)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ListEnabledMods :many
SELECT im.workshop_id, m.name, im.mod_type, im.active_version, im.copy_keys, im.auto_update, im.pinned_version
FROM instance_mods im
JOIN mods m ON m.workshop_id = im.workshop_id
WHERE im.instance_id = ? AND im.enabled = 1
ORDER BY im.mod_type, im.load_order;

-- name: SaveRuntime :exec
-- Estado de execucao de uma instancia, gravado pelo supervisor de uma vez.
UPDATE instances
SET status = ?, desired_state = ?, stop_reason = ?, crash_count = ?, restart_paused = ?, last_boot_failure_json = ?,
    pid = ?, pid_started_at = ?, pid_executable_path = ?, last_ready_ms = ?, updated_at = ?
WHERE id = ?;

-- name: FailRunningJobs :execrows
UPDATE jobs SET status = 'failed', error_message = 'daemon_restart', finished_at = ?
WHERE status = 'running';

-- name: ListInstanceMods :many
SELECT im.workshop_id, im.mod_type, im.load_order, im.enabled, im.copy_keys, im.auto_update, im.active_version, im.pinned_version,
       m.name, m.source, m.remote_status,
       CAST(COALESCE((SELECT mv.version FROM mod_versions mv WHERE mv.workshop_id = im.workshop_id AND mv.status = 'ready'
        ORDER BY mv.installed_at DESC, mv.version DESC LIMIT 1), '') AS TEXT) AS latest_version
FROM instance_mods im JOIN mods m ON m.workshop_id = im.workshop_id
WHERE im.instance_id = ? ORDER BY im.mod_type, im.load_order;

-- name: InsertInstance :exec
INSERT INTO instances (id, name, status, desired_state, server_app_id, root_path, mission_template, mission_folder,
                       port_slot, game_port, query_port, rcon_port, rcon_password_enc, created_at, updated_at)
VALUES (?, ?, 'updating', 'stopped', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: FinishDeploy :exec
UPDATE instances SET status = ?, server_build_id = ?, mission_template_hash = ?, updated_at = ? WHERE id = ?;

-- name: BeginRedeploy :execrows
UPDATE instances SET status = 'updating', updated_at = ? WHERE id = ? AND status IN ('stopped', 'crashed', 'crash_loop');

-- name: DeleteInstance :execrows
DELETE FROM instances WHERE id = ?;

-- name: CancelInstanceQueuedJobs :execrows
UPDATE jobs SET status = 'cancelled', finished_at = ? WHERE instance_id = ? AND status = 'queued';

-- name: CountRunningInstanceJobs :one
SELECT COUNT(*) FROM jobs WHERE instance_id = ? AND status = 'running';
