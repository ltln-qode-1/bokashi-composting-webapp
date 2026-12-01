-- name: EnqueueConsentJob :exec
-- Idempotent on dedup_key: a replayed enqueue leaves the first row alone.
INSERT INTO consent_side_effect_job (dedup_key, user_id)
VALUES ($1, $2)
ON CONFLICT (dedup_key) DO NOTHING;

-- name: TryLockConsentJobs :one
-- One worker at a time across instances; released when the transaction ends.
SELECT pg_try_advisory_xact_lock(hashtextextended('consent-side-effects', 0));

-- name: ListPendingConsentJobs :many
SELECT dedup_key, user_id
FROM consent_side_effect_job
WHERE status = 'pending'
ORDER BY created_at, dedup_key
LIMIT $1;

-- name: CompleteConsentJob :exec
UPDATE consent_side_effect_job
SET status = 'done', processed_at = now()
WHERE dedup_key = $1;

-- name: CancelPromotionalReminders :execrows
-- Every reminder category is a push promotion. A reminder already being sent
-- is left alone; the send path re-checks consent.
UPDATE pending_reminder
SET status = 'cancelled', cancel_reason = 'no_consent', updated_at = now()
WHERE user_id = $1 AND status IN ('pending', 'deferred');
