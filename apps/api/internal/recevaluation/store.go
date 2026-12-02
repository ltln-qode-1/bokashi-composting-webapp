package recevaluation

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// Pool is the read subset of *pgxpool.Pool the store uses.
type Pool interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// PgStore reads the recommendation tables. It only issues SELECTs.
type PgStore struct{ DB Pool }

// evaluateSQL counts impressions shown on the days from..to (inclusive, UTC)
// and, of those, the ones with a clicked and with a completed outcome. A user
// with no rec_arm row is reported as unassigned rather than dropped.
const evaluateSQL = `SELECT COALESCE(a.arm, 'unassigned') AS arm, sl.surface,
	count(*)::int AS impressions,
	(count(*) FILTER (WHERE EXISTS (SELECT 1 FROM rec_outcomes o
		WHERE o.impression_id = i.impression_id AND o.outcome = 'clicked')))::int AS clicks,
	(count(*) FILTER (WHERE EXISTS (SELECT 1 FROM rec_outcomes o
		WHERE o.impression_id = i.impression_id AND o.outcome = 'completed')))::int AS completions
FROM rec_impressions i
JOIN rec_slate_item si ON si.impression_id = i.impression_id
JOIN rec_slate sl ON sl.slate_id = si.slate_id
LEFT JOIN rec_arm a ON a.user_id = i.user_id
WHERE i.shown_at >= $1::date AT TIME ZONE 'UTC'
  AND i.shown_at < ($2::date + 1) AT TIME ZONE 'UTC'
  AND ($3 = '' OR sl.surface = $3)
GROUP BY 1, 2
ORDER BY 1, 2`

// Evaluate implements Store.
func (s PgStore) Evaluate(ctx context.Context, from, to, surface string) ([]Row, error) {
	rows, err := s.DB.Query(ctx, evaluateSQL, from, to, surface)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		if err := rows.Scan(&r.Arm, &r.Surface, &r.Impressions, &r.Clicks, &r.Completions); err != nil {
			return nil, err
		}
		out = append(out, Rates(r))
	}
	return out, rows.Err()
}
