-- Admin user management (BCW-4). There is deliberately no DELETE on users.

-- name: ListAdminUsers :many
-- Keyset pagination on (created_at, id), newest first; cursor_* NULL = first
-- page. q is a case-insensitive literal substring of name or email (strpos,
-- so "_" and "%" are not wildcards). status NULL = all.
SELECT u.id, u.name, u.email, u.avatar_url, u.is_admin, u.status,
       u.created_at, u.last_login_at,
       (SELECT count(*) FROM user_progress p WHERE p.user_id = u.id AND p.completed_at IS NOT NULL)::bigint AS completed_items
FROM users u
WHERE (sqlc.narg('q')::text IS NULL
       OR strpos(lower(u.email), lower(sqlc.narg('q')::text)) > 0
       OR strpos(lower(COALESCE(u.name, '')), lower(sqlc.narg('q')::text)) > 0)
  AND (sqlc.narg('status')::text IS NULL OR u.status = sqlc.narg('status')::text)
  AND (sqlc.narg('cursor_ts')::timestamptz IS NULL
       OR (u.created_at, u.id) < (sqlc.narg('cursor_ts')::timestamptz, sqlc.narg('cursor_id')::uuid))
ORDER BY u.created_at DESC, u.id DESC
LIMIT sqlc.arg('row_limit');

-- name: GetUserByID :one
SELECT id, google_sub, email, name, avatar_url, is_admin, created_at, status, disabled_at, last_login_at
FROM users
WHERE id = $1;

-- name: CountActiveAdmins :one
SELECT count(*)::bigint FROM users WHERE is_admin AND status = 'active';

-- name: UpdateUserAccess :one
-- Applies the optional is_admin / status change. The WHERE clause repeats the
-- last-active-admin guard so a concurrent request cannot slip past the
-- handler's check; no row back means the change was refused.
UPDATE users u
SET is_admin = COALESCE(sqlc.narg('is_admin')::boolean, u.is_admin),
    status = COALESCE(sqlc.narg('status')::text, u.status),
    disabled_at = CASE
      WHEN COALESCE(sqlc.narg('status')::text, u.status) = 'disabled'
        THEN COALESCE(u.disabled_at, now())
      ELSE NULL
    END
WHERE u.id = sqlc.arg('id')
  AND (
    NOT (u.is_admin AND u.status = 'active')
    OR (COALESCE(sqlc.narg('is_admin')::boolean, u.is_admin)
        AND COALESCE(sqlc.narg('status')::text, u.status) = 'active')
    OR EXISTS (SELECT 1 FROM users o WHERE o.id <> u.id AND o.is_admin AND o.status = 'active')
  )
RETURNING u.id, u.google_sub, u.email, u.name, u.avatar_url, u.is_admin, u.created_at, u.status, u.disabled_at, u.last_login_at;

-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = $1;
