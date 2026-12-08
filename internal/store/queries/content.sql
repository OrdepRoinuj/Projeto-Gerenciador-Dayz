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
INSERT INTO content_draft_files (instance_id, rel_path, base_sha256, base_content, new_content, updated_by, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (instance_id, rel_path) DO UPDATE SET new_content = excluded.new_content,
    updated_by = excluded.updated_by, updated_at = excluded.updated_at;

-- name: DeleteDraftFile :execrows
DELETE FROM content_draft_files WHERE instance_id = ? AND rel_path = ?;

-- name: CountDraftFiles :one
SELECT COUNT(*) FROM content_draft_files WHERE instance_id = ?;

-- name: DeleteDraft :exec
DELETE FROM content_drafts WHERE instance_id = ?;
-- name: SetDraftStatus :exec
UPDATE content_drafts SET status = ?, validation_json = ?, updated_at = ? WHERE instance_id = ?;

-- name: SetDraftGameplay :exec
UPDATE content_drafts SET enable_gameplay_file = ? WHERE instance_id = ?;

-- name: ListDraftFilesFull :many
SELECT * FROM content_draft_files WHERE instance_id = ? ORDER BY rel_path;

-- name: InsertBatch :exec
INSERT INTO content_batches (batch_id, instance_id, status, trigger, file_count, published_by, created_at)
VALUES (?, ?, 'applying', ?, ?, ?, ?);

-- name: FinishBatch :exec
UPDATE content_batches SET status = ?, finished_at = ? WHERE batch_id = ?;

-- name: InsertRevision2 :exec
INSERT INTO content_revisions (id, batch_id, instance_id, rel_path, content_encoding, previous_content, published_sha256, published_by, published_at)
VALUES (?, ?, ?, ?, 'gzip', ?, ?, ?, ?);

-- name: ListApplyingBatches :many
SELECT * FROM content_batches WHERE status = 'applying' ORDER BY created_at;

-- name: CountApplyingBatchesForInstance :one
SELECT COUNT(*) FROM content_batches WHERE instance_id = ? AND status = 'applying';

-- name: ListBatchRevisions :many
SELECT * FROM content_revisions WHERE batch_id = ? ORDER BY rel_path;

-- name: GetRevision2 :one
SELECT * FROM content_revisions WHERE id = ? AND instance_id = ?;

-- name: GetBatch :one
SELECT * FROM content_batches WHERE batch_id = ? AND instance_id = ?;

-- name: ListContentHistory :many
SELECT r.id, r.batch_id, r.rel_path, r.published_sha256, r.published_by, r.published_at, b.status, b.trigger
FROM content_revisions r JOIN content_batches b ON b.batch_id = r.batch_id
WHERE r.instance_id = sqlc.arg(instance_id) AND (CAST(sqlc.arg(rel_path) AS TEXT) = '' OR r.rel_path = CAST(sqlc.arg(rel_path) AS TEXT))
ORDER BY r.published_at DESC, r.rel_path LIMIT 500;

-- name: ListAppliedBatchIDs :many
SELECT batch_id FROM content_batches WHERE instance_id = ? AND status = 'applied' ORDER BY created_at DESC, batch_id DESC;

-- name: ListOldRolledBack :many
SELECT batch_id FROM content_batches WHERE status = 'rolled_back' AND created_at < ?;

-- name: DeleteBatchRevisions :exec
DELETE FROM content_revisions WHERE batch_id = ?;

-- name: DeleteBatch :exec
DELETE FROM content_batches WHERE batch_id = ?;

-- name: ListValidatorPendingRules :many
SELECT * FROM validator_pending_rules
WHERE instance_id = ?
ORDER BY marked_at DESC, fingerprint ASC;

-- name: GetValidatorPendingRule :one
SELECT * FROM validator_pending_rules
WHERE instance_id = ? AND fingerprint = ?;

-- name: UpsertValidatorPendingRule :exec
INSERT INTO validator_pending_rules (instance_id, fingerprint, rule, file_path, item_key, reason, marked_by, marked_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (instance_id, fingerprint) DO UPDATE SET
    rule = excluded.rule,
    file_path = excluded.file_path,
    item_key = excluded.item_key,
    reason = excluded.reason,
    marked_by = excluded.marked_by,
    marked_at = excluded.marked_at;

-- name: DeleteValidatorPendingRule :execrows
DELETE FROM validator_pending_rules
WHERE instance_id = ? AND fingerprint = ?;
