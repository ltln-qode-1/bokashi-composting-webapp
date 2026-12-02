// Package scheduler runs recurring jobs in process on a UTC cron-like
// schedule, under a Postgres advisory lock so only one API instance runs a
// given job at a time.
//
// Dependency choice: the research pinned BullMQ 6.7.10 with ioredis and a
// Redis smoke test of upsertJobScheduler with tz UTC. This repo has no Node
// worker and no Redis (AGENTS.md: PostgreSQL only), so none of those is added.
// Register mirrors upsertJobScheduler: a job is keyed by its name, so
// registering the same name again replaces the earlier definition and a
// restart that registers its jobs again never duplicates them. The schedule is
// held in memory, so there is nothing to migrate and nothing to clean up.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Pool is the subset of *pgxpool.Pool the Postgres locker uses.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Locker grants a named job to at most one caller at a time.
type Locker interface {
	// TryLock returns ok=false, with no error, when another holder has the
	// job. release must be called once the run ends.
	TryLock(ctx context.Context, name string) (release func(), ok bool, err error)
}

// Job is the work of a recurring job.
type Job func(ctx context.Context, scheduled time.Time) error

type entry struct {
	name string
	spec Spec
	loc  *time.Location
	job  Job
}

// Scheduler holds the registered jobs.
type Scheduler struct {
	Locker Locker
	Log    *slog.Logger
	Now    func() time.Time

	mu   sync.Mutex
	jobs map[string]entry
}

func (s *Scheduler) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Scheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Register adds the job under name, or replaces the job already registered
// under that name. The pattern is a five-field cron expression and tz an IANA
// zone name; an empty tz means UTC.
func (s *Scheduler) Register(name, pattern, tz string, job Job) error {
	if name == "" || job == nil {
		return errors.New("scheduler: name and job are required")
	}
	spec, err := ParseSpec(pattern)
	if err != nil {
		return fmt.Errorf("scheduler: job %q: %w", name, err)
	}
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return fmt.Errorf("scheduler: job %q: timezone: %w", name, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs == nil {
		s.jobs = map[string]entry{}
	}
	s.jobs[name] = entry{name: name, spec: spec, loc: loc, job: job}
	return nil
}

// Names returns the registered job names, sorted.
func (s *Scheduler) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.jobs))
	for n := range s.jobs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// NextRun returns the first run of the named job strictly after from.
func (s *Scheduler) NextRun(name string, from time.Time) (time.Time, bool) {
	s.mu.Lock()
	e, ok := s.jobs[name]
	s.mu.Unlock()
	if !ok {
		return time.Time{}, false
	}
	return e.spec.Next(from.In(e.loc))
}

// Tick runs every job whose schedule fell in the minute of at. It takes each
// job's lock first and skips a job that another instance holds.
func (s *Scheduler) Tick(ctx context.Context, at time.Time) error {
	at = at.Truncate(time.Minute)
	s.mu.Lock()
	due := make([]entry, 0, len(s.jobs))
	for _, e := range s.jobs {
		if e.spec.Matches(at.In(e.loc)) {
			due = append(due, e)
		}
	}
	s.mu.Unlock()
	sort.Slice(due, func(i, j int) bool { return due[i].name < due[j].name })

	var errs []error
	for _, e := range due {
		if err := s.run(ctx, e, at); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Scheduler) run(ctx context.Context, e entry, at time.Time) error {
	release, ok, err := s.Locker.TryLock(ctx, e.name)
	if err != nil {
		return fmt.Errorf("scheduler: lock %q: %w", e.name, err)
	}
	if !ok {
		return nil
	}
	defer release()
	if err := e.job(ctx, at); err != nil {
		s.logger().ErrorContext(ctx, "scheduled job failed", "job", e.name, "err", err)
		return fmt.Errorf("scheduler: job %q: %w", e.name, err)
	}
	return nil
}

// Run ticks once a minute, aligned to the minute, until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	for {
		now := s.now()
		wait := now.Truncate(time.Minute).Add(time.Minute).Sub(now)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if err := s.Tick(ctx, s.now()); err != nil {
			s.logger().ErrorContext(ctx, "scheduler tick", "err", err)
		}
	}
}

// PgLocker holds a transaction-level advisory lock for the length of a run.
type PgLocker struct{ Pool Pool }

// TryLock implements Locker.
func (l PgLocker) TryLock(ctx context.Context, name string) (func(), bool, error) {
	tx, err := l.Pool.Begin(ctx)
	if err != nil {
		return nil, false, err
	}
	var locked bool
	err = tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`, "scheduler:"+name).Scan(&locked)
	if err != nil || !locked {
		_ = tx.Rollback(ctx)
		return nil, false, err
	}
	return func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }, true, nil
}

// Spec is a parsed five-field cron expression: minute hour day-of-month
// month day-of-week.
type Spec struct {
	min, hour, dom, mon, dow uint64
	domStar, dowStar         bool
}

var fieldBounds = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}}

// ParseSpec parses "*", "n", "a-b", "a,b" and "*/n" or "a-b/n" per field.
func ParseSpec(pattern string) (Spec, error) {
	f := strings.Fields(pattern)
	if len(f) != 5 {
		return Spec{}, fmt.Errorf("pattern %q: want 5 fields", pattern)
	}
	var bits [5]uint64
	for i, field := range f {
		b, err := parseField(field, fieldBounds[i][0], fieldBounds[i][1])
		if err != nil {
			return Spec{}, fmt.Errorf("pattern %q: %w", pattern, err)
		}
		bits[i] = b
	}
	return Spec{bits[0], bits[1], bits[2], bits[3], bits[4], f[2][0] == '*', f[4][0] == '*'}, nil
}

func parseField(field string, lo, hi int) (uint64, error) {
	var out uint64
	for _, part := range strings.Split(field, ",") {
		rng, stepStr, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n < 1 {
				return 0, fmt.Errorf("bad step in %q", part)
			}
			step = n
		}
		a, b := lo, hi
		if rng != "*" {
			from, to, isRange := strings.Cut(rng, "-")
			x, err := strconv.Atoi(from)
			if err != nil {
				return 0, fmt.Errorf("bad value in %q", part)
			}
			a, b = x, x
			if isRange {
				if b, err = strconv.Atoi(to); err != nil {
					return 0, fmt.Errorf("bad range in %q", part)
				}
			} else if hasStep {
				b = hi
			}
		}
		if a < lo || b > hi || a > b {
			return 0, fmt.Errorf("%q out of range %d-%d", part, lo, hi)
		}
		for v := a; v <= b; v += step {
			out |= 1 << uint(v)
		}
	}
	return out, nil
}

// Matches reports whether t, read in its own location, is a run minute.
func (s Spec) Matches(t time.Time) bool {
	if s.min&(1<<uint(t.Minute())) == 0 || s.hour&(1<<uint(t.Hour())) == 0 || s.mon&(1<<uint(t.Month())) == 0 {
		return false
	}
	domOK := s.dom&(1<<uint(t.Day())) != 0
	dowOK := s.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case s.domStar || s.dowStar:
		return domOK && dowOK
	default:
		return domOK || dowOK
	}
}

// Next returns the first matching minute strictly after t, looking ahead
// up to five years.
func (s Spec) Next(t time.Time) (time.Time, bool) {
	c := t.Truncate(time.Minute).Add(time.Minute)
	limit := c.AddDate(5, 0, 0)
	for c.Before(limit) {
		if s.Matches(c) {
			return c, true
		}
		c = c.Add(time.Minute)
	}
	return time.Time{}, false
}
