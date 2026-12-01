// Package contentjobs runs the content-publish schedule in process: every
// minute it promotes due tutorial and FAQ versions and rebuilds the content
// bundle, under a Postgres advisory lock so one API instance runs at a time.
// A version that came due while the API was down is picked up by the first
// tick after the restart, because the due query is publish_at <= now.
package contentjobs

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	defaultInterval = time.Minute
	// runnerLockKey is the advisory lock id of the runner.
	runnerLockKey int64 = 0x434e544a4f4253
)

// Pool is the subset of *pgxpool.Pool the runner and watchdog use.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Publisher promotes the scheduled versions that are due.
type Publisher interface {
	PublishDue(ctx context.Context, now time.Time) (int, error)
}

// ScheduledRunner runs the jobs of content_schedule that are due.
type ScheduledRunner interface {
	RunDue(ctx context.Context, now time.Time) (int, error)
}

// Bundler rebuilds the delivery bundle once, after content may have changed.
type Bundler interface {
	RebuildOnce(ctx context.Context) error
}

// Runner is the in-process content job runner.
type Runner struct {
	Pool       Pool
	Publishers map[string]Publisher
	// Scheduled runs the publishContent jobs as their scheduling users.
	Scheduled ScheduledRunner
	Bundler    Bundler
	Log        *slog.Logger
	Interval   time.Duration
	Now        func() time.Time
}

func (r *Runner) logger() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// RunOnce runs every job once and returns how many versions were published.
// It does nothing when another instance holds the advisory lock.
func (r *Runner) RunOnce(ctx context.Context) (int, error) {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, runnerLockKey).Scan(&locked); err != nil || !locked {
		return 0, err
	}
	published := 0
	var errs []error
	for name, p := range r.Publishers {
		n, err := p.PublishDue(ctx, r.now())
		if err != nil {
			r.logger().ErrorContext(ctx, "content publish due", "kind", name, "err", err)
			errs = append(errs, err)
			continue
		}
		if n > 0 {
			r.logger().InfoContext(ctx, "content published", "kind", name, "count", n)
		}
		published += n
	}
	if r.Scheduled != nil {
		n, err := r.Scheduled.RunDue(ctx, r.now())
		if err != nil {
			r.logger().ErrorContext(ctx, "content scheduled jobs", "err", err)
			errs = append(errs, err)
		}
		published += n
	}
	if r.Bundler != nil {
		if err := r.Bundler.RebuildOnce(ctx); err != nil {
			r.logger().ErrorContext(ctx, "content bundle rebuild", "err", err)
			errs = append(errs, err)
		}
	}
	return published, errors.Join(errs...)
}

// Run ticks every Interval until ctx ends, starting at once so a job that
// fell due while the runner was stopped is not delayed by a full interval.
func (r *Runner) Run(ctx context.Context) {
	every := r.Interval
	if every <= 0 {
		every = defaultInterval
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if _, err := r.RunOnce(ctx); err != nil && ctx.Err() == nil {
			r.logger().ErrorContext(ctx, "content runner", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
