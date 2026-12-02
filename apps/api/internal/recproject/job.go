// Package recproject projects recommendation_shown, recommendation_clicked and
// tutorial completions into rec_impressions and rec_outcomes every five
// minutes. One run is a single transaction under a Postgres advisory lock; a
// watermark in rec_projection_watermark bounds the scan, and every insert is
// ON CONFLICT DO NOTHING, so a rerun or an overlapping scan changes nothing.
package recproject

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	defaultInterval = 5 * time.Minute
	// AttributionWindow is how long before a completion an impression can
	// still be credited with it.
	AttributionWindow = 14 * 24 * time.Hour
	// ClickHold is how long a click with no matching impression is kept
	// before it is dropped.
	ClickHold = 24 * time.Hour
	// scanOverlap re-reads the tail of the previous scan so an event stored a
	// little late is still seen; the inserts absorb the repeats.
	scanOverlap = 10 * time.Minute

	// lockKey is the advisory lock id of the projection job.
	lockKey int64 = 0x524543504a4354
)

// Pool is the subset of *pgxpool.Pool the job uses.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Job is the projection job.
type Job struct {
	Pool     Pool
	Log      *slog.Logger
	Interval time.Duration
	Now      func() time.Time
}

// Result counts the rows one run wrote.
type Result struct {
	Impressions int64
	Clicks      int64
	Completions int64
	Held        int64
	Dropped     int64
}

// ScanFrom is where a run starts reading, given the stored watermark (nil on
// the first run, which backfills the attribution window).
func ScanFrom(now time.Time, through *time.Time) time.Time {
	if through == nil {
		return now.Add(-AttributionWindow)
	}
	return through.Add(-scanOverlap)
}

// HoldCutoff is the instant before which a held click is dropped.
func HoldCutoff(now time.Time) time.Time { return now.Add(-ClickHold) }

// Every statement skips a user whose personalisation consent is withdrawn.
const (
	uuidShape = `'^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'`

	insertImpressions = `
INSERT INTO rec_impressions (impression_id, user_id, shown_at)
SELECT DISTINCT ON (si.impression_id) si.impression_id, e.user_id, e.event_ts
FROM event_store e
JOIN rec_slate_item si ON si.impression_id::text = lower(e.properties->>'recId') AND si.user_id = e.user_id
WHERE e.event_name = 'recommendation_shown' AND e.user_id IS NOT NULL
  AND e.event_ts >= $1 AND e.event_ts < $2
  AND e.properties->>'recId' ~* ` + uuidShape + `
  AND NOT EXISTS (SELECT 1 FROM consent_current c WHERE c.user_id = e.user_id
        AND c.purpose = 'personalization' AND c.decision = 'withdrawn')
ORDER BY si.impression_id, e.event_ts
ON CONFLICT DO NOTHING`

	// clickWindow reads the clicks stored in the scan window.
	clickWindow = `
SELECT e.event_id, (e.properties->>'recId')::uuid AS impression_id, e.user_id, e.event_ts AS occurred_at
FROM event_store e
WHERE e.event_name = 'recommendation_clicked' AND e.user_id IS NOT NULL
  AND e.event_ts >= $1 AND e.event_ts < $2
  AND e.properties->>'recId' ~* ` + uuidShape + `
  AND NOT EXISTS (SELECT 1 FROM consent_current c WHERE c.user_id = e.user_id
        AND c.purpose = 'personalization' AND c.decision = 'withdrawn')`

	// Clicks in the window plus the held ones become outcomes once their
	// impression is projected; the arm is the user's arm, or the slate's basis.
	insertClicks = `
INSERT INTO rec_outcomes (impression_id, user_id, outcome, occurred_at, arm)
SELECT DISTINCT ON (x.impression_id) x.impression_id, x.user_id, 'clicked', x.occurred_at,
       CASE WHEN COALESCE(a.arm, CASE WHEN s.basis = 'holdout' THEN 'holdout' END) = 'holdout'
            THEN 'holdout' ELSE 'treatment' END
FROM (` + clickWindow + `
      UNION ALL
      SELECT h.event_id, h.impression_id, h.user_id, h.occurred_at FROM rec_click_hold h
      WHERE NOT EXISTS (SELECT 1 FROM consent_current c WHERE c.user_id = h.user_id
        AND c.purpose = 'personalization' AND c.decision = 'withdrawn')) x
JOIN rec_impressions im ON im.impression_id = x.impression_id AND im.user_id = x.user_id
JOIN rec_slate_item si ON si.impression_id = im.impression_id
JOIN rec_slate s ON s.slate_id = si.slate_id
LEFT JOIN rec_arm a ON a.user_id = x.user_id
ORDER BY x.impression_id, x.occurred_at
ON CONFLICT DO NOTHING`

	holdClicks = `
INSERT INTO rec_click_hold (event_id, impression_id, user_id, occurred_at, held_at)
SELECT x.event_id, x.impression_id, x.user_id, x.occurred_at, $3::timestamptz
FROM (` + clickWindow + `) x
WHERE NOT EXISTS (SELECT 1 FROM rec_impressions im WHERE im.impression_id = x.impression_id)
ON CONFLICT DO NOTHING`

	// Expired holds are dropped; holds whose impression now exists have just
	// been turned into outcomes by insertClicks and are released too.
	dropExpired = `
DELETE FROM rec_click_hold h
WHERE h.held_at < $1
  AND NOT EXISTS (SELECT 1 FROM rec_impressions im WHERE im.impression_id = h.impression_id)`

	releaseResolved = `
DELETE FROM rec_click_hold h
WHERE EXISTS (SELECT 1 FROM rec_impressions im WHERE im.impression_id = h.impression_id)`

	// A completion credits the earliest impression of the same tutorial shown
	// in the AttributionWindow before it; the unique key keeps it to once per
	// impression.
	insertCompletions = `
INSERT INTO rec_outcomes (impression_id, user_id, outcome, occurred_at, arm)
SELECT DISTINCT ON (lc.user_id, lc.tutorial_id)
       im.impression_id, lc.user_id, 'completed', lc.completed_at,
       CASE WHEN COALESCE(a.arm, CASE WHEN s.basis = 'holdout' THEN 'holdout' END) = 'holdout'
            THEN 'holdout' ELSE 'treatment' END
FROM learner_completions lc
JOIN rec_slate_item si ON si.user_id = lc.user_id AND si.content_type = 'tutorial'
                      AND si.content_id = lc.tutorial_id
JOIN rec_impressions im ON im.impression_id = si.impression_id
JOIN rec_slate s ON s.slate_id = si.slate_id
LEFT JOIN rec_arm a ON a.user_id = lc.user_id
WHERE lc.kind = 'tutorial_completed'
  AND lc.completed_at >= $1 AND lc.completed_at < $2
  AND im.shown_at <= lc.completed_at AND im.shown_at >= lc.completed_at - $3::int * interval '1 day'
  AND NOT EXISTS (SELECT 1 FROM consent_current c WHERE c.user_id = lc.user_id
        AND c.purpose = 'personalization' AND c.decision = 'withdrawn')
ORDER BY lc.user_id, lc.tutorial_id, im.shown_at, im.impression_id
ON CONFLICT DO NOTHING`
)

