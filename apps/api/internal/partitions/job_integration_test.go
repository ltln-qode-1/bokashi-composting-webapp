package partitions_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/partitions"
)

// TestRunOnceIdempotentPostgres needs a migrated database and is skipped when
// DATABASE_URL is unset. It runs at a far-future instant so it never touches
// partitions that hold real data.
func TestRunOnceIdempotentPostgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping Postgres integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	now := time.Date(2090, 5, 15, 12, 0, 0, 0, time.UTC)
	job := &partitions.Job{Pool: pool, Ahead: 2, RetentionMonths: 13, Now: func() time.Time { return now }}
	t.Cleanup(func() {
		for _, n := range []string{"event_store_y2090m05", "event_store_y2090m06", "event_store_y2090m07", "event_store_y2088m01"} {
			_, _ = pool.Exec(context.Background(), `DROP TABLE IF EXISTS `+n)
		}
	})

	// An expired partition, to be detached and dropped.
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS event_store_y2088m01 PARTITION OF event_store
		FOR VALUES FROM ('2088-01-01 00:00:00+00') TO ('2088-02-01 00:00:00+00')`); err != nil {
		t.Fatal(err)
	}

	first, err := job.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Created) != 3 {
		t.Errorf("created %v, want 3 partitions", first.Created)
	}
	if len(first.Dropped) != 1 || first.Dropped[0] != "event_store_y2088m01" {
		t.Errorf("dropped %v, want event_store_y2088m01", first.Dropped)
	}

	second, err := job.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Created) != 0 || len(second.Dropped) != 0 {
		t.Errorf("second run changed %+v, want nothing", second)
	}
}
