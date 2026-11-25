-- Esquema inicial do ord.db, transcrito da spec §8.1 (v3.3). Nao editar: mudancas de esquema entram em migracoes novas.
-- +goose Up
-- Pragmas aplicados POR CONEXÃO via DSN (§2.4), não por db.Exec:
--   journal_mode=WAL, foreign_keys=1, busy_timeout=5000, synchronous=NORMAL
--   pool de escrita: _txlock=immediate

-- ============================================================
-- Instâncias
-- ============================================================
CREATE TABLE instances (
    id                      TEXT PRIMARY KEY,                     -- slug: ^[a-z0-9_]{3,40}$
    name                    TEXT NOT NULL,
    status                  TEXT NOT NULL DEFAULT 'stopped'
                            CHECK (status IN ('stopped','starting','running','stopping',
                                              'updating','crashed','crash_loop','frozen')),
    desired_state           TEXT NOT NULL DEFAULT 'stopped'
                            CHECK (desired_state IN ('running','stopped')),
    restart_paused          INTEGER NOT NULL DEFAULT 0,
    crash_count             INTEGER NOT NULL DEFAULT 0,
    config_pending_restart  INTEGER NOT NULL DEFAULT 0,           -- §4.8
    last_boot_failure_json  TEXT,                                 -- §5.5.1: {code, message, log_lines[], at}

    -- Identidade do processo (revalidada antes de qualquer sinal ao SO)
    pid                     INTEGER,
    pid_started_at          INTEGER,
    pid_executable_path     TEXT,

    -- Servidor
    server_app_id           INTEGER NOT NULL DEFAULT 223350 CHECK (server_app_id IN (223350, 1042420)),
    server_build_id         TEXT,

    -- Caminhos e missão
    root_path               TEXT NOT NULL UNIQUE,
    mission_template        TEXT NOT NULL DEFAULT 'dayzOffline.chernarusplus',
    mission_folder          TEXT NOT NULL,                        -- ex: 'ord.chernarusplus'
    mission_template_hash   TEXT,

    -- Rede (derivada de port_slot)
    port_slot               INTEGER NOT NULL UNIQUE,
    game_port               INTEGER NOT NULL UNIQUE,
    query_port              INTEGER NOT NULL UNIQUE,
    rcon_port               INTEGER NOT NULL UNIQUE,
    rcon_password_enc       TEXT NOT NULL,
    rcon_password_ver       INTEGER NOT NULL DEFAULT 1,           -- §4.8: incrementa a cada troca; nunca derivado da senha

    -- Recursos
    cpu_count               INTEGER NOT NULL DEFAULT 4,
    limit_fps               INTEGER NOT NULL DEFAULT 200,
    cpu_affinity_mask       TEXT,                                 -- ex: '0x0F'
    extra_cli_flags_json    TEXT NOT NULL DEFAULT '["-doLogs","-adminLog","-netLog","-freezeCheck"]',

    -- Automação
    auto_update_server      INTEGER NOT NULL DEFAULT 0,
    auto_update_mods        INTEGER NOT NULL DEFAULT 1,
    update_mode             TEXT NOT NULL DEFAULT 'scheduled'
                            CHECK (update_mode IN ('immediate','scheduled','manual')),
    restart_cron            TEXT DEFAULT '0 */6 * * *',
    shutdown_warn_mins_json TEXT NOT NULL DEFAULT '[10,5,1]',
    kick_before_shutdown    INTEGER NOT NULL DEFAULT 0,
    backup_before_upd       INTEGER NOT NULL DEFAULT 1,
    backup_retention        INTEGER NOT NULL DEFAULT 15,
    backup_cron             TEXT,                                 -- NULL = sem backup agendado
    ready_timeout_sec       INTEGER,                              -- NULL = ORD_READY_TIMEOUT_SEC
    last_ready_ms           INTEGER,                              -- tempo até o handshake RCon no último boot bem-sucedido
    restart_when_empty      INTEGER NOT NULL DEFAULT 0,           -- §5.5.2
    restart_max_defer_min   INTEGER NOT NULL DEFAULT 60,
    mem_restart_mb          INTEGER,                              -- NULL = desligado (PrivateUsage / RssAnon)

    created_at              INTEGER NOT NULL,
    updated_at              INTEGER NOT NULL
);

