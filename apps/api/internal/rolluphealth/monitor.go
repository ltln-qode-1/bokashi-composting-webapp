package rolluphealth

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Jobs are the rollup_run.job_name values watched. They match the JobName
// constants of funnelrollup and segmentdaily.
var Jobs = []string{"funnel-rollup", "segment-daily"}

// Alerter receives a job's transition to stale or failing. The default does
// nothing; a vendor integration implements it and reads its own URL and key
// from the environment.
type Alerter interface {
	Alert(ctx context.Context, s JobStatus) error
}

// NoopAlerter is the default Alerter.
type NoopAlerter struct{}

// Alert does nothing.
func (NoopAlerter) Alert(context.Context, JobStatus) error { return nil }

// Pool is the subset of *pgxpool.Pool the monitor uses.
type Pool interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Monitor reads rollup_run, remembers each job's last status, and warns once
// per transition into stale or failing, however often it is probed.
type Monitor struct {
	Pool    Pool
	Log     *slog.Logger
	Alerter Alerter
	Policy  Policy
	// Every is how often Run checks.
	Every time.Duration
	// RunningTimeout is how long a running row may last before it is failed.
	RunningTimeout time.Duration
	Now            func() time.Time

	mu   sync.Mutex
	last map[string]Status
}

func (m *Monitor) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

func (m *Monitor) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}

// Run sweeps and checks every Every until ctx ends.
func (m *Monitor) Run(ctx context.Context) {
	every := m.Every
	if every <= 0 {
		every = 5 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := m.Sweep(ctx); err != nil {
			m.log().ErrorContext(ctx, "rollup health sweep", "err", err)
		}
		if _, err := m.Check(ctx); err != nil {
			m.log().ErrorContext(ctx, "rollup health check", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Sweep marks running rows older than RunningTimeout failed, so a run that
// died without finishing cannot hide behind its running status.
func (m *Monitor) Sweep(ctx context.Context) error {
	timeout := m.RunningTimeout
	if timeout <= 0 {
		timeout = time.Hour
	}
	_, err := m.Pool.Exec(ctx, `UPDATE rollup_run
		SET status = 'failed', finished_at = now(),
		    error = 'marked failed: still running after ' || $2::text
		WHERE status = 'running' AND job_name = ANY($1) AND started_at < now() - make_interval(secs => $3)`,
		Jobs, timeout.String(), timeout.Seconds())
	return err
}

// Check reads rollup_run, evaluates every job and reports transitions.
func (m *Monitor) Check(ctx context.Context) ([]JobStatus, error) {
	runs, err := m.load(ctx)
	if err != nil {
		return nil, err
	}
	statuses := Evaluate(runs, m.now(), m.Policy)
	m.observe(ctx, statuses)
	return statuses, nil
}

// observe logs and alerts once when a job enters stale or failing from a
// different status. The first observation of a healthy job is silent.
func (m *Monitor) observe(ctx context.Context, statuses []JobStatus) {
	m.mu.Lock()
	if m.last == nil {
		m.last = map[string]Status{}
	}
	var changed []JobStatus
	for _, s := range statuses {
		prev := m.last[s.Job]
		m.last[s.Job] = s.Status
		if s.Status != prev && s.Status != Healthy {
			changed = append(changed, s)
		}
	}
	m.mu.Unlock()

	for _, s := range changed {
		m.log().WarnContext(ctx, "rollup job unhealthy", "job", s.Job, "status", string(s.Status), "error", s.Error)
		if m.Alerter == nil {
			continue
		}
		if err := m.Alerter.Alert(ctx, s); err != nil {
			m.log().ErrorContext(ctx, "rollup alert hook", "job", s.Job, "err", err)
		}
	}
}

func (m *Monitor) load(ctx context.Context) ([]JobRuns, error) {
	byJob := make(map[string]*JobRuns, len(Jobs))
	out := make([]JobRuns, len(Jobs))
	for i, j := range Jobs {
		out[i].Job = j
		byJob[j] = &out[i]
	}

	rows, err := m.Pool.Query(ctx, `SELECT DISTINCT ON (job_name)
			job_name, run_day_utc, status, started_at, finished_at, COALESCE(error, '')
		FROM rollup_run
		WHERE job_name = ANY($1) AND status <> 'skipped_locked'
		ORDER BY job_name, run_day_utc DESC, started_at DESC`, Jobs)
	if err != nil {
		return nil, fmt.Errorf("latest rollup_run: %w", err)
	}
	for rows.Next() {
		var name string
		var r Run
		if err := rows.Scan(&name, &r.Day, &r.Status, &r.StartedAt, &r.FinishedAt, &r.Error); err != nil {
			rows.Close()
			return nil, err
		}
		byJob[name].Latest = &r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	rows, err = m.Pool.Query(ctx, `SELECT job_name, (max(run_day_utc)::timestamp AT TIME ZONE 'UTC')
		FROM rollup_run WHERE job_name = ANY($1) AND status = 'succeeded' GROUP BY job_name`, Jobs)
	if err != nil {
		return nil, fmt.Errorf("last succeeded rollup_run: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var day time.Time
		if err := rows.Scan(&name, &day); err != nil {
			return nil, err
		}
		day = day.UTC()
		byJob[name].LastSuccess = &day
	}
	return out, rows.Err()
}
