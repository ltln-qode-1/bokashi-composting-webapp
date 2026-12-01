// Package segmentdaily computes the daily engagement segment of each learner
// who has granted the segmentation consent purpose. It runs in process once a
// day (03:30 UTC by default, after the 03:00 funnel rollup), under a Postgres
// advisory lock, with no retries: a failed run is recorded in rollup_run and
// the next day's run tries again. Membership is an idempotent upsert keyed by
// (user_id, segment_rule_version), and rows of learners who no longer hold
// consent are deleted in the same transaction.
package segmentdaily

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/streak"
)

const (
	// JobName is the rollup_run.job_name of this job.
	JobName = "segment-daily"
	// Purpose is the consent purpose that gates segment membership. The
	// consent_current check constraint has no separate segmentation purpose,
	// so analytics is the grant that covers it.
	Purpose = "analytics"

	// lockKey is the advisory lock id of the segment-daily job.
	lockKey int64 = 0x5345474d44414c
	// lookbackDays bounds the event_store scan; it must exceed AtRiskMaxDays.
	lookbackDays = 120
)

// Pool is the subset of *pgxpool.Pool the job uses.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Job computes the daily segments.
type Job struct {
	Pool Pool
	Log  *slog.Logger
	// Hour and Minute are the UTC time of day a run starts.
	Hour, Minute int
	Now          func() time.Time
}

// Result is what one run did.
type Result struct {
	// Skipped is true when another instance held the lock.
	Skipped bool
	// Written is how many segment rows were inserted or changed.
	Written int
	// Deleted is how many rows of learners without consent were removed.
	Deleted int
}

func (j *Job) now() time.Time {
	if j.Now != nil {
		return j.Now().UTC()
	}
	return time.Now().UTC()
}

// RunOnce computes the segments for the UTC day of now. Activity is read up to
// the start of that day, so a second run for the same day sees the same inputs
// and changes nothing.
func (j *Job) RunOnce(ctx context.Context) (Result, error) {
	now := j.now()
	runDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	res, err := j.compute(ctx, runDay)
	if err != nil {
		_, _ = j.Pool.Exec(ctx, `INSERT INTO rollup_run (job_name, run_day_utc, status, finished_at, error)
			VALUES ($1, $2, 'failed', now(), $3)
			ON CONFLICT (job_name, run_day_utc) DO UPDATE
			SET status = 'failed', started_at = now(), finished_at = now(), rows_written = NULL, error = EXCLUDED.error`,
			JobName, runDay, err.Error())
		return res, err
	}
	if res.Skipped {
		_, err = j.Pool.Exec(ctx, `INSERT INTO rollup_run (job_name, run_day_utc, status, finished_at)
			VALUES ($1, $2, 'skipped_locked', now())
			ON CONFLICT (job_name, run_day_utc) DO NOTHING`, JobName, runDay)
	}
	return res, err
}