-- Campos do serverDZ.cfg (gerado a partir desta tabela)
CREATE TABLE instance_server_cfg (
    instance_id             TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
    hostname                TEXT NOT NULL,
    password_enc            TEXT,                                 -- NULL = servidor sem senha
    admin_password_enc      TEXT NOT NULL,
    password_ver            INTEGER NOT NULL DEFAULT 0,           -- §4.8: 0 = nunca definida
    admin_password_ver      INTEGER NOT NULL DEFAULT 1,
    max_players             INTEGER NOT NULL DEFAULT 60,
    instance_id_cfg         INTEGER NOT NULL DEFAULT 1,           -- instanceId -> storage_<n>
    verify_signatures       INTEGER NOT NULL DEFAULT 2,
    disable_3rd_person      INTEGER NOT NULL DEFAULT 0,
    disable_crosshair       INTEGER NOT NULL DEFAULT 0,
    server_time             TEXT NOT NULL DEFAULT 'SystemTime',
    server_time_accel       REAL NOT NULL DEFAULT 1,
    server_night_accel      REAL NOT NULL DEFAULT 1,
    extra_json              TEXT NOT NULL DEFAULT '{}'            -- Demais chaves, renderizadas literalmente
);
-- Chaves gerenciadas que NÃO podem aparecer em extra_json (comparação case-insensitive):
--   steamQueryPort, instanceId, maxPlayers, hostname, password, passwordAdmin, verifySignatures,
--   disable3rdPerson, disableCrosshair, serverTime, serverTimeAcceleration, serverNightTimeAcceleration
-- Blocos proibidos: "class Missions" (o gerador internal/gamecfg emite o único bloco
--   class Missions { class DayZ { template = "<mission_folder>"; }; };)
-- extra_json só aceita pares chave -> escalar (string, número, booleano); nunca classes/blocos.

