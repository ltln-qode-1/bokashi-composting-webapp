package contentbundle

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Job is one claimed rebuild.
type Job struct {
	ID          int64
	Locale      string
	Attempts    int
	MaxAttempts int
}

// Queue is the rebuild queue.
type Queue interface {
	// Enqueue asks for a rebuild of locale. It reports false when one is
	// already waiting: the waiting job will read the latest content anyway.
	Enqueue(ctx context.Context, locale string) (bool, error)
	// Claim takes the next due job, or returns ok=false when there is none.
	Claim(ctx context.Context, now time.Time) (job Job, ok bool, err error)
	Complete(ctx context.Context, id int64) error
	// Retry puts a failed job back to wait until runAfter.
	Retry(ctx context.Context, id int64, runAfter time.Time, cause string) error
	// Fail marks a job as out of retries.
	Fail(ctx context.Context, id int64, cause string) error
}

// PgQueue implements Queue on Postgres (content_bundle_job).
type PgQueue struct {
	DB *pgxpool.Pool
	// StaleAfter is how long a claimed job may run before another worker
	// takes it over (a crashed instance). Zero means five minutes.
	StaleAfter time.Duration
}

// Execer is the subset of *pgxpool.Pool (or pgx.Tx) EnqueueExec uses.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// EnqueueExec adds the pending rebuild row for locale on db. Pass a
// transaction to enqueue atomically with the change that needs the rebuild.
// It relies on the one-pending-job-per-locale unique index.
func EnqueueExec(ctx context.Context, db Execer, locale string) (bool, error) {
	tag, err := db.Exec(ctx,
		`INSERT INTO content_bundle_job (locale) VALUES ($1) ON CONFLICT (locale) WHERE status = 'pending' DO NOTHING`, locale)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (q PgQueue) Enqueue(ctx context.Context, locale string) (bool, error) {
	return EnqueueExec(ctx, q.DB, locale)
}

// Claim uses SKIP LOCKED so concurrent workers never take the same job. A
// running job older than StaleAfter counts as due again.
func (q PgQueue) Claim(ctx context.Context, now time.Time) (Job, bool, error) {
	stale := q.StaleAfter
	if stale <= 0 {
		stale = 5 * time.Minute
	}
	var j Job
	err := q.DB.QueryRow(ctx, `
UPDATE content_bundle_job SET status = 'running', attempts = attempts + 1, locked_at = $1, updated_at = $1
WHERE id = (
  SELECT id FROM content_bundle_job
  WHERE (status = 'pending' AND run_after <= $1) OR (status = 'running' AND locked_at <= $2)
  ORDER BY run_after, id LIMIT 1 FOR UPDATE SKIP LOCKED)
RETURNING id, locale, attempts, max_attempts`, now, now.Add(-stale)).Scan(&j.ID, &j.Locale, &j.Attempts, &j.MaxAttempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return Job{}, false, nil
	}
	return j, err == nil, err
}

func (q PgQueue) Complete(ctx context.Context, id int64) error {
	_, err := q.DB.Exec(ctx, `UPDATE content_bundle_job SET status = 'done', updated_at = now() WHERE id = $1`, id)
	return err
}

// Retry goes back to pending, unless another pending job for the locale
// exists already; that one covers this rebuild, so this job is closed.
func (q PgQueue) Retry(ctx context.Context, id int64, runAfter time.Time, cause string) error {
	_, err := q.DB.Exec(ctx, `
UPDATE content_bundle_job j SET last_error = $3, run_after = $2, locked_at = NULL, updated_at = now(),
  status = CASE WHEN EXISTS (SELECT 1 FROM content_bundle_job o WHERE o.locale = j.locale AND o.status = 'pending' AND o.id <> j.id)
                THEN 'done' ELSE 'pending' END
WHERE j.id = $1`, id, runAfter, cause)
	return err
}

func (q PgQueue) Fail(ctx context.Context, id int64, cause string) error {
	_, err := q.DB.Exec(ctx,
		`UPDATE content_bundle_job SET status = 'failed', last_error = $2, locked_at = NULL, updated_at = now() WHERE id = $1`, id, cause)
	return err
}
