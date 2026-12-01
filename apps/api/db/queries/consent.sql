-- name: LockConsentUser :exec
-- Serialises concurrent consent writes of one user inside a transaction.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(user_id)::text, 0));

-- name: ListConsentCurrent :many
SELECT purpose, decision, policy_version, updated_at
FROM consent_current
WHERE user_id = $1
ORDER BY purpose;

-- name: GetConsentCurrentDecision :one
-- Consent gate lookup by primary key (user_id, purpose).
SELECT decision FROM consent_current
WHERE user_id = $1 AND purpose = $2;

-- name: InsertConsentEvent :exec
INSERT INTO consent_event (consent_event_id, user_id, purpose, decision, source, policy_version)
VALUES ($1, $2, $3, $4, $5, $6);

-- name: UpsertConsentCurrent :exec
INSERT INTO consent_current (user_id, purpose, decision, consent_event_id, policy_version)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (user_id, purpose) DO UPDATE
SET decision         = EXCLUDED.decision,
    consent_event_id = EXCLUDED.consent_event_id,
    policy_version   = EXCLUDED.policy_version,
    updated_at       = now();
