-- name: InsertJob :one
INSERT INTO jobs (id, queue, instance_id, job_type, priority, payload_json, requested_by, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING seq;

-- name: NextQueuedJob :one
-- Ordem da fila (spec 3.3): urgentes primeiro, depois FIFO.
SELECT seq, id, queue, instance_id, job_type, status, priority, attempt, progress_pct, payload_json, error_message, requested_by, created_at, started_at, finished_at FROM jobs
WHERE queue = ? AND status = 'queued'
ORDER BY priority DESC, seq ASC
LIMIT 1;

-- name: ListQueuedJobs :many
-- Le os proximos jobs enfileirados em ordem de prioridade e FIFO para formacao de lote.
SELECT seq, id, queue, instance_id, job_type, status, priority, attempt, progress_pct, payload_json, error_message, requested_by, created_at, started_at, finished_at FROM jobs
WHERE queue = ? AND status = 'queued'
ORDER BY priority DESC, seq ASC
LIMIT ?;

-- name: StartJob :execrows
UPDATE jobs SET status = 'running', attempt = attempt + 1, started_at = ?
WHERE id = ? AND status = 'queued';

-- name: FinishJob :exec
UPDATE jobs SET status = ?, error_message = ?, finished_at = ? WHERE id = ?;

-- name: SetJobProgress :exec
UPDATE jobs SET progress_pct = ? WHERE id = ?;

-- name: GetJob :one
SELECT seq, id, queue, instance_id, job_type, status, priority, attempt, progress_pct, payload_json, error_message, requested_by, created_at, started_at, finished_at FROM jobs WHERE id = ?;

-- name: ListActiveJobs :many
SELECT seq, id, queue, instance_id, job_type, status, priority, attempt, progress_pct, payload_json, error_message, requested_by, created_at, started_at, finished_at FROM jobs WHERE status IN ('queued', 'running') ORDER BY queue, priority DESC, seq;

-- name: CancelQueuedJob :execrows
UPDATE jobs SET status = 'cancelled', finished_at = ? WHERE id = ? AND status = 'queued';

-- name: ListRecentJobs :many
SELECT seq, id, queue, instance_id, job_type, status, priority, attempt, progress_pct, payload_json, error_message, requested_by, created_at, started_at, finished_at
FROM jobs WHERE queue = ? ORDER BY seq DESC LIMIT ?;

-- name: ListFailedJobsSince :many
SELECT id, queue, instance_id, job_type, error_message, finished_at FROM jobs
WHERE status = 'failed' AND finished_at > ? ORDER BY finished_at, seq;

-- name: AuditHead :one
SELECT id, hash FROM audit_logs ORDER BY id DESC LIMIT 1;
