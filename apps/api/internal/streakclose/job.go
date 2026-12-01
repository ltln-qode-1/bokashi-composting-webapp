// Package streakclose closes streak days on an hourly in-process schedule and
// registers platform outage windows. A day D (UTC) closes once
// now >= firstInstant(D+1) + graceHours. Closing advances a single marker
// (gam_streak_close.closed_through) and enqueues an evaluation for each user
// with events that day, in one transaction under a Postgres advisory lock, so
// only one instance closes at a time and a second run changes nothing.
package streakclose

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const (
	defaultInterval = time.Hour
	// maxCatchUpDays bounds how many days one run closes after downtime.
	maxCatchUpDays = 31
	// lockKey is the advisory lock id of the streak-close job.
	lockKey int64 = 0x5354524b434c53

	dayLayout = "2006-01-02"
)

// Job closes streak days.
type Job struct {
	Pool     Pool
	Log      *slog.Logger
	Interval time.Duration
	// Location is the schedule zone (SCHEDULER_TZ); nil means UTC.
	Location *time.Location
	Now      func() time.Time
}

// LastClosableDay returns the latest day D with now >= firstInstant(D+1)+grace,
// in loc.
func LastClosableDay(now time.Time, grace time.Duration, loc *time.Location) time.Time {
	t := now.Add(-grace).In(loc)
	today := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
	return today.AddDate(0, 0, -1)
}

// RunOnce closes every closable day not yet closed. It returns the days it
// closed; none when another instance holds the lock or nothing is due.
func (j *Job) RunOnce(ctx context.Context) ([]string, error) {
	now := time.Now()
	if j.Now != nil {
		now = j.Now()
	}
	loc := j.Location
	if loc == nil {
		loc = time.UTC
	}
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, lockKey).Scan(&locked); err != nil || !locked {
		return nil, err
	}

	// The largest graceHours of any live published streak rule: a day stays
	// open that long, so no rule's grace window is cut short.
	var graceHours int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX((v.body->'streak'->>'graceHours')::int), 0)
		FROM gam_rules r JOIN gam_rule_versions v ON v.id = r.current_version_id
		WHERE r.kind = 'streak' AND r.deleted_at IS NULL AND v.status = 'published'`).Scan(&graceHours); err != nil {
		return nil, err
	}
	last := LastClosableDay(now, time.Duration(graceHours)*time.Hour, loc)

	var through *time.Time
	var cur time.Time
	err = tx.QueryRow(ctx, `SELECT closed_through FROM gam_streak_close`).Scan(&cur)
	if err == nil {
		through = &cur
	} else if !isNoRows(err) {
		return nil, err
	}

	// First run: start at the latest closable day rather than replaying
	// history; evaluation of earlier days belongs to replay.
	first := last
	if through != nil {
		first = time.Date(through.Year(), through.Month(), through.Day()+1, 0, 0, 0, 0, loc)
	}
	var closed []string
	for d := first; !d.After(last) && len(closed) < maxCatchUpDays; d = d.AddDate(0, 0, 1) {
		next := d.AddDate(0, 0, 1)
		if _, err := tx.Exec(ctx, `INSERT INTO gam_streak_eval_queue (user_id, day)
			SELECT DISTINCT user_id, $1::date FROM event_store
			WHERE event_ts >= $2 AND event_ts < $3 AND user_id IS NOT NULL
			ON CONFLICT DO NOTHING`, d.Format(dayLayout), d, next); err != nil {
			return nil, fmt.Errorf("enqueue %s: %w", d.Format(dayLayout), err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO gam_streak_close (closed_through) VALUES ($1::date)
			ON CONFLICT (singleton) DO UPDATE
			SET closed_through = GREATEST(gam_streak_close.closed_through, EXCLUDED.closed_through)`,
			d.Format(dayLayout)); err != nil {
			return nil, err
		}
		closed = append(closed, d.Format(dayLayout))
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return closed, nil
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
		days, err := j.RunOnce(ctx)
		if err != nil {
			log.ErrorContext(ctx, "streak close", "err", err)
			return
		}
		if len(days) > 0 {
			log.InfoContext(ctx, "streak days closed", "days", days)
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
