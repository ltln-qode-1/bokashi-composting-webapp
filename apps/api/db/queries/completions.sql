-- Completion projection (BCW-97): events.rules -> learner_completions.

-- name: InsertLearnerCompletion :execrows
INSERT INTO learner_completions (user_id, kind, tutorial_id, step_id, completed_at, source_event_id)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT DO NOTHING;

-- name: EnsureGamUserTotals :exec
INSERT INTO gam_user_totals (user_id, updated_at)
VALUES ($1, now())
ON CONFLICT (user_id) DO NOTHING;
