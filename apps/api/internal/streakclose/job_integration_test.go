package streakclose_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/streakclose"
)

// TestRunOnceIdempotentPostgres needs a migrated database and is skipped when
// DATABASE_URL is unset.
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

	// The marker is a singleton; put it back as found.
	var prev *time.Time
	var cur time.Time
	if err := pool.QueryRow(ctx, `SELECT closed_through FROM gam_streak_close`).Scan(&cur); err == nil {
		prev = &cur
	}
	t.Cleanup(func() {
		bg := context.Background()
		if prev == nil {
			_, _ = pool.Exec(bg, `DELETE FROM gam_streak_close`)
			return
		}
		_, _ = pool.Exec(bg, `UPDATE gam_streak_close SET closed_through = $1`, *prev)
	})

	now := time.Now().UTC()
	job := &streakclose.Job{Pool: pool, Now: func() time.Time { return now }}

	state := func() (through string, queued int) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT COALESCE((SELECT closed_through::text FROM gam_streak_close), ''),
			(SELECT count(*) FROM gam_streak_eval_queue)`).Scan(&through, &queued); err != nil {
			t.Fatal(err)
		}
		return
	}

	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	through1, queued1 := state()
	if through1 == "" {
		t.Fatal("first run left no closed_through marker")
	}

	closed, err := job.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	through2, queued2 := state()
	if len(closed) != 0 || through2 != through1 || queued2 != queued1 {
		t.Fatalf("second run changed state: closed=%v through %s->%s queued %d->%d",
			closed, through1, through2, queued1, queued2)
	}
}
