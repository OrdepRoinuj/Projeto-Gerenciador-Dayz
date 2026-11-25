-- name: CreateInstance :exec
INSERT INTO instances (id, name, root_path, mission_template, mission_folder, port_slot, game_port, query_port, rcon_port,
                       rcon_password_enc, cpu_count, limit_fps, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CreateServerCfg :exec
INSERT INTO instance_server_cfg (instance_id, hostname, password_enc, admin_password_enc, password_ver, max_players)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ListEnabledMods :many
SELECT workshop_id, mod_type, active_version FROM instance_mods
WHERE instance_id = ? AND enabled = 1
ORDER BY mod_type, load_order;

-- name: SaveRuntime :exec
-- Estado de execucao de uma instancia, gravado pelo supervisor de uma vez.
UPDATE instances
SET status = ?, desired_state = ?, crash_count = ?, restart_paused = ?, last_boot_failure_json = ?,
    pid = ?, pid_started_at = ?, pid_executable_path = ?, last_ready_ms = ?, updated_at = ?
WHERE id = ?;

-- name: FailRunningJobs :execrows
UPDATE jobs SET status = 'failed', error_message = 'daemon_restart', finished_at = ?
WHERE status = 'running';

-- name: ListInstanceMods :many
SELECT instance_id, workshop_id, mod_type, load_order, enabled, copy_keys, auto_update, active_version, pinned_version
FROM instance_mods WHERE instance_id = ? ORDER BY mod_type, load_order;

-- name: InsertInstance :exec
INSERT INTO instances (id, name, status, desired_state, server_app_id, root_path, mission_template, mission_folder,
                       port_slot, game_port, query_port, rcon_port, rcon_password_enc, created_at, updated_at)
VALUES (?, ?, 'updating', 'stopped', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: FinishDeploy :exec
UPDATE instances SET status = ?, server_build_id = ?, mission_template_hash = ?, updated_at = ? WHERE id = ?;

-- name: BeginRedeploy :execrows
UPDATE instances SET status = 'updating', updated_at = ? WHERE id = ? AND status IN ('stopped', 'crashed', 'crash_loop');