// RunOnce projects everything stored since the watermark. It returns a zero
// Result when another instance holds the lock.
func (j *Job) RunOnce(ctx context.Context) (Result, error) {
	now := time.Now()
	if j.Now != nil {
		now = j.Now()
	}
	now = now.UTC()
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, lockKey).Scan(&locked); err != nil || !locked {
		return Result{}, err
	}

	var through *time.Time
	var cur time.Time
	err = tx.QueryRow(ctx, `SELECT processed_through FROM rec_projection_watermark`).Scan(&cur)
	if err == nil {
		through = &cur
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return Result{}, err
	}
	from := ScanFrom(now, through)

	var res Result
	steps := []struct {
		sql  string
		args []any
		into *int64
	}{
		{insertImpressions, []any{from, now}, &res.Impressions},
		{insertClicks, []any{from, now}, &res.Clicks},
		{holdClicks, []any{from, now, now}, &res.Held},
		{dropExpired, []any{HoldCutoff(now)}, &res.Dropped},
		{releaseResolved, nil, nil},
		{insertCompletions, []any{from, now, int(AttributionWindow/(24*time.Hour))}, &res.Completions},
	}
	for _, s := range steps {
		tag, err := tx.Exec(ctx, s.sql, s.args...)
		if err != nil {
			return Result{}, err
		}
		if s.into != nil {
			*s.into = tag.RowsAffected()
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO rec_projection_watermark (processed_through) VALUES ($1)
		ON CONFLICT (singleton) DO UPDATE
		SET processed_through = GREATEST(rec_projection_watermark.processed_through, EXCLUDED.processed_through)`, now); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return res, nil
}

// Run calls RunOnce every Interval until ctx ends.
func (j *Job) Run(ctx context.Context) {
	log := j.Log
	if log == nil {
		log = slog.Default()
	}
	iv := j.Interval
	if iv <= 0 {
		iv = defaultInterval
	}
	tick := func() {
		res, err := j.RunOnce(ctx)
		switch {
		case errors.Is(err, context.Canceled):
		case err != nil:
			log.ErrorContext(ctx, "recommendation outcome projection", "err", err)
		case res != (Result{}):
			log.InfoContext(ctx, "recommendation outcomes projected",
				"impressions", res.Impressions, "clicks", res.Clicks, "completions", res.Completions,
				"held", res.Held, "dropped", res.Dropped)
		}
	}
	tick()
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}
