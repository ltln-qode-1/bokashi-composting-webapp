package streakclose

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Pool is the subset of *pgxpool.Pool the job and the outage store use.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
