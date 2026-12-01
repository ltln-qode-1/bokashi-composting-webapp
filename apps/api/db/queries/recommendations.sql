-- Recommendation slate cleanup (BCW-246).

-- name: DeleteRecSlatesForUser :execrows
-- Items cascade from rec_slate. Run in the same transaction as the consent
-- withdrawal or objection that made the slates unlawful.
DELETE FROM rec_slate WHERE user_id = $1;
