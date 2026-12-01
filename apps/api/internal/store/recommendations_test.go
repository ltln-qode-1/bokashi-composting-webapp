package store_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestRecommendationTablesPostgres needs a migrated database (make migrate)
// and is skipped when DATABASE_URL is unset.
func TestRecommendationTablesPostgres(t *testing.T) {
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

	user := "rec-test-" + uuid.NewString()
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, "DELETE FROM rec_slate WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM rec_arm WHERE user_id = $1", user)
	})

	exec := func(sql string, args ...any) error {
		_, err := pool.Exec(ctx, sql, args...)
		return err
	}
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if err := exec(sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	mustFail := func(msg, sql string, args ...any) {
		t.Helper()
		if err := exec(sql, args...); err == nil {
			t.Fatal(msg)
		}
	}

	now := time.Now()
	const slateSQL = `INSERT INTO rec_slate (slate_id, user_id, surface, basis, generated_at, expires_at) VALUES ($1, $2, 'home', $3, $4, $5)`
	slate := uuid.NewString()
	mustExec(slateSQL, slate, user, "personalised", now, now.Add(time.Hour))
	for _, b := range []string{"non_personalised", "holdout"} {
		mustExec(slateSQL, uuid.NewString(), user, b, now, now.Add(time.Hour))
	}
	mustFail("unknown basis should be rejected", slateSQL, uuid.NewString(), user, "random", now, now.Add(time.Hour))
	mustFail("empty user_id should be rejected", slateSQL, uuid.NewString(), "", "holdout", now, now.Add(time.Hour))
	mustFail("201-char user_id should be rejected", slateSQL, uuid.NewString(), strings.Repeat("u", 201), "holdout", now, now.Add(time.Hour))

	const itemSQL = `INSERT INTO rec_slate_item (impression_id, slate_id, user_id, content_type, content_id, content_version, slot_rank, reason_code)
		VALUES ($1, $2, $3, $4, 'c1', 1, $5, 'popular')`
	imp := uuid.NewString()
	mustExec(itemSQL, imp, slate, user, "tutorial", 1)
	mustExec(itemSQL, uuid.NewString(), slate, user, "faq", 2)
	mustFail("unknown content_type should be rejected", itemSQL, uuid.NewString(), slate, user, "video", 3)
	mustFail("unknown slate should be rejected", itemSQL, uuid.NewString(), uuid.NewString(), user, "faq", 3)

	mustExec(`INSERT INTO rec_arm (user_id, arm) VALUES ($1, 'treatment')`, user)
	mustFail("duplicate arm row should be rejected", `INSERT INTO rec_arm (user_id, arm) VALUES ($1, 'holdout')`, user)
	mustExec(`DELETE FROM rec_arm WHERE user_id = $1`, user)
	mustFail("unknown arm should be rejected", `INSERT INTO rec_arm (user_id, arm) VALUES ($1, 'control')`, user)

	mustExec(`INSERT INTO rec_impressions (impression_id, user_id) VALUES ($1, $2)`, imp, user)
	const outSQL = `INSERT INTO rec_outcomes (impression_id, user_id, outcome) VALUES ($1, $2, $3)`
	mustExec(outSQL, imp, user, "clicked")
	mustFail("duplicate (impression_id, outcome) should be rejected", outSQL, imp, user, "clicked")
	mustExec(outSQL, imp, user, "completed")
	mustFail("unknown outcome should be rejected", outSQL, imp, user, "purchased")

	mustExec(`DELETE FROM rec_slate WHERE slate_id = $1`, slate)
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM rec_slate_item WHERE slate_id = $1`, slate).Scan(&n); err != nil || n != 0 {
		t.Fatalf("slate delete should cascade to items: n=%d err=%v", n, err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM rec_outcomes WHERE impression_id = $1`, imp).Scan(&n); err != nil || n != 0 {
		t.Fatalf("slate delete should cascade to outcomes: n=%d err=%v", n, err)
	}
}
