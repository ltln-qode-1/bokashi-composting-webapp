package bundle

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Querier is the subset of *pgxpool.Pool PgSource uses.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PgSource reads bundles from config_versions (BCW-245).
type PgSource struct {
	DB Querier
}

const liveSQL = `SELECT version_no, body FROM config_versions
WHERE config_key = $1 AND state = 'live'`

// A version that was ever live has live_from set; the newest of them is the
// last activated one, whether it is still live or already archived.
const lastActivatedSQL = `SELECT version_no, body FROM config_versions
WHERE config_key = $1 AND live_from IS NOT NULL
ORDER BY live_from DESC, version_no DESC LIMIT 1`

func (s *PgSource) one(ctx context.Context, sql string) (Bundle, error) {
	var (
		no   int
		body []byte
	)
	if err := s.DB.QueryRow(ctx, sql, ConfigKey).Scan(&no, &body); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Bundle{}, ErrNotFound
		}
		return Bundle{}, err
	}
	return Parse(no, body)
}

func (s *PgSource) Live(ctx context.Context) (Bundle, error) { return s.one(ctx, liveSQL) }

func (s *PgSource) LastActivated(ctx context.Context) (Bundle, error) {
	return s.one(ctx, lastActivatedSQL)
}
