package funnelrollup

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/funnel"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

const (
	// JobName is the rollup_run.job_name of this job.
	JobName = "funnel-rollup"

	// DefaultWindowDays is how many cohort days a run recomputes.
	DefaultWindowDays = 14

	// lockKey is the advisory lock id of the funnel-rollup job.
	lockKey int64 = 0x46554e4e454c52
)

// Definition is one tutorial's funnel. Version fills definition_version and
// StepVersion step_version in funnel_step_daily; both are at least 1.
type Definition struct {
	TutorialID  string
	Version     int
	StepVersion int
	Steps       []funnel.Step
}

// DefaultDefinitions are the funnels the app ships: the three bin-setup steps.
// The step targets are the step_complete values of packages/contracts/events.json.
func DefaultDefinitions() []Definition {
	return []Definition{{
		TutorialID:  "bin-setup",
		Version:     1,
		StepVersion: 1,
		Steps: []funnel.Step{
			{EventName: "step_complete", FeatureTarget: "3D_Setup_Layer1"},
			{EventName: "step_complete", FeatureTarget: "3D_Setup_Layer2"},
			{EventName: "step_complete", FeatureTarget: "3D_Setup_Layer3"},
		},
	}}
}

// Job recomputes the funnel rollups.
type Job struct {
	Pool        *pgxpool.Pool
	Log         *slog.Logger
	Definitions []Definition
	// WindowDays is how many cohort days before the run day get recomputed;
	// zero means DefaultWindowDays.
	WindowDays int
	// Hour and Minute are the daily start time in UTC.
	Hour, Minute int
	Now          func() time.Time
}

func (j *Job) now() time.Time {
	if j.Now != nil {
		return j.Now().UTC()
	}
	return time.Now().UTC()
}

func (j *Job) window() int {
	if j.WindowDays > 0 {
		return j.WindowDays
	}
	return DefaultWindowDays
}

