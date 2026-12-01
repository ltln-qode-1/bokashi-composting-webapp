package audit

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/partitions"
)

const (
	defaultInterval = 24 * time.Hour
	// lockKey is the advisory lock id of the audit partition job.
	lockKey int64 = 0x41554449544c4f
)

// Pool is the subset of *pgxpool.Pool the job uses.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PartitionJob keeps the current and next month's audit_log partitions in
// place. It never drops or detaches: audit rows are not expired here.
type PartitionJob struct {
	Pool     Pool
	Log      *slog.Logger
	Interval time.Duration
	Now      func() time.Time
}

// PartitionName is the partition table name of m, audit_log_y<YYYY>m<MM>.
func PartitionName(m partitions.Month) string {
	return fmt.Sprintf("audit_log_y%04dm%02d", m.Year, int(m.Month))
}

// RunOnce creates the missing partitions in one transaction under the advisory
// lock and returns their names. It returns nothing when another instance
// holds the lock.
func (j *PartitionJob) RunOnce(ctx context.Context) ([]string, error) {
	now := time.Now()
	if j.Now != nil {
		now = j.Now()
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
	var created []string
	for _, m := range partitions.Wanted(now, 1) {
		name := PartitionName(m)
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			continue
		}
		// m comes from time arithmetic, never from input.
		stmt := fmt.Sprintf(`CREATE TABLE %s PARTITION OF audit_log FOR VALUES FROM ('%s') TO ('%s')`,
			pgx.Identifier{name}.Sanitize(),
			m.Start().Format("2006-01-02 15:04:05+00"), m.End().Format("2006-01-02 15:04:05+00"))
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return nil, fmt.Errorf("create %s: %w", name, err)
		}
		created = append(created, name)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return created, nil
}

// Run calls RunOnce every Interval until ctx ends.
func (j *PartitionJob) Run(ctx context.Context) {
	log := j.Log
	if log == nil {
		log = slog.Default()
	}
	iv := j.Interval
	if iv <= 0 {
		iv = defaultInterval
	}
	tick := func() {
		created, err := j.RunOnce(ctx)
		if err != nil {
			log.ErrorContext(ctx, "audit_log partitions", "err", err)
			return
		}
		if len(created) > 0 {
			log.InfoContext(ctx, "audit_log partitions created", "created", created)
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
