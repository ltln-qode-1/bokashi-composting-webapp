// Package partitions keeps the event_store monthly partitions rolling: each
// run creates the current month and the months ahead, then detaches and drops
// partitions whose whole range is past retention. It runs in process under a
// Postgres advisory lock, so only one instance works at a time, and a second
// run changes nothing. Nothing is ever bulk-deleted: expired data leaves by
// DETACH PARTITION then DROP TABLE.
package partitions

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	defaultInterval = 24 * time.Hour
	// lockKey is the advisory lock id of the partition job.
	lockKey int64 = 0x5041525443594c
)

// Pool is the subset of *pgxpool.Pool the job uses.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Job maintains the event_store partitions.
type Job struct {
	Pool Pool
	Log  *slog.Logger
	// Interval is how often a run is attempted; zero means daily. Runs are
	// idempotent, so a short interval only costs a catalog read.
	Interval time.Duration
	// Ahead is how many months beyond the current one get a partition.
	Ahead int
	// RetentionMonths is how old a partition's range end must be to drop it.
	RetentionMonths int
	Now             func() time.Time
}

// Result lists the partitions a run created and dropped.
type Result struct {
	Created []string
	Dropped []string
}

// RunOnce ensures the wanted partitions exist and drops expired ones, in one
// transaction under the advisory lock. It returns an empty Result when another
// instance holds the lock or nothing is due.
func (j *Job) RunOnce(ctx context.Context) (Result, error) {
	var res Result
	now := time.Now()
	if j.Now != nil {
		now = j.Now()
	}
	if j.RetentionMonths < 1 {
		return res, fmt.Errorf("retention months must be at least 1, got %d", j.RetentionMonths)
	}
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, lockKey).Scan(&locked); err != nil || !locked {
		return res, err
	}

	rows, err := tx.Query(ctx, `SELECT c.relname FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'event_store'::regclass`)
	if err != nil {
		return res, err
	}
	existing := map[Month]string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return res, err
		}
		// Unparsable names (a default partition, hand-made tables) are
		// left alone: never created over, never dropped.
		if m, ok := ParseName(name); ok {
			existing[m] = name
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}

	for _, m := range Wanted(now, j.Ahead) {
		if _, ok := existing[m]; ok {
			continue
		}
		// m comes from time arithmetic, never from input, so formatting
		// the identifier and bounds into the statement is safe.
		stmt := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s PARTITION OF event_store FOR VALUES FROM ('%s') TO ('%s')`,
			pgx.Identifier{m.Name()}.Sanitize(),
			m.Start().Format("2006-01-02 15:04:05+00"), m.End().Format("2006-01-02 15:04:05+00"))
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return res, fmt.Errorf("create %s: %w", m.Name(), err)
		}
		res.Created = append(res.Created, m.Name())
	}

	for m, name := range existing {
		if !Expired(m, now, j.RetentionMonths) {
			continue
		}
		id := pgx.Identifier{name}.Sanitize()
		if _, err := tx.Exec(ctx, `ALTER TABLE event_store DETACH PARTITION `+id); err != nil {
			return res, fmt.Errorf("detach %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `DROP TABLE `+id); err != nil {
			return res, fmt.Errorf("drop %s: %w", name, err)
		}
		res.Dropped = append(res.Dropped, name)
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
		if err != nil {
			log.ErrorContext(ctx, "partition lifecycle", "err", err)
			return
		}
		if len(res.Created) > 0 || len(res.Dropped) > 0 {
			log.InfoContext(ctx, "event_store partitions changed", "created", res.Created, "dropped", res.Dropped)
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
