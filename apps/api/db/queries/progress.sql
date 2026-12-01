-- name: IsUserDisabled :one
-- Disabled users keep read access but cannot write progress or check in.
SELECT (status = 'disabled')::bool AS disabled FROM users WHERE id = $1;

-- name: ListProgress :many
SELECT item, substeps_done, completed_at
FROM user_progress
WHERE user_id = $1
ORDER BY item;

-- name: UpsertProgress :one
-- Monotonic and idempotent: substeps_done only ever grows, and completed_at is
-- stamped once, the first time the caller says the item is complete.
INSERT INTO user_progress (user_id, item, substeps_done, completed_at)
VALUES ($1, $2, $3, CASE WHEN sqlc.arg(completed)::bool THEN now() END)
ON CONFLICT (user_id, item) DO UPDATE
SET substeps_done = GREATEST(user_progress.substeps_done, EXCLUDED.substeps_done),
    completed_at  = COALESCE(user_progress.completed_at, EXCLUDED.completed_at)
RETURNING item, substeps_done, completed_at;

-- name: InsertCheckin :execrows
-- Zero rows affected means the user already checked in for that day.
INSERT INTO user_checkins (user_id, day)
VALUES ($1, $2)
ON CONFLICT (user_id, day) DO NOTHING;

-- name: ListCheckinDays :many
SELECT day FROM user_checkins
WHERE user_id = $1
ORDER BY day DESC;

-- name: InsertBadge :execrows
-- Zero rows affected means the badge was already earned.
INSERT INTO user_badges (user_id, badge)
VALUES ($1, $2)
ON CONFLICT (user_id, badge) DO NOTHING;

-- name: ListBadges :many
SELECT badge, earned_at FROM user_badges
WHERE user_id = $1
ORDER BY earned_at, badge;