// NextRun returns the first scheduled start strictly after now.
func NextRun(now time.Time, hour, minute int) time.Time {
	n := now.UTC()
	next := time.Date(n.Year(), n.Month(), n.Day(), hour, minute, 0, 0, time.UTC)
	if !next.After(n) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// RunOnce recomputes the window [run day - WindowDays, run day - 1] for every
// definition and logs the run in rollup_run. It returns the rows written and
// whether it ran at all: false when another instance holds the lock, in which
// case nothing is written. A failing tutorial or day does not stop the rest;
// the run then ends failed with every error recorded.
func (j *Job) RunOnce(ctx context.Context) (rows int, ran bool, err error) {
	conn, err := j.Pool.Acquire(ctx)
	if err != nil {
		return 0, false, err
	}
	defer conn.Release()

	// The lock is session level because the run spans many transactions.
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&locked); err != nil || !locked {
		return 0, false, err
	}
	defer func() {
		// Background context: the run's own may be cancelled, and a lock left
		// on a pooled connection would outlive this run.
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock($1)`, lockKey)
	}()

	start := j.now()
	runDay := start.Format(dayLayout)
	if _, err := conn.Exec(ctx, `INSERT INTO rollup_run (job_name, run_day_utc, status, started_at)
		VALUES ($1, $2::date, 'running', now())
		ON CONFLICT (job_name, run_day_utc) DO UPDATE
		SET status = 'running', started_at = now(), finished_at = NULL, rows_written = NULL, error = NULL`,
		JobName, runDay); err != nil {
		return 0, true, fmt.Errorf("rollup_run start: %w", err)
	}

	days := Window(start, j.window())
	var errs []error
	for _, def := range j.Definitions {
		n, derr := j.rollup(ctx, def, days)
		rows += n
		if derr != nil {
			errs = append(errs, fmt.Errorf("%s: %w", def.TutorialID, derr))
		}
	}
	runErr := errors.Join(errs...)

	status, msg := "succeeded", (*string)(nil)
	if runErr != nil {
		s := runErr.Error()
		status, msg = "failed", &s
	}
	// Finish even if ctx was cancelled mid-run, so the row never stays 'running'.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if _, err := conn.Exec(fctx, `UPDATE rollup_run SET status = $3, finished_at = now(), rows_written = $4, error = $5
		WHERE job_name = $1 AND run_day_utc = $2::date`, JobName, runDay, status, rows, msg); err != nil {
		return rows, true, errors.Join(runErr, fmt.Errorf("rollup_run finish: %w", err))
	}
	return rows, true, runErr
}

// rollup recomputes one tutorial. Nothing is written when the compute fails;
// each day is its own transaction, so a failed day keeps its previous rows.
func (j *Job) rollup(ctx context.Context, def Definition, days []string) (int, error) {
	if len(days) == 0 {
		return 0, nil
	}
	counts, err := funnel.Compute(ctx, store.New(j.Pool), def.Steps, days[0], days[len(days)-1])
	if err != nil {
		return 0, fmt.Errorf("compute: %w", err)
	}
	counts = FillDays(counts, len(def.Steps), days)

	perDay := map[string][]funnel.StepCount{}
	for _, c := range counts {
		perDay[c.CohortDay] = append(perDay[c.CohortDay], c)
	}
	var errs []error
	written := 0
	for _, d := range days {
		n, err := j.writeDay(ctx, def, d, perDay[d])
		if err != nil {
			errs = append(errs, fmt.Errorf("day %s: %w", d, err))
			continue
		}
		written += n
	}
	return written, errors.Join(errs...)
}

func (j *Job) writeDay(ctx context.Context, def Definition, day string, steps []funnel.StepCount) (int, error) {
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	n := 0
	for _, s := range steps {
		if _, err := tx.Exec(ctx, `INSERT INTO funnel_step_daily
			(tutorial_id, definition_version, step_index, step_version, cohort_day, entered_users, completed_users, computed_at)
			VALUES ($1, $2, $3, $4, $5::date, $6, $7, now())
			ON CONFLICT (tutorial_id, definition_version, step_index, step_version, cohort_day)
			DO UPDATE SET entered_users = EXCLUDED.entered_users,
				completed_users = EXCLUDED.completed_users, computed_at = now()`,
			def.TutorialID, def.Version, s.StepIndex, def.StepVersion, day, s.Entered, s.Completed); err != nil {
			return 0, fmt.Errorf("step %d: %w", s.StepIndex, err)
		}
		n++
	}
	for _, d := range DropOffs(day, steps) {
		if _, err := tx.Exec(ctx, `INSERT INTO funnel_dropoff
			(tutorial_id, definition_version, cohort_day, from_step_index, to_step_index, drop_off_users, computed_at)
			VALUES ($1, $2, $3::date, $4, $5, $6, now())
			ON CONFLICT (tutorial_id, definition_version, cohort_day, from_step_index)
			DO UPDATE SET to_step_index = EXCLUDED.to_step_index,
				drop_off_users = EXCLUDED.drop_off_users, computed_at = now()`,
			def.TutorialID, def.Version, day, d.FromStep, d.ToStep, d.Users); err != nil {
			return 0, fmt.Errorf("drop-off %d: %w", d.FromStep, err)
		}
		n++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return n, nil
}

// Run starts RunOnce at the configured UTC time every day until ctx ends. It
// does not run at start-up, so a restart creates no extra run, and a failed
// run is not retried: the next day's run recomputes the window anyway.
func (j *Job) Run(ctx context.Context) {
	log := j.Log
	if log == nil {
		log = slog.Default()
	}
	for {
		timer := time.NewTimer(NextRun(j.now(), j.Hour, j.Minute).Sub(j.now()))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		rows, ran, err := j.RunOnce(ctx)
		switch {
		case err != nil:
			log.ErrorContext(ctx, "funnel rollup", "err", err, "rows", rows)
		case !ran:
			log.InfoContext(ctx, "funnel rollup skipped: another instance holds the lock")
		default:
			log.InfoContext(ctx, "funnel rollup done", "rows", rows)
		}
	}
}
