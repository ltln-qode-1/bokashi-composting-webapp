package scheduler_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/scheduler"
)

// TestPgLockerExcludesSecondHolder needs a database and is skipped when
// DATABASE_URL is unset.
func TestPgLockerExcludesSecondHolder(t *testing.T) {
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

	l := scheduler.PgLocker{Pool: pool}
	release, ok, err := l.TryLock(ctx, "it-job")
	if err != nil || !ok {
		t.Fatalf("first lock: ok=%v err=%v", ok, err)
	}
	if _, ok, err := l.TryLock(ctx, "it-job"); err != nil || ok {
		t.Fatalf("second lock: ok=%v err=%v, want not granted", ok, err)
	}
	release()
	release2, ok, err := l.TryLock(ctx, "it-job")
	if err != nil || !ok {
		t.Fatalf("lock after release: ok=%v err=%v", ok, err)
	}
	release2()
}
