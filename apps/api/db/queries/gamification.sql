-- Award writer (BCW-207).

-- name: InsertGamAward :one
INSERT INTO gam_awards (id, user_id, rule_id, rule_version_id, award_key, source_event_id, reward_snapshot, awarded_at, replay_run_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (user_id, rule_id, award_key) DO NOTHING
RETURNING id;

-- name: AddGamUserTotals :exec
INSERT INTO gam_user_totals (user_id, badges_earned, challenges_completed, current_streak_max, updated_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (user_id) DO UPDATE SET
  badges_earned        = gam_user_totals.badges_earned + EXCLUDED.badges_earned,
  challenges_completed = gam_user_totals.challenges_completed + EXCLUDED.challenges_completed,
  current_streak_max   = GREATEST(gam_user_totals.current_streak_max, EXCLUDED.current_streak_max),
  updated_at           = now();
