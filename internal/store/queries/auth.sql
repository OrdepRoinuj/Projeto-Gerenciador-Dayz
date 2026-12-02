-- name: CountUsers :one
SELECT COUNT(*) FROM users;

-- name: InsertUser :exec
INSERT INTO users (id, username, password_hash, totp_secret_enc, created_at) VALUES (?, ?, ?, ?, ?);

-- name: GetUserByName :one
SELECT * FROM users WHERE username = ?;

-- name: GetUser :one
SELECT * FROM users WHERE id = ?;

-- name: ListUsers :many
SELECT * FROM users ORDER BY username;

-- name: SetUserPassword :exec
UPDATE users SET password_hash = ? WHERE id = ?;

-- name: SetUserTOTP :exec
UPDATE users SET totp_secret_enc = ?, totp_last_step = 0 WHERE id = ?;

-- name: SetUserDisabled :exec
UPDATE users SET disabled = ? WHERE id = ?;

-- name: TouchLogin :exec
UPDATE users SET last_login_at = ? WHERE id = ?;

-- name: AdvanceTOTPStep :execrows
-- So avanca se o passo for novo: o mesmo codigo nao e aceito duas vezes.
UPDATE users SET totp_last_step = sqlc.arg(step) WHERE id = sqlc.arg(id) AND totp_last_step < sqlc.arg(step);

-- name: ListRoleBindings :many
SELECT * FROM role_bindings WHERE user_id = ? ORDER BY instance_id;

-- name: UpsertRoleBinding :exec
INSERT INTO role_bindings (user_id, instance_id, role) VALUES (?, ?, ?)
ON CONFLICT (user_id, IFNULL(instance_id, '*')) DO UPDATE SET role = excluded.role;

-- name: DeleteRoleBinding :execrows
DELETE FROM role_bindings WHERE user_id = sqlc.arg(user_id) AND IFNULL(instance_id, '*') = sqlc.arg(scope);

-- name: CountGlobalOwners :one
SELECT COUNT(*) FROM role_bindings rb JOIN users u ON u.id = rb.user_id
WHERE rb.instance_id IS NULL AND rb.role = 'owner' AND u.disabled = 0;

-- name: InsertAPIKey :exec
INSERT INTO api_keys (id, name, key_prefix, key_hash, role, instance_id, created_by, created_at, expires_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetAPIKeyByPrefix :one
SELECT * FROM api_keys WHERE key_prefix = ?;

-- name: ListAPIKeys :many
SELECT * FROM api_keys ORDER BY created_at DESC;

-- name: RevokeAPIKey :execrows
UPDATE api_keys SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL;

-- name: TouchAPIKey :exec
UPDATE api_keys SET last_used_at = ? WHERE id = ?;

-- name: InsertRefreshToken :exec
INSERT INTO refresh_tokens (id, family_id, user_id, token_hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?);

-- name: GetRefreshByHash :one
SELECT * FROM refresh_tokens WHERE token_hash = ?;

-- name: RotateRefreshToken :execrows
UPDATE refresh_tokens SET revoked_at = ?, replaced_by = ? WHERE id = ? AND revoked_at IS NULL;

-- name: RevokeRefreshFamily :exec
UPDATE refresh_tokens SET revoked_at = COALESCE(revoked_at, sqlc.arg(revoked_at)) WHERE family_id = sqlc.arg(family_id);

-- name: RevokeUserRefreshTokens :exec
UPDATE refresh_tokens SET revoked_at = COALESCE(revoked_at, sqlc.arg(revoked_at)) WHERE user_id = sqlc.arg(user_id);

-- name: RevokeAllRefreshTokens :execrows
UPDATE refresh_tokens SET revoked_at = sqlc.arg(revoked_at) WHERE revoked_at IS NULL;

-- name: PruneRefreshTokens :exec
DELETE FROM refresh_tokens WHERE expires_at < ?;