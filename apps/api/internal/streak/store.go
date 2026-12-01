package streak

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

// Querier is the subset of pgx used by the loaders (pool, conn or tx).
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LoadHistory reads an account's timezone history, oldest first.
func LoadHistory(ctx context.Context, q Querier, accountID string) ([]ZoneChange, error) {
	rows, err := q.Query(ctx, `SELECT to_char(effective_from, 'YYYY-MM-DD'), timezone
		FROM account_timezone_change WHERE account_id = $1 ORDER BY effective_from`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ZoneChange
	for rows.Next() {
		var z ZoneChange
		if err := rows.Scan(&z.EffectiveFrom, &z.Timezone); err != nil {
			return nil, err
		}
		out = append(out, z)
	}
	return out, rows.Err()
}

// LoadOutages reads platform outage windows overlapping [from, to).
func LoadOutages(ctx context.Context, q Querier, from, to time.Time) ([]gamification.Outage, error) {
	rows, err := q.Query(ctx, `SELECT starts_at, ends_at FROM gam_platform_outages
		WHERE starts_at < $2 AND ends_at > $1 ORDER BY starts_at`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gamification.Outage
	for rows.Next() {
		var o gamification.Outage
		if err := rows.Scan(&o.Start, &o.End); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}
