-- Funnel earliest-match (BCW-147). The funnel steps are passed as parallel
-- arrays (step_names[i], step_targets[i] is step i; an empty target matches a
-- NULL feature_target). A user enters at the earliest step-0 event ever
-- recorded, which must fall in [window_start, window_end); a repeated step-0
-- event therefore counts the user once. Anonymous rows (user_id IS NULL) and
-- users without a granted analytics consent are dropped. Every later row is
-- limited to [entry, entry + horizon_days). Day bucketing and the strictly-after
-- chain are done in Go (internal/funnel) so the account timezone logic is shared
-- with internal/streak.

-- name: ListFunnelEvents :many
WITH steps AS (
  SELECT (s.ord - 1)::int AS step_index, s.name, s.target
  FROM unnest(sqlc.arg('step_names')::text[], sqlc.arg('step_targets')::text[])
    WITH ORDINALITY AS s(name, target, ord)
), entry AS (
  SELECT e.user_id, min(e.event_ts) AS entry_ts
  FROM event_store e
  JOIN steps s ON s.step_index = 0
    AND e.event_name = s.name
    AND COALESCE(e.feature_target, '') = s.target
  WHERE e.user_id IS NOT NULL
    AND e.event_ts < sqlc.arg('window_end')::timestamptz
    AND EXISTS (
      SELECT 1 FROM consent_current c
      WHERE c.user_id = e.user_id AND c.purpose = 'analytics' AND c.decision = 'granted'
    )
  GROUP BY e.user_id
  HAVING min(e.event_ts) >= sqlc.arg('window_start')::timestamptz
)
SELECT e.user_id, s.step_index, e.event_ts
FROM entry
JOIN event_store e ON e.user_id = entry.user_id
  AND e.event_ts >= entry.entry_ts
  AND e.event_ts < entry.entry_ts + make_interval(days => sqlc.arg('horizon_days')::int)
JOIN steps s ON e.event_name = s.name
  AND COALESCE(e.feature_target, '') = s.target
ORDER BY e.user_id, s.step_index, e.event_ts;

-- name: ListTimezoneChangesForUsers :many
SELECT account_id, to_char(effective_from, 'YYYY-MM-DD')::text AS effective_from, timezone
FROM account_timezone_change
WHERE account_id = ANY(sqlc.arg('user_ids')::text[])
ORDER BY account_id, effective_from;
