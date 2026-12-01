// Package rolluphealth reports whether the in-process rollup jobs
// (funnel-rollup and segment-daily) are keeping up. It reads rollup_run, not
// the scheduler: a stopped scheduler emits nothing by itself, so only the
// absence of a recent successful row can reveal it.
package rolluphealth

import (
	"time"
)

// Status is the health of one job.
type Status string

const (
	Healthy Status = "healthy"
	// Stale means no successful run within the expected interval plus grace.
	Stale Status = "stale"
	// Failing means the latest run failed.
	Failing Status = "failing"
)

// Run is one rollup_run row.
type Run struct {
	Day        time.Time // run_day_utc, midnight UTC
	Status     string    // running, succeeded or failed
	StartedAt  time.Time
	FinishedAt *time.Time
	Error      string
}

// JobRuns is what the check knows about one job: its latest run (any status
// but skipped_locked, nil when none) and the run day of its latest success
// (nil when none).
type JobRuns struct {
	Job         string
	Latest      *Run
	LastSuccess *time.Time // run_day_utc of the latest succeeded row
}

// Policy decides how old a success may be.
type Policy struct {
	// Interval is how often a job is expected to succeed.
	Interval time.Duration
	// Grace is the extra time allowed on top of Interval.
	Grace time.Duration
	// Since is when monitoring began (process start). With no successful run
	// yet, a job is stale only once Since is older than Interval+Grace.
	Since time.Time
}

// JobStatus is the verdict for one job.
type JobStatus struct {
	Job    string
	Status Status
	// LastSuccessDay is the run day of the latest success, nil when none.
	LastSuccessDay *time.Time
	// Error is the latest run's error text when Failing. It is admin-only
	// detail and must not reach anonymous callers.
	Error string
}

// Evaluate returns one verdict per entry of runs, in order.
//
// A failed latest run is Failing, even when the last success is also old,
// because the error text is the more useful signal. A run still in progress
// is neither failing nor a success: the job is judged by its last success.
// A success exactly Interval+Grace old is still healthy; one nanosecond more
// is stale. The age of a success is counted from the start of its run day.
func Evaluate(runs []JobRuns, now time.Time, p Policy) []JobStatus {
	limit := p.Interval + p.Grace
	out := make([]JobStatus, 0, len(runs))
	for _, r := range runs {
		s := JobStatus{Job: r.Job, Status: Healthy, LastSuccessDay: r.LastSuccess}
		switch {
		case r.Latest != nil && r.Latest.Status == "failed":
			s.Status = Failing
			s.Error = r.Latest.Error
		case r.LastSuccess != nil:
			if now.Sub(*r.LastSuccess) > limit {
				s.Status = Stale
			}
		case now.Sub(p.Since) > limit:
			s.Status = Stale
		}
		out = append(out, s)
	}
	return out
}
