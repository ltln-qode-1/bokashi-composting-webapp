package contentjobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

const (
	defaultWatchEvery   = 60 * time.Second
	defaultOverdueAfter = 5 * time.Minute
	// ScheduledActionPrefix starts the audit action of a scheduled (system)
	// run; the watchdog alerts on such rows with outcome denied, whether the
	// run had no usable identity or the scheduling user lost the publish role.
	ScheduledActionPrefix = "scheduled"
)

// overdueTables are the content tables that carry a publish schedule.
var overdueTables = map[string]string{
	"tutorial": `SELECT tutorial_id, version_no, publish_at FROM tutorial_versions
		WHERE status = 'scheduled' AND publish_at < $1`,
	"faq": `SELECT faq_id, version_no, publish_at FROM faq_versions
		WHERE status = 'scheduled' AND publish_at < $1`,
}

const deniedSQL = `SELECT audit_id, occurred_at, action FROM audit_log
	WHERE outcome = 'denied' AND action LIKE $1 AND occurred_at >= $2`

// Watchdog logs an alert once per key for a scheduled version that is overdue
// and once per audit row for a denied scheduled run. Alerts carry identifiers
// only, never content or audit detail. Seen keys live in memory, so a restart
// alerts again for what is still outstanding.
type Watchdog struct {
	Pool         Pool
	Log          *slog.Logger
	Every        time.Duration
	OverdueAfter time.Duration
	Now          func() time.Time

	seen  map[string]struct{}
	since time.Time
}

func (w *Watchdog) logger() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.Default()
}

func (w *Watchdog) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Watchdog) first(key string) bool {
	if w.seen == nil {
		w.seen = map[string]struct{}{}
	}
	if _, ok := w.seen[key]; ok {
		return false
	}
	w.seen[key] = struct{}{}
	return true
}

// CheckOnce runs both checks and returns the number of new alerts.
func (w *Watchdog) CheckOnce(ctx context.Context) (int, error) {
	now := w.now()
	if w.since.IsZero() {
		w.since = now
	}
	after := w.OverdueAfter
	if after <= 0 {
		after = defaultOverdueAfter
	}
	alerts := 0
	for kind, q := range overdueTables {
		rows, err := w.Pool.Query(ctx, q, now.Add(-after))
		if err != nil {
			return alerts, fmt.Errorf("overdue %s: %w", kind, err)
		}
		for rows.Next() {
			var id string
			var no int
			var at time.Time
			if err := rows.Scan(&id, &no, &at); err != nil {
				rows.Close()
				return alerts, err
			}
			if w.first(fmt.Sprintf("overdue:%s:%s:%d", kind, id, no)) {
				alerts++
				w.logger().ErrorContext(ctx, "content publish overdue",
					"kind", kind, "id", id, "version_no", no, "publish_at", at,
					"overdue_seconds", int(now.Sub(at).Seconds()))
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return alerts, err
		}
	}
	rows, err := w.Pool.Query(ctx, deniedSQL, ScheduledActionPrefix+"%", w.since.Add(-after))
	if err != nil {
		return alerts, fmt.Errorf("denied scheduled runs: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var at time.Time
		var action string
		if err := rows.Scan(&id, &at, &action); err != nil {
			return alerts, err
		}
		if w.first(fmt.Sprintf("denied:%d", id)) {
			alerts++
			w.logger().ErrorContext(ctx, "scheduled run denied", "audit_id", id, "action", action, "occurred_at", at)
		}
	}
	return alerts, rows.Err()
}

// Run checks every Every until ctx ends.
func (w *Watchdog) Run(ctx context.Context) {
	every := w.Every
	if every <= 0 {
		every = defaultWatchEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if _, err := w.CheckOnce(ctx); err != nil && ctx.Err() == nil {
			w.logger().ErrorContext(ctx, "content watchdog", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