-- ============================================================
-- Mods e depósito versionado
-- ============================================================
CREATE TABLE mods (
    workshop_id             TEXT PRIMARY KEY,                     -- '1559212036' ou 'local_<slug>'
    name                    TEXT NOT NULL,
    source                  TEXT NOT NULL DEFAULT 'steam' CHECK (source IN ('steam','local')),
    local_source_path       TEXT,                                 -- origem do último import (local)
    remote_updated_at       INTEGER NOT NULL DEFAULT 0,           -- time_updated da Steam * 1000 (epoch ms)
    remote_status           TEXT NOT NULL DEFAULT 'ok'
                            CHECK (remote_status IN ('ok','removed','private','error')),
    last_checked_at         INTEGER,
    CHECK (source = 'steam' OR local_source_path IS NOT NULL),
    CHECK ((source = 'local') = (workshop_id LIKE 'local\_%' ESCAPE '\'))
);

CREATE TABLE mod_versions (
    workshop_id             TEXT NOT NULL REFERENCES mods(workshop_id) ON DELETE RESTRICT,
    version                 TEXT NOT NULL,                        -- timeupdated do .acf (steam) | 'sha256-<hex>' (local)
    path                    TEXT NOT NULL UNIQUE,
    size_bytes              INTEGER NOT NULL,
    content_hash            TEXT NOT NULL,
    bikeys_json             TEXT NOT NULL DEFAULT '[]',           -- [{"file":"cf.bikey","sha256":"..."}]
    status                  TEXT NOT NULL DEFAULT 'ready' CHECK (status IN ('ready','gc_pending')),
    installed_at            INTEGER NOT NULL,
    PRIMARY KEY (workshop_id, version)
);

CREATE TABLE instance_mods (
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    workshop_id             TEXT NOT NULL REFERENCES mods(workshop_id) ON DELETE RESTRICT,
    mod_type                TEXT NOT NULL CHECK (mod_type IN ('mod','servermod')),
    load_order              INTEGER NOT NULL,
    enabled                 INTEGER NOT NULL DEFAULT 1,
    copy_keys               INTEGER NOT NULL,                     -- padrão da aplicação: 1 p/ mod, 0 p/ servermod
    auto_update             INTEGER NOT NULL DEFAULT 1,
    active_version          TEXT,                                 -- NULL até o primeiro download concluir
    pinned_version          TEXT,
    PRIMARY KEY (instance_id, workshop_id),
    UNIQUE (instance_id, mod_type, load_order),
    FOREIGN KEY (workshop_id, active_version) REFERENCES mod_versions(workshop_id, version),
    FOREIGN KEY (workshop_id, pinned_version) REFERENCES mod_versions(workshop_id, version)
);

-- ============================================================
-- Jobs (fila do SteamCMD + operações por instância)
-- ============================================================
CREATE TABLE jobs (
    seq                     INTEGER PRIMARY KEY AUTOINCREMENT,    -- ordem FIFO
    id                      TEXT NOT NULL UNIQUE,                 -- ULID exposto na API/CLI
    queue                   TEXT NOT NULL CHECK (queue IN ('steamcmd','instance')),
    instance_id             TEXT REFERENCES instances(id) ON DELETE SET NULL,
    job_type                TEXT NOT NULL CHECK (job_type IN (
                                'deploy','update_server','download_mod',             -- steamcmd
                                'apply_update','start','stop','restart',
                                'backup','restore','wipe','wipe_undo','cleanup',
                                'content_publish')),                                 -- instance
    status                  TEXT NOT NULL DEFAULT 'queued'
                            CHECK (status IN ('queued','running','completed','failed','cancelled')),
    priority                INTEGER NOT NULL DEFAULT 0 CHECK (priority IN (0, 1)),  -- 1 = bloqueia instância parada (§3.3)
    attempt                 INTEGER NOT NULL DEFAULT 0,
    progress_pct            INTEGER,
    payload_json            TEXT NOT NULL DEFAULT '{}',           -- inclui depends_on: [job_id]
    error_message           TEXT,
    requested_by            TEXT NOT NULL,                        -- actor_id ou 'system'
    created_at              INTEGER NOT NULL,
    started_at              INTEGER,
    finished_at             INTEGER,
    CHECK (
      (queue = 'steamcmd' AND job_type IN ('deploy','update_server','download_mod'))
      OR
      (queue = 'instance' AND job_type IN ('apply_update','start','stop','restart','backup','restore','wipe','wipe_undo','cleanup','content_publish')
       -- instance_id só pode ser NULL em jobs terminais (instância excluída depois: ON DELETE SET NULL)
       AND (instance_id IS NOT NULL OR status IN ('completed','failed','cancelled')))
    )
);
CREATE INDEX idx_jobs_queue ON jobs (queue, status, priority DESC, seq);
CREATE INDEX idx_jobs_instance ON jobs (instance_id, status, seq);

-- ============================================================
-- Backups
-- ============================================================
CREATE TABLE backups (
    id                      TEXT PRIMARY KEY,                     -- ULID
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    kind                    TEXT NOT NULL CHECK (kind IN ('pre_update','pre_restore','manual','scheduled')),
    consistency             TEXT NOT NULL CHECK (consistency IN ('consistent','best_effort')),
    label                   TEXT,
    path                    TEXT NOT NULL UNIQUE,
    size_bytes              INTEGER NOT NULL,
    sha256                  TEXT NOT NULL,
    manifest_json           TEXT NOT NULL,                        -- build, versões de mods, arquivos
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL
);

-- ============================================================
-- Wipes reversíveis (§5.8)
-- ============================================================
CREATE TABLE wipes (
    id                      TEXT PRIMARY KEY,                     -- ULID
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    mode                    TEXT NOT NULL CHECK (mode IN ('full','world')),
    storage_rel_path        TEXT NOT NULL,                        -- ex: 'server/mpmissions/ord.chernarusplus/storage_1'
    path                    TEXT NOT NULL UNIQUE,                 -- <root>/wipes/<timestamp>/
    size_bytes              INTEGER NOT NULL,
    boots_after             INTEGER NOT NULL DEFAULT 0,           -- > 0 bloqueia o wipe-undo
    undone_at               INTEGER,                              -- NOT NULL bloqueia novo wipe-undo
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL
);

-- ============================================================
-- Histórico de configuração (§4.8)
-- ============================================================
CREATE TABLE config_revisions (
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    rev                     INTEGER NOT NULL,                     -- 1, 2, 3... por instância
    snapshot_json           TEXT NOT NULL,                        -- instances (campos de boot) + instance_server_cfg + instance_mods; SEM campos *_enc
    reason                  TEXT,
    restored_from_rev       INTEGER,
    created_by              TEXT NOT NULL,
    created_at              INTEGER NOT NULL,
    PRIMARY KEY (instance_id, rev)
);

-- ============================================================
-- Editor de Conteúdo [F3] (§13)
-- ============================================================
CREATE TABLE content_drafts (
    instance_id             TEXT PRIMARY KEY REFERENCES instances(id) ON DELETE CASCADE,
    draft_rev               INTEGER NOT NULL DEFAULT 0,           -- concorrência otimista
    status                  TEXT NOT NULL DEFAULT 'editing'
                            CHECK (status IN ('editing','pending_publish','conflict')),
    validation_json         TEXT,                                 -- último resultado do validador
    enable_gameplay_file    INTEGER NOT NULL DEFAULT 0,           -- 1 -> ativa enableCfgGameplayFile=1 na publicação
    updated_by              TEXT,
    updated_at              INTEGER NOT NULL
);

CREATE TABLE content_draft_files (
    instance_id             TEXT NOT NULL REFERENCES content_drafts(instance_id) ON DELETE CASCADE,
    rel_path                TEXT NOT NULL,                        -- relativo à pasta da missão; validado (§13.3)
    base_sha256             TEXT,                                 -- NULL = arquivo novo
    new_content             BLOB,                                 -- NULL = remoção do arquivo
    updated_by              TEXT NOT NULL,
    updated_at              INTEGER NOT NULL,
    PRIMARY KEY (instance_id, rel_path)
);

CREATE TABLE content_revisions (
    id                      TEXT PRIMARY KEY,                     -- ULID da revisão do arquivo
    batch_id                TEXT NOT NULL,                        -- ULID compartilhado por todos os arquivos da mesma publicação
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    rel_path                TEXT NOT NULL,
    content_encoding        TEXT NOT NULL DEFAULT 'gzip' CHECK (content_encoding IN ('gzip','identity')),
    previous_content        BLOB,                                 -- conteúdo antes da publicação (comprimido gzip; NULL = não existia)
    published_sha256        TEXT,                                 -- hash do conteúdo não-comprimido após a publicação (NULL = removido)
    published_by            TEXT NOT NULL,
    published_at            INTEGER NOT NULL
);
CREATE INDEX idx_content_revisions ON content_revisions (instance_id, rel_path, published_at);
CREATE INDEX idx_content_revisions_batch ON content_revisions (instance_id, batch_id);

-- Diário de publicação (§13.3): gravado ANTES de qualquer arquivo real mudar
CREATE TABLE content_batches (
    batch_id                TEXT PRIMARY KEY,                     -- ULID; content_revisions.batch_id aponta para cá
    instance_id             TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    status                  TEXT NOT NULL DEFAULT 'applying'
                            CHECK (status IN ('applying','applied','rolled_back')),
    trigger                 TEXT NOT NULL CHECK (trigger IN ('manual','restart','boot')),
    file_count              INTEGER NOT NULL,
    published_by            TEXT NOT NULL,
    created_at              INTEGER NOT NULL,
    finished_at             INTEGER
);
CREATE INDEX idx_content_batches_status ON content_batches (status);

-- ============================================================
-- Identidade e acesso [F2]
-- ============================================================
CREATE TABLE users (
    id                      TEXT PRIMARY KEY,
    username                TEXT NOT NULL UNIQUE,
    password_hash           TEXT NOT NULL,                        -- Argon2id (PHC string)
    totp_secret_enc         TEXT,
    disabled                INTEGER NOT NULL DEFAULT 0,
    created_at              INTEGER NOT NULL,
    last_login_at           INTEGER
);

CREATE TABLE role_bindings (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id                 TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    instance_id             TEXT REFERENCES instances(id) ON DELETE CASCADE,   -- NULL = global
    role                    TEXT NOT NULL CHECK (role IN ('owner','admin','moderator','viewer'))
);
CREATE UNIQUE INDEX idx_role_bindings_scope ON role_bindings (user_id, IFNULL(instance_id, '*'));

CREATE TABLE api_keys (
    id                      TEXT PRIMARY KEY,
    name                    TEXT NOT NULL,
    key_prefix              TEXT NOT NULL UNIQUE,                 -- parte visível de ord_sk_<prefix>_...
    key_hash                TEXT NOT NULL,                        -- SHA-256 do segredo
    role                    TEXT NOT NULL CHECK (role IN ('admin','moderator','viewer')),
    instance_id             TEXT REFERENCES instances(id) ON DELETE CASCADE,   -- NULL = global
    created_by              TEXT NOT NULL REFERENCES users(id),
    created_at              INTEGER NOT NULL,
    expires_at              INTEGER,
    revoked_at              INTEGER,
    last_used_at            INTEGER
);

CREATE TABLE refresh_tokens (
    id                      TEXT PRIMARY KEY,
    family_id               TEXT NOT NULL,                        -- reuso detectado -> revoga a família
    user_id                 TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash              TEXT NOT NULL UNIQUE,
    created_at              INTEGER NOT NULL,
    expires_at              INTEGER NOT NULL,
    revoked_at              INTEGER,
    replaced_by             TEXT
);

-- ============================================================
-- Auditoria append-only com cadeia de hash
-- ============================================================
CREATE TABLE audit_logs (
    id                      INTEGER PRIMARY KEY AUTOINCREMENT,
    created_at              INTEGER NOT NULL,
    actor_type              TEXT NOT NULL CHECK (actor_type IN ('user','api_key','local_cli','system')),
    actor_id                TEXT NOT NULL,
    actor_ip                TEXT NOT NULL,                        -- 'local' para pipe/socket
    instance_id             TEXT,                                 -- sem FK: o log sobrevive à exclusão da instância
    action                  TEXT NOT NULL,                        -- ex: 'instance.restart', 'mod.reorder', 'rcon.send'
    result                  TEXT NOT NULL CHECK (result IN ('success','failure','denied')),
    metadata_json           TEXT NOT NULL DEFAULT '{}',           -- NUNCA contém segredos
    prev_hash               TEXT NOT NULL,                        -- hash da linha anterior ('0'*64 na primeira)
    hash                    TEXT NOT NULL                         -- SHA-256(prev_hash || JSON canônico dos campos)
);

-- +goose StatementBegin
CREATE TRIGGER audit_logs_no_update BEFORE UPDATE ON audit_logs
BEGIN SELECT RAISE(ABORT, 'audit_logs is append-only'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER audit_logs_no_delete BEFORE DELETE ON audit_logs
BEGIN SELECT RAISE(ABORT, 'audit_logs is append-only'); END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS audit_logs_no_delete;
DROP TRIGGER IF EXISTS audit_logs_no_update;
DROP TABLE IF EXISTS audit_logs;
DROP TABLE IF EXISTS refresh_tokens;
DROP TABLE IF EXISTS api_keys;
DROP TABLE IF EXISTS role_bindings;
DROP TABLE IF EXISTS users;
DROP TABLE IF EXISTS content_batches;
DROP TABLE IF EXISTS content_revisions;
DROP TABLE IF EXISTS content_draft_files;
DROP TABLE IF EXISTS content_drafts;
DROP TABLE IF EXISTS config_revisions;
DROP TABLE IF EXISTS wipes;
DROP TABLE IF EXISTS backups;
DROP TABLE IF EXISTS jobs;
DROP TABLE IF EXISTS instance_mods;
DROP TABLE IF EXISTS mod_versions;
DROP TABLE IF EXISTS mods;
DROP TABLE IF EXISTS instance_server_cfg;
DROP TABLE IF EXISTS instances;
