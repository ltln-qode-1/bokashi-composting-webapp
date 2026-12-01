-- name: UpsertUserByGoogleSub :one
-- Creates the user on first login; later logins refresh the profile fields.
-- is_admin and status are never touched here (admin API / `make admin`).
-- last_login_at is stamped for active users only; a disabled user's row is
-- returned unchanged so the caller can refuse the login.
INSERT INTO users (google_sub, email, name, avatar_url, last_login_at)
VALUES ($1, $2, $3, $4, now())
ON CONFLICT (google_sub) DO UPDATE
SET email = EXCLUDED.email,
    name = EXCLUDED.name,
    avatar_url = EXCLUDED.avatar_url,
    last_login_at = CASE WHEN users.status = 'active' THEN now() ELSE users.last_login_at END
RETURNING *;

-- name: CreateSession :exec
INSERT INTO sessions (id, user_id, expires_at)
VALUES ($1, $2, $3);

-- name: GetSessionUser :one
-- One primary-key lookup per request. is_admin is read live from users, so a
-- manual DB change applies on the next request without logging in again.
SELECT s.expires_at,
       u.id AS user_id,
       u.email,
       u.name,
       u.avatar_url,
       u.is_admin,
       u.status
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.id = $1;

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = $1;

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= now();
