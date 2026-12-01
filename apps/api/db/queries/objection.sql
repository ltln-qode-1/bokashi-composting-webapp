-- name: GetMarketingObjection :one
SELECT objected_at, suppressed_from
FROM marketing_objection
WHERE user_id = $1;

-- name: InsertMarketingObjection :execrows
-- A repeat insert changes nothing, so the first suppressed_from stands.
INSERT INTO marketing_objection (user_id, source, objected_at, suppressed_from)
VALUES ($1, $2, now(), now())
ON CONFLICT (user_id) DO NOTHING;

-- name: DeleteMarketingObjection :execrows
DELETE FROM marketing_objection WHERE user_id = $1;