func (j *Job) compute(ctx context.Context, runDay time.Time) (Result, error) {
	var res Result
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, lockKey).Scan(&locked); err != nil {
		return res, err
	}
	if !locked {
		res.Skipped = true
		return res, nil
	}

	users, err := stringColumn(ctx, tx, `SELECT user_id FROM consent_current
		WHERE purpose = $1 AND decision = $2 ORDER BY user_id`, Purpose, consent.Granted)
	if err != nil {
		return res, err
	}
	history, err := loadHistory(ctx, tx, users)
	if err != nil {
		return res, err
	}
	last, err := lastActivity(ctx, tx, users, runDay)
	if err != nil {
		return res, err
	}

	segments := make([]string, len(users))
	bases := make([]string, len(users))
	for i, u := range users {
		h := history[u]
		today, basis := streak.LocalDay(h, runDay)
		lastDay := ""
		if t, ok := last[u]; ok {
			lastDay, _ = streak.LocalDay(h, t)
		}
		segments[i], bases[i] = Classify(lastDay, today), basis
	}

	// IS DISTINCT FROM keeps a rerun from touching rows, so computed_at and
	// the affected-row count only move when something changed.
	tag, err := tx.Exec(ctx, `INSERT INTO user_engagement_segment
			(user_id, segment_rule_version, segment, day_basis, computed_day)
		SELECT u, $1, s, b, $2::date FROM unnest($3::text[], $4::text[], $5::text[]) AS t(u, s, b)
		ON CONFLICT (user_id, segment_rule_version) DO UPDATE
		SET segment = EXCLUDED.segment, day_basis = EXCLUDED.day_basis,
			computed_day = EXCLUDED.computed_day, computed_at = now()
		WHERE (user_engagement_segment.segment, user_engagement_segment.day_basis, user_engagement_segment.computed_day)
			IS DISTINCT FROM (EXCLUDED.segment, EXCLUDED.day_basis, EXCLUDED.computed_day)`,
		RuleVersion, runDay, users, segments, bases)
	if err != nil {
		return res, err
	}
	res.Written = int(tag.RowsAffected())

	tag, err = tx.Exec(ctx, `DELETE FROM user_engagement_segment s
		WHERE NOT EXISTS (SELECT 1 FROM consent_current c
			WHERE c.user_id = s.user_id AND c.purpose = $1 AND c.decision = $2)`,
		Purpose, consent.Granted)
	if err != nil {
		return res, err
	}
	res.Deleted = int(tag.RowsAffected())

	if _, err := tx.Exec(ctx, `INSERT INTO rollup_run (job_name, run_day_utc, status, finished_at, rows_written)
		VALUES ($1, $2, 'succeeded', now(), $3)
		ON CONFLICT (job_name, run_day_utc) DO UPDATE
		SET status = 'succeeded', started_at = now(), finished_at = now(),
			rows_written = EXCLUDED.rows_written, error = NULL`,
		JobName, runDay, res.Written+res.Deleted); err != nil {
		return res, err
	}
	return res, tx.Commit(ctx)
}

func stringColumn(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// loadHistory reads the zone history of every user in one query. A user with
// no rows gets the UTC fallback from streak.LocalDay.
func loadHistory(ctx context.Context, tx pgx.Tx, users []string) (map[string][]streak.ZoneChange, error) {
	rows, err := tx.Query(ctx, `SELECT account_id, effective_from::text, timezone
		FROM account_timezone_change WHERE account_id = ANY($1)`, users)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]streak.ZoneChange{}
	for rows.Next() {
		var id string
		var z streak.ZoneChange
		if err := rows.Scan(&id, &z.EffectiveFrom, &z.Timezone); err != nil {
			return nil, err
		}
		out[id] = append(out[id], z)
	}
	return out, rows.Err()
}

// lastActivity is each user's latest event instant before asOf within the
// lookback window.
func lastActivity(ctx context.Context, tx pgx.Tx, users []string, asOf time.Time) (map[string]time.Time, error) {
	rows, err := tx.Query(ctx, `SELECT user_id, max(event_ts) FROM event_store
		WHERE user_id = ANY($1) AND event_ts >= $2 AND event_ts < $3 GROUP BY user_id`,
		users, asOf.AddDate(0, 0, -lookbackDays), asOf)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var id string
		var t time.Time
		if err := rows.Scan(&id, &t); err != nil {
			return nil, err
		}
		out[id] = t
	}
	return out, rows.Err()
}

// NextRun is the first scheduled instant strictly after now.
func (j *Job) NextRun(now time.Time) time.Time {
	now = now.UTC()
	next := time.Date(now.Year(), now.Month(), now.Day(), j.Hour, j.Minute, 0, 0, time.UTC)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// Run waits for each scheduled time and calls RunOnce until ctx ends. A failed
// run is logged and not retried.
func (j *Job) Run(ctx context.Context) {
	log := j.Log
	if log == nil {
		log = slog.Default()
	}
	for {
		wait := time.NewTimer(time.Until(j.NextRun(j.now())))
		select {
		case <-ctx.Done():
			wait.Stop()
			return
		case <-wait.C:
		}
		res, err := j.RunOnce(ctx)
		if err != nil {
			log.ErrorContext(ctx, "segment daily", "err", err)
			continue
		}
		log.InfoContext(ctx, "segment daily", "skipped", res.Skipped, "written", res.Written, "deleted", res.Deleted)
	}
}
