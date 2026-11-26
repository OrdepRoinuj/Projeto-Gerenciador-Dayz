-- name: GetDraft :one
SELECT * FROM content_drafts WHERE instance_id = ?;

-- name: EnsureDraft :exec
INSERT INTO content_drafts (instance_id, updated_at) VALUES (?, ?) ON CONFLICT (instance_id) DO NOTHING;

-- name: BumpDraft :execrows
-- Concorrencia otimista: so avanca se ninguem gravou depois da leitura (spec 13.3).
UPDATE content_drafts SET draft_rev = draft_rev + 1, status = 'editing', validation_json = NULL,
    updated_by = sqlc.arg(updated_by), updated_at = sqlc.arg(updated_at)
WHERE instance_id = sqlc.arg(instance_id) AND draft_rev = sqlc.arg(draft_rev);

-- name: ListDraftFiles :many
SELECT rel_path, base_sha256, CAST(COALESCE(length(new_content), -1) AS INTEGER) AS size, updated_by, updated_at
FROM content_draft_files WHERE instance_id = ? ORDER BY rel_path;

-- name: GetDraftFile :one
SELECT * FROM content_draft_files WHERE instance_id = ? AND rel_path = ?;

-- name: UpsertDraftFile :exec
-- base_sha256 fica o da primeira gravacao: o hash do disco quando a edicao comecou.
INSERT INTO content_draft_files (instance_id, rel_path, base_sha256, new_content, updated_by, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (instance_id, rel_path) DO UPDATE SET new_content = excluded.new_content,
    updated_by = excluded.updated_by, updated_at = excluded.updated_at;

-- name: DeleteDraftFile :execrows
DELETE FROM content_draft_files WHERE instance_id = ? AND rel_path = ?;

-- name: CountDraftFiles :one
SELECT COUNT(*) FROM content_draft_files WHERE instance_id = ?;

-- name: DeleteDraft :exec
DELETE FROM content_drafts WHERE instance_id = ?;