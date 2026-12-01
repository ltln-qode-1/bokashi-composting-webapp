-- Completion projection (BCW-97): events.rules -> learner_completions.

-- name: InsertLearnerCompletion :execrows
INSERT INTO learner_completions (user_id, kind, tutorial_id, step_id, completed_at, source_event_id)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING;

-- name: EnsureGamUserTotals :exec
INSERT INTO gam_user_totals (user_id, updated_at)
VALUES ($1, now())
ON CONFLICT (user_id) DO NOTHING;

-- Completion exclusion read (BCW-240): reads the projection only, never event_store.

-- name: ListLearnerCompletions :many
SELECT kind, tutorial_id, step_id
FROM learner_completions
WHERE user_id = $1
ORDER BY completed_at, tutorial_id, step_id;
